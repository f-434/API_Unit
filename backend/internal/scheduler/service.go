package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"strings"
	"sync"
	"time"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/store"
)

// Service 轮询到期的定时任务并通过 engine.Manager 启动各模块运行。
type Service struct {
	st       *store.Store
	manager  *engine.Manager
	interval time.Duration
	mu       sync.Mutex
	running  map[string]bool
}

func New(st *store.Store, manager *engine.Manager) *Service {
	return &Service{
		st: st, manager: manager,
		interval: 20 * time.Second,
		running:  map[string]bool{},
	}
}

// Start 启动后台调度循环；ctx 取消后退出。
func (s *Service) Start(ctx context.Context) {
	if err := s.st.ResetScheduledTaskRunning(); err != nil {
		log.Printf("reset scheduled tasks: %v", err)
	}
	go s.loop(ctx)
}

func (s *Service) loop(ctx context.Context) {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	s.Tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Tick(ctx)
		}
	}
}

// Tick 检查一次到期任务；可单独调用便于测试。
func (s *Service) Tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	now := time.Now()
	tasks, err := s.st.ListDueScheduledTasks(now.UnixMilli())
	if err != nil {
		log.Printf("list due scheduled tasks: %v", err)
		return
	}
	for _, task := range tasks {
		if ctx.Err() != nil {
			return
		}
		if !s.claim(task.ID) {
			continue
		}
		cron, err := ParseCron(task.Schedule)
		if err != nil {
			s.release(task.ID)
			_ = s.st.FinishScheduledTaskRun(task.ID, "failed", "Cron 表达式无效: "+err.Error(), nil, 0)
			continue
		}
		next := cron.Next(now)
		var nextMs int64
		if !next.IsZero() {
			nextMs = next.UnixMilli()
		}
		if err := s.st.MarkScheduledTaskRunning(task.ID, now.UnixMilli(), nextMs); err != nil {
			log.Printf("mark scheduled task running %s: %v", task.ID, err)
			s.release(task.ID)
			continue
		}
		go func(t model.ScheduledTask) {
			defer s.release(t.ID)
			s.execute(ctx, t)
		}(task)
	}
}

func (s *Service) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running[id] {
		return false
	}
	s.running[id] = true
	return true
}

func (s *Service) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, id)
}

func (s *Service) execute(ctx context.Context, task model.ScheduledTask) {
	results := make([]model.ScheduleRunResult, 0, len(task.Modules)*len(task.Targets))
	for _, kind := range task.Modules {
		if ctx.Err() != nil {
			results = append(results, model.ScheduleRunResult{
				Kind: kind, Title: s.manager.Title(kind), Status: string(model.StatusInterrupted), Error: "服务关闭，任务中断",
			})
			continue
		}
		for _, target := range task.Targets {
			if ctx.Err() != nil {
				results = append(results, model.ScheduleRunResult{
					Kind: kind, Title: s.manager.Title(kind), TargetID: target.TargetID,
					TargetName: target.TargetName, Models: append([]string{}, target.Models...),
					Status: string(model.StatusInterrupted), Error: "服务关闭，任务中断",
				})
				continue
			}
			results = append(results, s.runOne(ctx, task, kind, target))
		}
	}

	status := scheduleOverallStatus(results)
	var notes []string
	for _, r := range results {
		if strings.TrimSpace(r.Error) != "" {
			notes = append(notes, fmt.Sprintf("%s/%s: %s", r.Title, r.TargetName, r.Error))
		}
	}
	if task.NotifyEmail {
		if err := s.sendTaskEmail(ctx, task, results); err != nil {
			notes = append(notes, "邮件通知: "+err.Error())
		}
	}
	nextMs := int64(0)
	// 运行期间任务可能被编辑或停止，下次触发时间以最新的任务定义为准。
	schedule := task.Schedule
	if latest, err := s.st.GetScheduledTask(task.ID); err == nil && latest != nil {
		schedule = latest.Schedule
	}
	if cron, err := ParseCron(schedule); err == nil {
		if next := cron.Next(time.Now()); !next.IsZero() {
			nextMs = next.UnixMilli()
		}
	}
	if err := s.st.FinishScheduledTaskRun(task.ID, status, strings.Join(notes, "；"), results, nextMs); err != nil {
		log.Printf("finish scheduled task %s: %v", task.ID, err)
	}
}

