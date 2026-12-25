package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"apiunit/internal/model"
	"apiunit/internal/scheduler"
)

type quickSchemeReq struct {
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Modules       []string       `json:"modules"`
	ModuleConfigs map[string]any `json:"moduleConfigs"`
}

func (s *Server) normalizeQuickSchemeReq(req quickSchemeReq) (*model.QuickScheme, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("请填写方案名称")
	}
	if len([]rune(name)) > 120 {
		return nil, fmt.Errorf("方案名称不能超过 120 个字符")
	}
	desc := strings.TrimSpace(req.Description)
	if len([]rune(desc)) > 500 {
		return nil, fmt.Errorf("方案说明不能超过 500 个字符")
	}
	moduleSet := map[model.RunKind]bool{}
	modules := make([]model.RunKind, 0, len(req.Modules))
	for _, raw := range req.Modules {
		kind := model.RunKind(strings.TrimSpace(raw))
		if kind == "" || moduleSet[kind] {
			continue
		}
		if s.manager.Title(kind) == "" {
			return nil, fmt.Errorf("未知测试类型: %s", raw)
		}
		moduleSet[kind] = true
		modules = append(modules, kind)
	}
	if len(modules) == 0 {
		return nil, fmt.Errorf("请至少选择一个测试项目")
	}
	if len(modules) > 8 {
		return nil, fmt.Errorf("测试项目不能超过 8 个")
	}
	configs := map[string]any{}
	for rawKind, cfg := range req.ModuleConfigs {
		kind := model.RunKind(strings.TrimSpace(rawKind))
		if kind == "" || !moduleSet[kind] {
			continue
		}
		switch cfg.(type) {
		case map[string]any:
			configs[string(kind)] = cfg
		case nil:
		default:
			return nil, fmt.Errorf("模块 %s 的配置必须是 JSON 对象", rawKind)
		}
	}
	if b, err := json.Marshal(configs); err == nil && len(b) > 1<<20 {
		return nil, fmt.Errorf("模块配置过大（上限 1MB）")
	}

	// 用临时上游验证各模块参数，与真正运行时保持同一套 BuildRunConfig / Validate。
	tempID := model.NewID("qt_validate_")
	validationModels := []string{"placeholder-model"}
	s.store.RegisterTransientTarget(model.TargetSecret{
		Target: model.Target{
			ID: tempID, Name: "scheme-validate", BaseURL: "https://example.com",
			Protocol: model.ProtocolAuto, ModelCount: len(validationModels),
		},
		APIKey: "sk-validate",
	})
	defer s.store.RemoveTransientTarget(tempID)
	spec := model.ScheduleTaskTarget{TargetID: tempID, Models: validationModels}
	for _, kind := range modules {
		var override map[string]any
		if m, ok := configs[string(kind)].(map[string]any); ok {
			override = m
		}
		raw, err := scheduler.BuildRunConfig(s.store, s.manager, kind, spec, override)
		if err != nil {
			return nil, fmt.Errorf("%s 配置无效: %w", s.manager.Title(kind), err)
		}
		if err := s.manager.ValidateConfig(kind, raw); err != nil {
			return nil, fmt.Errorf("%s 配置无效: %w", s.manager.Title(kind), err)
		}
	}
	return &model.QuickScheme{Name: name, Description: desc, Modules: modules, ModuleConfigs: configs}, nil
}

