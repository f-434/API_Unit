package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"apiunit/internal/model"
	"apiunit/internal/scheduler"
)

type scheduleReq struct {
	Name          string                     `json:"name"`
	Schedule      string                     `json:"schedule"`
	Targets       []model.ScheduleTaskTarget `json:"targets"`
	Modules       []string                   `json:"modules"`
	ModuleConfigs map[string]any             `json:"moduleConfigs"`
	NotifyEmail   *bool                      `json:"notifyEmail"`
	Enabled       bool                       `json:"enabled"`
}

type normalizedSchedule struct {
	name     string
	schedule string
	targets  []model.ScheduleTaskTarget
	modules  []model.RunKind
	configs  map[string]any
	notify   bool
}

func (s *Server) normalizeScheduleReq(req scheduleReq) (*normalizedSchedule, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("请填写任务名称")
	}
	if len([]rune(name)) > 120 {
		return nil, fmt.Errorf("任务名称不能超过 120 个字符")
	}
	expr := strings.TrimSpace(req.Schedule)
	cron, err := scheduler.ParseCron(expr)
	if err != nil {
		return nil, err
	}
	if cron.Next(time.Now()).IsZero() {
		return nil, fmt.Errorf("Cron 表达式在可预见时间内没有触发时间")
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
		return nil, fmt.Errorf("请至少勾选一个测试内容")
	}
	if len(modules) > 8 {
		return nil, fmt.Errorf("测试内容不能超过 8 个")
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
	index := map[string]int{}
	targets := make([]model.ScheduleTaskTarget, 0, len(req.Targets))
	for _, raw := range req.Targets {
		targetID := strings.TrimSpace(raw.TargetID)
		if targetID == "" {
			continue
		}
		target, err := s.store.GetTarget(targetID, false)
		if err != nil {
			return nil, fmt.Errorf("目标不存在: %s", targetID)
		}
		seenModels := map[string]bool{}
		models := make([]string, 0, len(raw.Models))
		for _, m := range raw.Models {
			m = strings.TrimSpace(m)
			if m == "" || seenModels[m] {
				continue
			}
			seenModels[m] = true
			models = append(models, m)
		}
		if len(models) == 0 {
			return nil, fmt.Errorf("目标 %s 还没有选择模型", target.Name)
		}
		if idx, ok := index[targetID]; ok {
			existing := map[string]bool{}
			for _, m := range targets[idx].Models {
				existing[m] = true
			}
			for _, m := range models {
				if !existing[m] {
					targets[idx].Models = append(targets[idx].Models, m)
				}
			}
			continue
		}
		index[targetID] = len(targets)
		targets = append(targets, model.ScheduleTaskTarget{
			TargetID: targetID, TargetName: target.Name, Models: models,
		})
		if len(targets) > 16 {
			return nil, fmt.Errorf("目标渠道不能超过 16 个")
		}
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("请至少选择一个目标渠道和模型")
	}
	// 对每个模块 × 目标套用与真实运行一致的配置合并和校验，非法参数在保存时即拒绝。
	for _, kind := range modules {
		title := s.manager.Title(kind)
		var override map[string]any
		if m, ok := configs[string(kind)].(map[string]any); ok {
			override = m
		}
		for _, target := range targets {
			raw, err := scheduler.BuildRunConfig(s.store, s.manager, kind, target, override)
			if err != nil {
				return nil, fmt.Errorf("%s 配置无效: %w", title, err)
			}
			if err := s.manager.ValidateConfig(kind, raw); err != nil {
				return nil, fmt.Errorf("%s 配置无效: %w", title, err)
			}
		}
	}
	notify := true
	if req.NotifyEmail != nil {
		notify = *req.NotifyEmail
	}
	return &normalizedSchedule{
		name: name, schedule: expr, targets: targets, modules: modules,
		configs: configs, notify: notify,
	}, nil
}

func (s *Server) enrichScheduledTask(t *model.ScheduledTask) {
	if t == nil {
		return
	}
	names, err := s.store.TargetNames()
	if err != nil {
		return
	}
	for i := range t.Targets {
		if name := strings.TrimSpace(names[t.Targets[i].TargetID]); name != "" {
			t.Targets[i].TargetName = name
		}
	}
	for i := range t.LastResults {
		if raws := t.LastResults[i]; raws.Title == "" {
			t.LastResults[i].Title = s.manager.Title(raws.Kind)
		}
		if name := strings.TrimSpace(names[t.LastResults[i].TargetID]); name != "" {
			t.LastResults[i].TargetName = name
		}
	}
}

func (s *Server) handleSchedulesList(w http.ResponseWriter, r *http.Request) {
	tasks, err := s.store.ListScheduledTasks()
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range tasks {
		s.enrichScheduledTask(&tasks[i])
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tasks})
}

