package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"apiunit/internal/model"
	"apiunit/internal/modules/modcommon"
	"apiunit/internal/protocol"
	"apiunit/internal/store"
	"apiunit/internal/tokenmeta"
)

const (
	calibrationConcurrency = 4
	calibrationMaxRequests = 50
	calibrationMaxPrompts  = 100
	calibrationMaxModels   = 20
	calibrationMaxJobs     = 64
)

// calibrationPromptAcc 汇总某个提示词的全部请求结果。
type calibrationPromptAcc struct {
	samples       []int
	success       int
	errors        int
	firstError    string
	responseModel string
	rawSeq        int
	rawTokens     int
	hasRaw        bool
}

// calibrationResult 是校准完成后供人工审核的一条结果。
type calibrationResult struct {
	PromptID      string `json:"promptId"`
	PromptName    string `json:"promptName"`
	TokenFamily   string `json:"tokenFamily"`
	Model         string `json:"model"`
	ResponseModel string `json:"responseModel,omitempty"`
	Tokens        int    `json:"tokens"`
	Samples       []int  `json:"samples"`
	Success       int    `json:"success"`
	Errors        int    `json:"errors"`
	Error         string `json:"error,omitempty"`
	Path          string `json:"path"`

	// contentHash 是启动校准时的提示词内容摘要，用于确认时防止旧内容结果误写到新内容。
	contentHash string
}

type calibrationJob struct {
	mu sync.Mutex

	ID            string              `json:"id"`
	Status        string              `json:"status"` // running | completed | canceled | failed
	TargetID      string              `json:"targetId"`
	TargetName    string              `json:"targetName"`
	TokenFamily   string              `json:"tokenFamily"`
	Models        []string            `json:"models"`
	PromptIDs     []string            `json:"promptIds"`
	Requests      int                 `json:"requests"`
	Aggregation   string              `json:"aggregation"`
	Total         int                 `json:"total"`
	Done          int                 `json:"done"`
	Success       int                 `json:"success"`
	Errors        int                 `json:"errors"`
	CurrentPrompt string              `json:"currentPrompt,omitempty"`
	Error         string              `json:"error,omitempty"`
	Results       []calibrationResult `json:"results"`
	CreatedAt     int64               `json:"createdAt"`
	FinishedAt    int64               `json:"finishedAt,omitempty"`

	acc    map[string]*calibrationPromptAcc
	cancel context.CancelFunc
}

type calibrationJobView struct {
	ID            string              `json:"id"`
	Status        string              `json:"status"`
	TargetID      string              `json:"targetId"`
	TargetName    string              `json:"targetName"`
	TokenFamily   string              `json:"tokenFamily"`
	Models        []string            `json:"models"`
	PromptIDs     []string            `json:"promptIds"`
	Requests      int                 `json:"requests"`
	Aggregation   string              `json:"aggregation"`
	Total         int                 `json:"total"`
	Done          int                 `json:"done"`
	Success       int                 `json:"success"`
	Errors        int                 `json:"errors"`
	CurrentPrompt string              `json:"currentPrompt,omitempty"`
	Error         string              `json:"error,omitempty"`
	Results       []calibrationResult `json:"results"`
	CreatedAt     int64               `json:"createdAt"`
	FinishedAt    int64               `json:"finishedAt,omitempty"`
}

func (j *calibrationJob) snapshot() calibrationJobView {
	j.mu.Lock()
	defer j.mu.Unlock()
	results := make([]calibrationResult, len(j.Results))
	for i, r := range j.Results {
		r.Samples = append([]int(nil), r.Samples...)
		results[i] = r
	}
	promptIDs := append([]string(nil), j.PromptIDs...)
	models := append([]string(nil), j.Models...)
	return calibrationJobView{
		ID: j.ID, Status: j.Status, TargetID: j.TargetID, TargetName: j.TargetName,
		TokenFamily: j.TokenFamily, Models: models, PromptIDs: promptIDs,
		Requests: j.Requests, Aggregation: j.Aggregation,
		Total: j.Total, Done: j.Done, Success: j.Success, Errors: j.Errors,
		CurrentPrompt: j.CurrentPrompt, Error: j.Error, Results: results,
		CreatedAt: j.CreatedAt, FinishedAt: j.FinishedAt,
	}
}

type calibrationManager struct {
	mu   sync.Mutex
	jobs map[string]*calibrationJob
}

func newCalibrationManager() *calibrationManager {
	return &calibrationManager{jobs: map[string]*calibrationJob{}}
}