func (s *Server) handleQuickSchemesList(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListQuickSchemes()
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleQuickSchemeCreate(w http.ResponseWriter, r *http.Request) {
	var req quickSchemeReq
	if err := decode(r, &req, 2<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	q, err := s.normalizeQuickSchemeReq(req)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveQuickScheme(q); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": q})
}

func (s *Server) handleQuickSchemeUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetQuickScheme(id)
	if err != nil {
		apiError(w, http.StatusNotFound, "测试方案不存在")
		return
	}
	var req quickSchemeReq
	if err := decode(r, &req, 2<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	q, err := s.normalizeQuickSchemeReq(req)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing.Name = q.Name
	existing.Description = q.Description
	existing.Modules = q.Modules
	existing.ModuleConfigs = q.ModuleConfigs
	if err := s.store.SaveQuickScheme(existing); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": existing})
}

func (s *Server) handleQuickSchemeDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteQuickScheme(chi.URLParam(r, "id")); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

type quickStartReq struct {
	Name          string         `json:"name"`
	TargetID      string         `json:"targetId"`
	BaseURL       string         `json:"baseUrl"`
	APIKey        string         `json:"apiKey"`
	TokenFamily   string         `json:"tokenFamily"`
	SchemeID      string         `json:"schemeId"`
	Models        []string       `json:"models"`
	Modules       []string       `json:"modules"`
	ModuleConfigs map[string]any `json:"moduleConfigs"`
}

type quickRunPlan struct {
	kind model.RunKind
	raw  json.RawMessage
	run  *model.Run
}

func (s *Server) handleQuickStart(w http.ResponseWriter, r *http.Request) {
	var req quickStartReq
	if err := decode(r, &req, 2<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 普通模式使用项目配置中的测试方案；高级模式直接由请求提供模块与模块参数。
	modules := make([]model.RunKind, 0)
	var moduleConfigs map[string]any
	sourceName := "自定义配置"
	if schemeID := strings.TrimSpace(req.SchemeID); schemeID != "" {
		scheme, err := s.store.GetQuickScheme(schemeID)
		if err != nil {
			apiError(w, http.StatusBadRequest, "测试方案不存在")
			return
		}
		modules = scheme.Modules
		moduleConfigs = scheme.ModuleConfigs
		sourceName = scheme.Name
	} else {
		if len(req.Modules) == 0 {
			apiError(w, http.StatusBadRequest, "请选择测试方案或配置测试项目")
			return
		}
		normalized, err := s.normalizeQuickSchemeReq(quickSchemeReq{
			Name: "custom", Modules: req.Modules, ModuleConfigs: req.ModuleConfigs,
		})
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		modules = normalized.Modules
		moduleConfigs = normalized.ModuleConfigs
	}
	// 可直接使用已保存的上游；未提供 targetId 时沿用临时 URL / Key。
	var savedTarget *model.TargetSecret
	if targetID := strings.TrimSpace(req.TargetID); targetID != "" {
		saved, err := s.store.GetTarget(targetID, false)
		if err != nil {
			apiError(w, http.StatusBadRequest, "上游不存在或已被删除")
			return
		}
		savedTarget = saved
		if name := strings.TrimSpace(saved.Name); name != "" {
			sourceName = name
		}
	}
	name := strings.TrimSpace(req.Name)
	if len([]rune(name)) > 120 {
		apiError(w, http.StatusBadRequest, "测试名称不能超过 120 个字符")
		return
	}
	batchName := name
	if batchName == "" {
		batchName = fmt.Sprintf("快速测试 · %s · %s", sourceName, time.Now().Format("01-02 15:04"))
	}
	seenModels := map[string]bool{}
	models := make([]string, 0, len(req.Models))
	for _, m := range req.Models {
		m = strings.TrimSpace(m)
		if m == "" || seenModels[m] {
			continue
		}
		seenModels[m] = true
		models = append(models, m)
	}
	if len(models) == 0 {
		apiError(w, http.StatusBadRequest, "请至少选择一个测试模型")
		return
	}
	if len(models) > 64 {
		apiError(w, http.StatusBadRequest, "模型数量不能超过 64 个")
		return
	}
	targetID := ""
	cleanupTarget := false
	pendingFamilyUpdate := ""
	if savedTarget != nil {
		targetID = savedTarget.ID
		if nextFamily := strings.TrimSpace(req.TokenFamily); nextFamily != "" {
			family, err := s.resolveTokenFamily(&nextFamily, savedTarget.TokenFamily)
			if err != nil {
				apiError(w, http.StatusBadRequest, err.Error())
				return
			}
			if family != savedTarget.TokenFamily {
				pendingFamilyUpdate = family
			}
		}
	} else {
		key := strings.TrimSpace(req.APIKey)
		t, _, err := validateTarget(targetReq{
			Name: batchName, BaseURL: req.BaseURL, Protocol: "auto", APIKey: &key,
		})
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		family, err := s.resolveTokenFamily(&req.TokenFamily, "")
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		t.ID = model.NewID("qt_")
		t.TokenFamily = family
		t.ModelCount = len(models)
		t.CreatedAt = model.NowMs()
		t.UpdatedAt = t.CreatedAt
		tempTarget := model.TargetSecret{Target: *t, APIKey: key}
		tempTarget.HasKey = key != ""
		if key != "" {
			tempTarget.KeyMasked = model.MaskKey(key)
		}
		s.store.RegisterTransientTarget(tempTarget)
		cleanupTarget = true
		defer func() {
			if cleanupTarget {
				s.store.RemoveTransientTarget(t.ID)
			}
		}()
		targetID = t.ID
	}

	spec := model.ScheduleTaskTarget{TargetID: targetID, TargetName: batchName, Models: models}
	batchID := model.NewID("qb_")
	plans := make([]quickRunPlan, 0, len(modules))
	for _, kind := range modules {
		var override map[string]any
		if m, ok := moduleConfigs[string(kind)].(map[string]any); ok {
			override = m
		}
		raw, err := scheduler.BuildRunConfig(s.store, s.manager, kind, spec, override)
		if err != nil {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("%s 配置生成失败: %v", s.manager.Title(kind), err))
			return
		}
		if err := s.manager.ValidateConfig(kind, raw); err != nil {
			apiError(w, http.StatusBadRequest, fmt.Sprintf("%s 配置无效: %v", s.manager.Title(kind), err))
			return
		}
		run := &model.Run{
			ID: model.NewID("r_"), Kind: kind, Status: model.StatusQueued,
			Config: string(raw), Source: "quick_start", BatchID: batchID, BatchName: batchName,
		}
		if err := s.store.CreateRun(run); err != nil {
			for _, p := range plans {
				_ = s.store.DeleteRun(p.run.ID)
			}
			apiError(w, http.StatusInternalServerError, "创建测试记录失败: "+err.Error())
			return
		}
		plans = append(plans, quickRunPlan{kind: kind, raw: raw, run: run})
	}

	// 只在全部配置校验与运行记录创建成功后再回写已保存上游的 Token 口径，
	// 避免请求失败时留下半更新状态。
	if pendingFamilyUpdate != "" && savedTarget != nil {
		if err := s.store.UpdateTargetTokenFamily(savedTarget.ID, pendingFamilyUpdate); err != nil {
			for _, p := range plans {
				_ = s.store.DeleteRun(p.run.ID)
			}
			apiError(w, http.StatusInternalServerError, "更新上游 Token 口径失败: "+err.Error())
			return
		}
	}

	cleanupTarget = false
	s.executeQuickBatch(targetID, plans)
	runs := make([]map[string]any, 0, len(plans))
	for _, p := range plans {
		runs = append(runs, map[string]any{
			"id": p.run.ID, "kind": string(p.kind), "title": s.manager.Title(p.kind),
			"run": p.run,
		})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"batchId": batchID, "batchName": batchName, "source": "quick_start", "runs": runs,
	})
}

func (s *Server) executeQuickBatch(targetID string, plans []quickRunPlan) {
	go func() {
		defer s.store.RemoveTransientTarget(targetID)
		// 同一批次的测试同时启动，不再等待前一个项目结束。
		var wg sync.WaitGroup
		for _, plan := range plans {
			plan := plan
			wg.Add(1)
			go func() {
				defer wg.Done()
				if !s.waitQuickStart(plan) {
					return
				}
				s.waitQuickRunTerminal(plan.run.ID)
			}()
		}
		wg.Wait()
	}()
}

func (s *Server) waitQuickStart(plan quickRunPlan) bool {
	for {
		cur, err := s.store.GetRun(plan.run.ID)
		if err != nil || cur.Status != model.StatusQueued {
			return false
		}
		_, err = s.manager.StartExisting(plan.kind, plan.raw, plan.run.ID)
		if err == nil {
			return true
		}
		if strings.Contains(err.Error(), "当前已有") {
			time.Sleep(time.Second)
			continue
		}
		_ = s.store.FinishRun(plan.run.ID, model.StatusFailed, model.RunSummary{}, "启动失败: "+err.Error())
		return false
	}
}

func (s *Server) waitQuickRunTerminal(runID string) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for range ticker.C {
		run, err := s.store.GetRun(runID)
		if err != nil {
			return
		}
		switch run.Status {
		case model.StatusCompleted, model.StatusStopped, model.StatusFailed, model.StatusInterrupted:
			// FinishSession 会在 FinishRun 之后刷出最后一批 item；等待会话
			// 彻底结束再清理临时上游，避免末批结果漏掉 URL 脱敏。
			if s.manager.Session(runID) == nil {
				return
			}
		}
	}
}