func (s *Service) runOne(ctx context.Context, task model.ScheduledTask, kind model.RunKind, target model.ScheduleTaskTarget) model.ScheduleRunResult {
	targetName := strings.TrimSpace(target.TargetName)
	if targetName == "" {
		if t, err := s.st.GetTarget(target.TargetID, false); err == nil {
			targetName = t.Name
		}
	}
	res := model.ScheduleRunResult{
		Kind: kind, Title: s.manager.Title(kind), TargetID: target.TargetID,
		TargetName: targetName, Models: append([]string{}, target.Models...),
	}
	raw, err := BuildRunConfig(s.st, kind, target)
	if err != nil {
		res.Status = string(model.StatusFailed)
		res.Error = err.Error()
		res.Brief = "配置生成失败: " + err.Error()
		return res
	}
	run, err := s.manager.Start(kind, raw)
	if err != nil {
		res.Status = string(model.StatusFailed)
		res.Error = err.Error()
		res.Brief = "启动失败: " + err.Error()
		return res
	}
	res.RunID = run.ID
	finished, err := s.waitRun(ctx, run.ID)
	if err != nil {
		res.Status = string(model.StatusInterrupted)
		res.Error = err.Error()
		res.Brief = "等待运行结束失败: " + err.Error()
		return res
	}
	res.Status = string(finished.Status)
	res.Error = finished.Error
	var summary model.RunSummary
	if strings.TrimSpace(finished.Summary) != "" {
		_ = json.Unmarshal([]byte(finished.Summary), &summary)
	}
	res.Total = summary.Total
	res.Success = summary.Success
	res.Failed = summary.Failed
	res.SuccessRate = summary.SuccessRate
	res.ElapsedMs = summary.ElapsedMs
	res.Cost = summary.Cost
	res.Brief = BuildBrief(kind, summary)
	return res
}