func (m *calibrationManager) add(j *calibrationJob) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = j
	if len(m.jobs) <= calibrationMaxJobs {
		return
	}
	// 任务只保存在内存中：超过上限时优先清理最早结束的任务。
	type entry struct {
		id        string
		createdAt int64
		finished  bool
	}
	entries := make([]entry, 0, len(m.jobs))
	for id, job := range m.jobs {
		job.mu.Lock()
		finished := job.Status != "running"
		created := job.CreatedAt
		job.mu.Unlock()
		entries = append(entries, entry{id: id, createdAt: created, finished: finished})
	}
	sort.Slice(entries, func(i, k int) bool {
		if entries[i].finished != entries[k].finished {
			return entries[i].finished
		}
		return entries[i].createdAt < entries[k].createdAt
	})
	for _, e := range entries {
		if len(m.jobs) <= calibrationMaxJobs {
			break
		}
		// 不回收仍在运行的任务，避免后台请求失去取消/查看入口。
		if !e.finished {
			continue
		}
		delete(m.jobs, e.id)
	}
}

func (m *calibrationManager) get(id string) *calibrationJob {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[id]
}

func (s *Server) calibrations() *calibrationManager {
	if s.calib == nil {
		s.calib = newCalibrationManager()
	}
	return s.calib
}

func normalizeCalibrationAggregation(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "median":
		return "median", nil
	case "average", "avg", "mean":
		return "average", nil
	case "raw", "original":
		return "raw", nil
	default:
		return "", fmt.Errorf("取值依据只能是中位数、平均数或原值")
	}
}

// handlePromptCalibrationStart 启动一次提示词校准任务。任务在后台发送请求，
// 前端通过 GET /api/prompts/calibrations/{id} 轮询请求进度和结果。
func (s *Server) handlePromptCalibrationStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetID    string   `json:"targetId"`
		PromptIDs   []string `json:"promptIds"`
		Requests    int      `json:"requests"`
		Aggregation string   `json:"aggregation"`
		TokenFamily string   `json:"tokenFamily"`
		Models      []string `json:"models"`
		Model       string   `json:"model"` // 兼容旧请求的单模型字段
	}
	if err := decodeLenient(r, &req, 1<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	targetID := strings.TrimSpace(req.TargetID)
	if targetID == "" {
		apiError(w, http.StatusBadRequest, "请选择渠道")
		return
	}
	target, err := modcommon.ResolveTarget(s.store, targetID)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	requests := req.Requests
	if requests < 0 {
		apiError(w, http.StatusBadRequest, "请求次数必须大于 0")
		return
	}
	if requests == 0 {
		requests = 3
	}
	if requests > calibrationMaxRequests {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("请求次数不能超过 %d", calibrationMaxRequests))
		return
	}
	aggregation, err := normalizeCalibrationAggregation(req.Aggregation)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	family := strings.Trim(strings.TrimSpace(req.TokenFamily), "/")
	if family == "" {
		family = strings.Trim(strings.TrimSpace(target.TokenFamily), "/")
	}
	if family == "" {
		apiError(w, http.StatusBadRequest, "请选择模型家族")
		return
	}
	if !tokenmeta.Load(s.store).HasPath(family) {
		apiError(w, http.StatusBadRequest, "未知的模型家族："+family)
		return
	}
	if tokenmeta.PathDepth(family) != tokenmeta.PlatformDepth {
		apiError(w, http.StatusBadRequest, "模型家族需选择平台级口径（如 gemini/vt），请先在设置中创建")
		return
	}
	modelNames := make([]string, 0, len(req.Models)+1)
	seenModels := map[string]bool{}
	addModel := func(raw string) error {
		m := strings.TrimSpace(raw)
		if m == "" {
			return nil
		}
		key := tokenmeta.ModelKey(m)
		if key == "" {
			return fmt.Errorf("模型 ID 无效：%s", m)
		}
		if seenModels[key] {
			return nil
		}
		seenModels[key] = true
		modelNames = append(modelNames, m)
		return nil
	}
	for _, m := range req.Models {
		if err := addModel(m); err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if err := addModel(req.Model); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(modelNames) == 0 {
		apiError(w, http.StatusBadRequest, "请至少选择一个模型")
		return
	}
	if len(modelNames) > calibrationMaxModels {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("模型不能超过 %d 个", calibrationMaxModels))
		return
	}

	seen := map[string]bool{}
	promptIDs := make([]string, 0, len(req.PromptIDs))
	for _, id := range req.PromptIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		promptIDs = append(promptIDs, id)
	}
	if len(promptIDs) == 0 {
		apiError(w, http.StatusBadRequest, "请至少选择一个提示词")
		return
	}
	if len(promptIDs) > calibrationMaxPrompts {
		apiError(w, http.StatusBadRequest, fmt.Sprintf("提示词不能超过 %d 个", calibrationMaxPrompts))
		return
	}
	prompts, err := s.store.GetPrompts(promptIDs)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(prompts) != len(promptIDs) {
		apiError(w, http.StatusBadRequest, "部分提示词不存在或已被删除")
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	job := &calibrationJob{
		ID: model.NewID("cal_"), Status: "running",
		TargetID: target.ID, TargetName: target.Name,
		TokenFamily: family, Models: modelNames,
		PromptIDs: promptIDs, Requests: requests, Aggregation: aggregation,
		Total:   len(promptIDs) * len(modelNames) * requests,
		Results: []calibrationResult{}, CreatedAt: model.NowMs(),
		acc:    map[string]*calibrationPromptAcc{},
		cancel: cancel,
	}
	s.calibrations().add(job)
	go s.runPromptCalibration(ctx, job, target, prompts)

	writeJSON(w, http.StatusCreated, map[string]any{"id": job.ID, "job": job.snapshot()})
}