func (s *Server) handleScheduleCreate(w http.ResponseWriter, r *http.Request) {
	var req scheduleReq
	if err := decode(r, &req, 2<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	norm, err := s.normalizeScheduleReq(req)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	task := &model.ScheduledTask{
		Name: norm.name, Schedule: norm.schedule, Targets: norm.targets, Modules: norm.modules,
		ModuleConfigs: norm.configs, NotifyEmail: norm.notify, Enabled: req.Enabled,
	}
	if task.Enabled {
		if cron, err := scheduler.ParseCron(norm.schedule); err == nil {
			task.NextRunAt = cron.Next(time.Now()).UnixMilli()
		}
	}
	if err := s.store.CreateScheduledTask(task); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.enrichScheduledTask(task)
	writeJSON(w, http.StatusCreated, map[string]any{"item": task})
}

func (s *Server) handleScheduleUpdate(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	existing, err := s.store.GetScheduledTask(id)
	if err != nil {
		apiError(w, http.StatusNotFound, "定时任务不存在")
		return
	}
	var req scheduleReq
	if err := decode(r, &req, 2<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	norm, err := s.normalizeScheduleReq(req)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing.Name = norm.name
	existing.Schedule = norm.schedule
	existing.Targets = norm.targets
	existing.Modules = norm.modules
	existing.ModuleConfigs = norm.configs
	existing.NotifyEmail = norm.notify
	if existing.Enabled {
		cron, _ := scheduler.ParseCron(norm.schedule)
		if next := cron.Next(time.Now()); !next.IsZero() {
			existing.NextRunAt = next.UnixMilli()
		}
	} else {
		existing.NextRunAt = 0
	}
	if err := s.store.UpdateScheduledTask(existing); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.enrichScheduledTask(existing)
	writeJSON(w, http.StatusOK, map[string]any{"item": existing})
}

func (s *Server) handleScheduleDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteScheduledTask(chi.URLParam(r, "id")); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScheduleStart(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	task, err := s.store.GetScheduledTask(id)
	if err != nil {
		apiError(w, http.StatusNotFound, "定时任务不存在")
		return
	}
	cron, err := scheduler.ParseCron(task.Schedule)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	next := cron.Next(time.Now())
	if next.IsZero() {
		apiError(w, http.StatusBadRequest, "Cron 表达式没有可执行的下一次时间")
		return
	}
	if err := s.store.SetScheduledTaskEnabled(id, true, next.UnixMilli()); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if updated, err := s.store.GetScheduledTask(id); err == nil {
		s.enrichScheduledTask(updated)
		writeJSON(w, http.StatusOK, map[string]any{"item": updated})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScheduleStop(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := s.store.GetScheduledTask(id); err != nil {
		apiError(w, http.StatusNotFound, "定时任务不存在")
		return
	}
	if err := s.store.SetScheduledTaskEnabled(id, false, 0); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if updated, err := s.store.GetScheduledTask(id); err == nil {
		s.enrichScheduledTask(updated)
		writeJSON(w, http.StatusOK, map[string]any{"item": updated})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScheduleRun(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := s.store.GetScheduledTask(id); err != nil {
		apiError(w, http.StatusNotFound, "定时任务不存在")
		return
	}
	if s.scheduler == nil {
		apiError(w, http.StatusServiceUnavailable, "调度器未启动")
		return
	}
	if err := s.scheduler.RunNow(id); err != nil {
		apiError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

// ---------------- 邮件服务配置 ----------------

type emailConfigReq struct {
	Enabled       bool     `json:"enabled"`
	Host          string   `json:"host"`
	Port          int      `json:"port"`
	Security      string   `json:"security"`
	Username      string   `json:"username"`
	Password      string   `json:"password"`
	ClearPassword bool     `json:"clearPassword"`
	From          string   `json:"from"`
	To            []string `json:"to"`
	SiteURL       string   `json:"siteUrl"`
}

func (s *Server) handleEmailConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := scheduler.LoadEmailConfig(s.store)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": scheduler.MaskEmailConfig(cfg)})
}

func (s *Server) handleEmailConfigSave(w http.ResponseWriter, r *http.Request) {
	var req emailConfigReq
	if err := decode(r, &req, 1<<20); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, _ := scheduler.LoadEmailConfig(s.store)
	next := scheduler.EmailConfig{
		Enabled: req.Enabled, Host: req.Host, Port: req.Port, Security: req.Security,
		Username: req.Username, Password: req.Password, From: req.From, To: req.To,
		SiteURL: req.SiteURL,
	}
	scheduler.MergeEmailPassword(&next, existing, req.ClearPassword)
	if err := scheduler.SaveEmailConfig(s.store, next); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	saved, err := scheduler.LoadEmailConfig(s.store)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": scheduler.MaskEmailConfig(saved)})
}

func (s *Server) handleEmailTest(w http.ResponseWriter, r *http.Request) {
	cfg, err := scheduler.LoadEmailConfig(s.store)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.From) == "" || len(cfg.To) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "请先填写并保存 SMTP 主机、发件人和收件人"})
		return
	}
	if !cfg.Enabled {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "请先启用邮件服务并保存配置"})
		return
	}
	if err := scheduler.SendTestEmail(r.Context(), cfg); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