func (s *Service) waitRun(ctx context.Context, runID string) (*model.Run, error) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		run, err := s.st.GetRun(runID)
		if err != nil {
			return nil, err
		}
		if isTerminalStatus(run.Status) {
			return run, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func isTerminalStatus(status model.RunStatus) bool {
	switch status {
	case model.StatusCompleted, model.StatusStopped, model.StatusFailed, model.StatusInterrupted:
		return true
	}
	return false
}

func scheduleOverallStatus(results []model.ScheduleRunResult) string {
	if len(results) == 0 {
		return "failed"
	}
	completed, stopped, failed := 0, 0, 0
	for _, r := range results {
		switch r.Status {
		case string(model.StatusCompleted):
			completed++
		case string(model.StatusStopped):
			stopped++
		default:
			failed++
		}
	}
	switch {
	case completed == len(results):
		return "completed"
	case completed > 0:
		return "partial"
	case stopped == len(results):
		return "stopped"
	default:
		return "failed"
	}
}

func (s *Service) sendTaskEmail(ctx context.Context, task model.ScheduledTask, results []model.ScheduleRunResult) error {
	cfg, err := LoadEmailConfig(s.st)
	if err != nil {
		return fmt.Errorf("读取邮件配置失败: %w", err)
	}
	if !cfg.Enabled {
		return fmt.Errorf("邮件服务未启用")
	}
	if err := requireEmailConfig(cfg); err != nil {
		return fmt.Errorf("邮件服务未配置完整: %w", err)
	}
	subject, htmlBody, textBody := BuildTaskEmail(task, results, time.Now(), s.manager)
	return SendEmail(ctx, cfg, subject, htmlBody, textBody)
}

func statusLabel(status string) string {
	switch status {
	case "completed":
		return "完成"
	case "partial":
		return "部分失败"
	case "failed":
		return "失败"
	case "running":
		return "运行中"
	case "interrupted":
		return "已中断"
	case "stopped":
		return "已停止"
	default:
		return status
	}
}

// BuildTaskEmail 生成定时任务结果邮件的主题、HTML 正文与纯文本正文。
func BuildTaskEmail(task model.ScheduledTask, results []model.ScheduleRunResult, runAt time.Time, manager *engine.Manager) (string, string, string) {
	overall := scheduleOverallStatus(results)
	subject := fmt.Sprintf("[API Unit] 定时任务「%s」%s", task.Name, statusLabel(overall))
	modules := make([]string, 0, len(task.Modules))
	for _, kind := range task.Modules {
		title := ""
		if manager != nil {
			title = manager.Title(kind)
		}
		if title == "" {
			title = string(kind)
		}
		modules = append(modules, title)
	}
	targetLines := make([]string, 0, len(task.Targets))
	for _, t := range task.Targets {
		name := t.TargetName
		if name == "" {
			name = t.TargetID
		}
		targetLines = append(targetLines, fmt.Sprintf("%s：%s", name, strings.Join(t.Models, "、")))
	}

	var text strings.Builder
	fmt.Fprintf(&text, "任务：%s\n", task.Name)
	fmt.Fprintf(&text, "状态：%s\n", statusLabel(overall))
	fmt.Fprintf(&text, "执行时间：%s\n", runAt.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&text, "测试项目：%s\n", strings.Join(modules, "、"))
	fmt.Fprintf(&text, "目标与模型：%s\n\n", strings.Join(targetLines, "；"))
	for i, r := range results {
		title := r.Title
		if title == "" {
			title = string(r.Kind)
		}
		fmt.Fprintf(&text, "%d. %s | %s | %s | %s\n", i+1, title, r.TargetName, strings.Join(r.Models, "、"), statusLabel(r.Status))
		if r.Brief != "" {
			fmt.Fprintf(&text, "   %s\n", r.Brief)
		}
		if r.Error != "" {
			fmt.Fprintf(&text, "   错误：%s\n", r.Error)
		}
	}

	var h strings.Builder
	h.WriteString(`<div style="font-family:-apple-system,Segoe UI,Microsoft YaHei,sans-serif;color:#1d2129;font-size:14px;line-height:1.6">`)
	fmt.Fprintf(&h, `<h2 style="font-size:18px;margin:0 0 12px">定时任务：%s</h2>`, html.EscapeString(task.Name))
	fmt.Fprintf(&h, `<p style="margin:0 0 4px"><b>状态：</b>%s　<b>执行时间：</b>%s</p>`, html.EscapeString(statusLabel(overall)), html.EscapeString(runAt.Format("2006-01-02 15:04:05")))
	fmt.Fprintf(&h, `<p style="margin:0 0 4px"><b>测试项目：</b>%s</p>`, html.EscapeString(strings.Join(modules, "、")))
	fmt.Fprintf(&h, `<p style="margin:0 0 12px"><b>目标与模型：</b>%s</p>`, html.EscapeString(strings.Join(targetLines, "；")))
	h.WriteString(`<table border="1" cellspacing="0" cellpadding="6" style="border-collapse:collapse;width:100%;font-size:13px">`)
	h.WriteString(`<tr style="background:#f5f7fa"><th align="left">测试项目</th><th align="left">渠道</th><th align="left">模型</th><th align="left">状态</th><th align="left">关键结果简报</th></tr>`)
	for _, r := range results {
		title := r.Title
		if title == "" {
			title = string(r.Kind)
		}
		brief := r.Brief
		if r.Error != "" {
			if brief != "" {
				brief += "；"
			}
			brief += "错误：" + r.Error
		}
		fmt.Fprintf(&h, `<tr><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td>%s</td></tr>`,
			html.EscapeString(title), html.EscapeString(r.TargetName), html.EscapeString(strings.Join(r.Models, "、")),
			html.EscapeString(statusLabel(r.Status)), html.EscapeString(brief))
	}
	h.WriteString(`</table></div>`)
	return subject, h.String(), text.String()
}

// BuildBrief 从运行汇总里提取适合邮件展示的关键结果简报。
func BuildBrief(kind model.RunKind, summary model.RunSummary) string {
	parts := make([]string, 0, 6)
	if summary.Planned > 0 || summary.Total > 0 || summary.Success > 0 || summary.Failed > 0 {
		parts = append(parts, fmt.Sprintf("请求 %d，成功 %d，失败 %d，成功率 %.1f%%",
			summary.Total, summary.Success, summary.Failed, summary.SuccessRate))
	}
	data := toMap(summary.Data)
	inner := mapField(data, "summary")
	switch kind {
	case model.KindStress:
		parts = append(parts, fmt.Sprintf("QPS %.2f，RPM %.2f", summary.QPS, summary.RPM))
	case model.KindInjection:
		parts = append(parts, fmt.Sprintf("ASR %.1f%%", summary.ASR))
	case model.KindCacheHit:
		if inner != nil {
			parts = append(parts, fmt.Sprintf("命中率 %.1f%%，缓存占比 %.1f%%",
				floatField(inner, "hitRate"), floatField(inner, "cacheRate")))
		}
	case model.KindAuthenticity:
		if inner != nil {
			parts = append(parts, fmt.Sprintf("通过 %d，较可信 %d，可疑 %d，仿冒 %d，证据不足 %d，错误 %d",
				intField(inner, "authentic"), intField(inner, "likely"), intField(inner, "suspicious"),
				intField(inner, "counterfeit"), intField(inner, "inconclusive"), intField(inner, "error")))
		}
	case model.KindClaudeSignature:
		if inner != nil {
			parts = append(parts, fmt.Sprintf("通过 %d，可疑 %d，证据不足 %d，错误 %d",
				intField(inner, "passed"), intField(inner, "suspicious"), intField(inner, "inconclusive"), intField(inner, "errors")))
			if intField(inner, "withTimestamp") > 0 || intField(inner, "timestampMissing") > 0 || intField(inner, "timestampNone") > 0 {
				parts = append(parts, fmt.Sprintf("时间戳：有 %d，当前 %d，偏差 %d，异常 %d，无时间戳 %d",
					intField(inner, "withTimestamp"), intField(inner, "timestampCurrent"), intField(inner, "timestampDrift"),
					intField(inner, "timestampStale"), intField(inner, "timestampMissing")+intField(inner, "timestampNone")))
			}
		}
	case model.KindImageDetection:
		if inner != nil {
			parts = append(parts, fmt.Sprintf("通过 %d，失败 %d，N/A %d，C2PA 检出 %d，SynthID 检出 %d",
				intField(inner, "passed"), intField(inner, "failed"), intField(inner, "na"),
				intField(inner, "c2paDetected"), intField(inner, "synthIdDetected")))
		}
	case model.KindTokenAudit:
		if data != nil {
			if anomalies, ok := data["anomalies"].([]any); ok {
				parts = append(parts, fmt.Sprintf("异常 %d 项，缺失 usage %d", len(anomalies), intField(data, "missingUsage")))
			}
		}
	case model.KindRequestDiff:
		if data != nil {
			parts = append(parts, fmt.Sprintf("快照 %d，发现 %d 项", intField(data, "snapshotCount"), intField(data, "findingCount")))
		}
	}
	if summary.ElapsedMs > 0 {
		parts = append(parts, "耗时 "+formatDuration(summary.ElapsedMs))
	}
	if summary.Cost > 0 {
		parts = append(parts, fmt.Sprintf("成本 $%.4f", summary.Cost))
	}
	return strings.Join(parts, "；")
}

func toMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func mapField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	if inner, ok := m[key].(map[string]any); ok {
		return inner
	}
	return nil
}

func intField(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func floatField(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

func formatDuration(ms float64) string {
	if ms < 1000 {
		return fmt.Sprintf("%.0f ms", ms)
	}
	sec := ms / 1000
	if sec < 60 {
		return fmt.Sprintf("%.1fs", sec)
	}
	m := int(sec / 60)
	s := int(sec) % 60
	if m < 60 {
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}