type calibrationTask struct {
	promptID   string
	promptName string
	content    string
	model      string
	seq        int
}

func (s *Server) runPromptCalibration(ctx context.Context, job *calibrationJob, target protocol.TargetInfo, prompts []model.Prompt) {
	client := s.client
	if client == nil {
		client = protocol.NewClient()
	}
	workers := calibrationConcurrency
	if total := len(prompts) * len(job.Models) * job.Requests; total < workers {
		workers = total
	}
	if workers < 1 {
		workers = 1
	}

	tasks := make(chan calibrationTask, 64)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range tasks {
				if ctx.Err() != nil {
					return
				}
				reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				out, err := client.Do(reqCtx, target, protocol.ChatRequest{
					Model:     task.model,
					Messages:  []protocol.ChatMessage{{Role: "user", Content: task.content}},
					MaxTokens: 512,
				})
				cancel()
				s.recordCalibrationOutcome(job, task, out, err)
			}
		}()
	}

	seq := 0
	for _, p := range prompts {
		for _, modelName := range job.Models {
			for rep := 0; rep < job.Requests; rep++ {
				select {
				case tasks <- calibrationTask{promptID: p.ID, promptName: p.Name, content: p.Content, model: modelName, seq: seq}:
					seq++
				case <-ctx.Done():
					goto feedDone
				}
			}
		}
	}
feedDone:
	close(tasks)
	wg.Wait()
	s.finishCalibration(job, prompts, ctx.Err() != nil)
}

func (s *Server) recordCalibrationOutcome(job *calibrationJob, task calibrationTask, out *protocol.Outcome, err error) {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.Done++
	job.CurrentPrompt = task.promptName + " · " + task.model
	key := calibrationCellKey(task.promptID, task.model)
	acc := job.acc[key]
	if acc == nil {
		acc = &calibrationPromptAcc{}
		job.acc[key] = acc
	}
	failMsg := ""
	switch {
	case err != nil:
		failMsg = err.Error()
	case out == nil:
		failMsg = "上游未返回响应"
	case out.Usage.PromptKnown && out.Usage.Prompt > 0 && (out.OK || (out.Status >= 200 && out.Status < 300)):
		// 部分推理模型在输出预算耗尽时没有可见文本，但 2xx 响应中的
		// usage.prompt_tokens 仍然有效，校准只需要这个值。
	case !out.OK:
		failMsg = out.ErrorMessage
		if failMsg == "" {
			failMsg = fmt.Sprintf("HTTP %d", out.Status)
		}
	case !out.Usage.PromptKnown || out.Usage.Prompt <= 0:
		failMsg = "响应缺少 usage.prompt_tokens"
	}
	if failMsg != "" {
		acc.errors++
		job.Errors++
		if acc.firstError == "" {
			acc.firstError = failMsg
		}
		return
	}
	acc.samples = append(acc.samples, out.Usage.Prompt)
	if !acc.hasRaw || task.seq < acc.rawSeq {
		acc.rawSeq = task.seq
		acc.rawTokens = out.Usage.Prompt
		acc.hasRaw = true
	}
	acc.success++
	job.Success++
	if acc.responseModel == "" && out.UpstreamModel != "" {
		acc.responseModel = out.UpstreamModel
	}
}

func calibrationCellKey(promptID, modelName string) string {
	return promptID + "\x00" + modelName
}

func (s *Server) finishCalibration(job *calibrationJob, prompts []model.Prompt, canceled bool) {
	job.mu.Lock()
	defer job.mu.Unlock()
	results := make([]calibrationResult, 0, len(prompts)*len(job.Models))
	for _, p := range prompts {
		for _, modelName := range job.Models {
			acc := job.acc[calibrationCellKey(p.ID, modelName)]
			if acc == nil {
				acc = &calibrationPromptAcc{}
			}
			samples := append([]int(nil), acc.samples...)
			tokens, valueSamples := aggregateCalibrationSamplesWithRaw(samples, job.Aggregation, acc.rawTokens)
			errMsg := acc.firstError
			if errMsg != "" && acc.errors > 1 {
				errMsg = fmt.Sprintf("%d 次请求失败：%s", acc.errors, errMsg)
			}
			results = append(results, calibrationResult{
				PromptID: p.ID, PromptName: p.Name,
				TokenFamily: job.TokenFamily, Model: modelName,
				ResponseModel: acc.responseModel, Tokens: tokens, Samples: valueSamples,
				Success: acc.success, Errors: acc.errors, Error: errMsg,
				Path:        tokenmeta.JoinModel(job.TokenFamily, modelName),
				contentHash: model.HashText(p.Content),
			})
		}
	}
	job.Results = results
	if canceled || job.Status == "canceled" {
		job.Status = "canceled"
		if job.Error == "" {
			job.Error = "校准已取消"
		}
	} else {
		job.Status = "completed"
	}
	job.FinishedAt = model.NowMs()
}

// aggregateCalibrationSamples 按取值依据计算提示词 Token 数，并返回排序后的样本。
func aggregateCalibrationSamples(samples []int, aggregation string) (int, []int) {
	return aggregateCalibrationSamplesWithRaw(samples, aggregation, 0)
}

func aggregateCalibrationSamplesWithRaw(samples []int, aggregation string, rawFirst int) (int, []int) {
	sorted := append([]int(nil), samples...)
	sort.Ints(sorted)
	if len(sorted) == 0 {
		return 0, sorted
	}
	switch aggregation {
	case "raw":
		// 原值取按任务顺序首个成功请求的返回值，不做聚合。
		if rawFirst > 0 {
			return rawFirst, sorted
		}
		return samples[0], sorted
	case "average":
		sum := 0
		for _, v := range sorted {
			sum += v
		}
		return int(math.Round(float64(sum) / float64(len(sorted)))), sorted
	default: // median
		mid := len(sorted) / 2
		if len(sorted)%2 == 1 {
			return sorted[mid], sorted
		}
		return int(math.Round(float64(sorted[mid-1]+sorted[mid]) / 2)), sorted
	}
}

func (s *Server) handlePromptCalibrationGet(w http.ResponseWriter, r *http.Request) {
	job := s.calibrations().get(chi.URLParam(r, "id"))
	if job == nil {
		apiError(w, http.StatusNotFound, "校准任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job.snapshot()})
}

func (s *Server) handlePromptCalibrationCancel(w http.ResponseWriter, r *http.Request) {
	job := s.calibrations().get(chi.URLParam(r, "id"))
	if job == nil {
		apiError(w, http.StatusNotFound, "校准任务不存在")
		return
	}
	job.mu.Lock()
	if job.Status == "running" {
		job.Status = "canceled"
		job.Error = "校准已取消"
		job.FinishedAt = model.NowMs()
	}
	if job.cancel != nil {
		job.cancel()
	}
	job.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"job": job.snapshot()})
}

// handlePromptCalibrationConfirm 在人工审核后将校准结果写入提示词 Token 基准。
func (s *Server) handlePromptCalibrationConfirm(w http.ResponseWriter, r *http.Request) {
	job := s.calibrations().get(chi.URLParam(r, "id"))
	if job == nil {
		apiError(w, http.StatusNotFound, "校准任务不存在")
		return
	}
	job.mu.Lock()
	status := job.Status
	jobFamily := job.TokenFamily
	jobModels := append([]string(nil), job.Models...)
	allowed := map[string]string{}
	for _, res := range job.Results {
		allowed[res.PromptID] = res.contentHash
	}
	job.mu.Unlock()
	if status != "completed" {
		apiError(w, http.StatusBadRequest, "校准尚未完成，无法写入")
		return
	}
	var req struct {
		Items []struct {
			PromptID string `json:"promptId"`
			Family   string `json:"family"`
			Model    string `json:"model"`
			Tokens   int    `json:"tokens"`
		} `json:"items"`
	}
	if err := decodeLenient(r, &req, 1<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(req.Items) == 0 {
		apiError(w, http.StatusBadRequest, "没有可写入的校准结果")
		return
	}

	tax := tokenmeta.Load(s.store)
	type pending struct {
		promptID string
		path     string
		tokens   int
	}
	plan := make([]pending, 0, len(req.Items))
	seenPath := map[string]bool{}
	for i, item := range req.Items {
		pid := strings.TrimSpace(item.PromptID)
		if pid == "" {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("第 %d 条结果缺少提示词", i+1))
			return
		}
		if _, ok := allowed[pid]; !ok {
			apiError(w, http.StatusBadRequest, "提示词不在本次校准范围内")
			return
		}
		family := strings.Trim(strings.TrimSpace(item.Family), "/")
		if family == "" {
			family = jobFamily
		}
		modelName := strings.TrimSpace(item.Model)
		if modelName == "" {
			if len(jobModels) == 1 {
				modelName = jobModels[0]
			} else {
				apiError(w, http.StatusBadRequest, "请填写模型")
				return
			}
		}
		if !tax.HasPath(family) {
			apiError(w, http.StatusBadRequest, "未知的模型家族："+family)
			return
		}
		if tokenmeta.PathDepth(family) != tokenmeta.PlatformDepth {
			apiError(w, http.StatusBadRequest, "模型家族需选择平台级口径（如 gemini/vt），请先在设置中创建")
			return
		}
		if tokenmeta.ModelKey(modelName) == "" {
			apiError(w, http.StatusBadRequest, "模型 ID 无效")
			return
		}
		path := tokenmeta.JoinModel(family, modelName)
		if path == "" || !tax.AcceptsPath(path) {
			apiError(w, http.StatusBadRequest, "无效的 Token 口径路径："+path)
			return
		}
		if seenPath[pid+"\x00"+path] {
			apiError(w, http.StatusBadRequest, "同一提示词与模型路径不能重复提交")
			return
		}
		seenPath[pid+"\x00"+path] = true
		if item.Tokens <= 0 {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("提示词「%s」的 Token 数必须大于 0", pid))
			return
		}
		if item.Tokens > 10000000 {
			apiError(w, http.StatusBadRequest, "Token 数超出上限")
			return
		}
		plan = append(plan, pending{promptID: pid, path: path, tokens: item.Tokens})
	}

	ids := make([]string, 0, len(plan))
	seenIDs := map[string]bool{}
	for _, p := range plan {
		if !seenIDs[p.promptID] {
			seenIDs[p.promptID] = true
			ids = append(ids, p.promptID)
		}
	}
	grouped := map[string]map[string]int{}
	for _, p := range plan {
		if grouped[p.promptID] == nil {
			grouped[p.promptID] = map[string]int{}
		}
		// 相同口径已有基准则覆盖，没有则新增。
		grouped[p.promptID][p.path] = p.tokens
	}
	modelPaths := make([]string, 0, len(plan))
	for _, p := range plan {
		if tokenmeta.PathDepth(p.path) == tokenmeta.MaxDepth {
			modelPaths = append(modelPaths, p.path)
		}
	}
	// 先登记模型口径树节点，失败时不写入提示词基准。
	if err := tokenmeta.EnsureModelPaths(s.store, modelPaths); err != nil {
		apiError(w, http.StatusInternalServerError, "登记模型口径失败："+err.Error())
		return
	}
	patches := make([]store.PromptOverridePatch, 0, len(ids))
	for _, id := range ids {
		patches = append(patches, store.PromptOverridePatch{
			PromptID:            id,
			ExpectedContentHash: allowed[id],
			Overrides:           grouped[id],
		})
	}
	updated, err := s.store.ApplyPromptTokenOverrides(patches)
	if err != nil {
		var changed *store.PromptContentChangedError
		if errors.As(err, &changed) {
			apiError(w, http.StatusBadRequest, changed.Error())
			return
		}
		var missing *store.PromptNotFoundError
		if errors.As(err, &missing) {
			apiError(w, http.StatusBadRequest, "提示词不存在或已被删除")
			return
		}
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range updated {
		applyPromptOverrideState(&updated[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": updated})
}
