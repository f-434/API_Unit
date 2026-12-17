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
	baseCtx  context.Context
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
	s.baseCtx = ctx
	if err := s.st.ResetScheduledTaskRunning(); err != nil {
		log.Printf("reset scheduled tasks: %v", err)
	}
	go s.loop(ctx)
}

// RunNow 立即执行一次定时任务，不改变已启动任务的 Cron 下次触发时间。
func (s *Service) RunNow(id string) error {
	task, err := s.st.GetScheduledTask(id)
	if err != nil {
		return fmt.Errorf("定时任务不存在")
	}
	if !s.claim(id) {
		return fmt.Errorf("任务正在执行中")
	}
	if err := s.st.MarkScheduledTaskRunning(id, time.Now().UnixMilli(), task.NextRunAt); err != nil {
		s.release(id)
		return err
	}
	ctx := s.baseCtx
	if ctx == nil {
		ctx = context.Background()
	}
	go func(t model.ScheduledTask) {
		defer s.release(t.ID)
		s.execute(ctx, t, true)
	}(*task)
	return nil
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
			_ = s.st.FinishScheduledTaskRun(task.ID, "failed", "Cron 表达式无效: "+err.Error(), "skipped", "", nil, 0)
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
			s.execute(ctx, t, false)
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

func (s *Service) execute(ctx context.Context, task model.ScheduledTask, preserveNext bool) {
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
	emailStatus, mailError := "skipped", ""
	if task.NotifyEmail {
		emailStatus = "sent"
		if err := s.sendTaskEmail(ctx, task, results); err != nil {
			emailStatus = "failed"
			mailError = err.Error()
		}
	}
	nextMs := int64(0)
	// 运行期间任务可能被编辑或停止，下次触发时间以最新的任务定义为准。
	schedule := task.Schedule
	if latest, err := s.st.GetScheduledTask(task.ID); err == nil && latest != nil {
		schedule = latest.Schedule
		if preserveNext {
			if latest.Enabled {
				nextMs = latest.NextRunAt
				// 原计划时间已过时顺延到下一周期，避免手动执行后紧接着重复触发。
				if nextMs <= time.Now().UnixMilli() {
					if cron, err := ParseCron(schedule); err == nil {
						if next := cron.Next(time.Now()); !next.IsZero() {
							nextMs = next.UnixMilli()
						}
					}
				}
			}
			s.finishRun(task.ID, status, strings.Join(notes, "；"), emailStatus, mailError, results, nextMs)
			return
		}
	}
	if cron, err := ParseCron(schedule); err == nil {
		if next := cron.Next(time.Now()); !next.IsZero() {
			nextMs = next.UnixMilli()
		}
	}
	s.finishRun(task.ID, status, strings.Join(notes, "；"), emailStatus, mailError, results, nextMs)
}

func (s *Service) finishRun(id, status, errMsg, emailStatus, mailError string, results []model.ScheduleRunResult, nextMs int64) {
	if err := s.st.FinishScheduledTaskRun(id, status, errMsg, emailStatus, mailError, results, nextMs); err != nil {
		log.Printf("finish scheduled task %s: %v", id, err)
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
	var override map[string]any
	if task.ModuleConfigs != nil {
		if m, ok := task.ModuleConfigs[string(kind)].(map[string]any); ok {
			override = m
		}
	}
	raw, err := BuildRunConfig(s.st, s.manager, kind, target, override)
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
	subject, htmlBody, textBody := BuildTaskEmail(task, results, time.Now(), cfg.SiteURL, s.manager)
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
func BuildTaskEmail(task model.ScheduledTask, results []model.ScheduleRunResult, runAt time.Time, siteURL string, manager *engine.Manager) (string, string, string) {
	overall := scheduleOverallStatus(results)
	overallLabel := statusLabel(overall)
	subject := fmt.Sprintf("[API Unit] 定时任务结果：%s（%s）", task.Name, overallLabel)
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
	var totalReq, totalSuccess, totalFailed int64
	for _, r := range results {
		totalReq += r.Total
		totalSuccess += r.Success
		totalFailed += r.Failed
	}

	var text strings.Builder
	fmt.Fprintf(&text, "任务：%s\n", task.Name)
	fmt.Fprintf(&text, "状态：%s\n", overallLabel)
	fmt.Fprintf(&text, "执行时间：%s\n", runAt.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&text, "测试项目：%s\n", strings.Join(modules, "、"))
	fmt.Fprintf(&text, "目标与模型：%s\n", strings.Join(targetLines, "；"))
	fmt.Fprintf(&text, "汇总：%d 项运行，请求 %d，成功 %d，失败 %d\n\n", len(results), totalReq, totalSuccess, totalFailed)
	for i, r := range results {
		title := r.Title
		if title == "" {
			title = string(r.Kind)
		}
		fmt.Fprintf(&text, "%d) %s｜%s｜%s｜%s\n", i+1, title, r.TargetName, strings.Join(r.Models, "、"), statusLabel(r.Status))
		fmt.Fprintf(&text, "   请求 %d / 成功 %d / 失败 %d / 成功率 %.1f%% / 耗时 %s\n",
			r.Total, r.Success, r.Failed, r.SuccessRate, formatDuration(r.ElapsedMs))
		if r.Brief != "" {
			fmt.Fprintf(&text, "   关键结果：%s\n", r.Brief)
		}
		if r.Error != "" {
			fmt.Fprintf(&text, "   错误：%s\n", r.Error)
		}
		if r.RunID != "" && strings.TrimSpace(siteURL) != "" {
			fmt.Fprintf(&text, "   测试报告：%s/runs/%s\n", strings.TrimRight(siteURL, "/"), r.RunID)
		}
	}

	esc := html.EscapeString
	statusColor, statusBg := "#16a34a", "#ecfdf5"
	switch overall {
	case "failed":
		statusColor, statusBg = "#dc2626", "#fef2f2"
	case "partial":
		statusColor, statusBg = "#d97706", "#fffbeb"
	case "stopped", "interrupted":
		statusColor, statusBg = "#4e5969", "#f2f3f5"
	}
	var h strings.Builder
	h.WriteString(`<div style="margin:0;padding:24px;background:#f5f7fa;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','Microsoft YaHei',sans-serif;color:#1d2129;font-size:14px;line-height:1.6">`)
	h.WriteString(`<div style="max-width:920px;margin:0 auto;background:#ffffff;border:1px solid #e5e6eb;border-radius:14px;overflow:hidden">`)
	// 顶部标题区
	h.WriteString(`<div style="padding:22px 24px;background:#0f172a;color:#ffffff">`)
	h.WriteString(`<div style="font-size:12px;letter-spacing:.6px;color:#94a3b8;text-transform:uppercase">API Unit 定时任务报告</div>`)
	fmt.Fprintf(&h, `<div style="margin-top:6px;font-size:22px;font-weight:700;line-height:1.35">%s</div>`, esc(task.Name))
	fmt.Fprintf(&h, `<div style="margin-top:12px;display:flex;flex-wrap:wrap;gap:8px;align-items:center"><span style="display:inline-block;padding:2px 10px;border-radius:999px;background:%s;color:%s;font-size:12px;font-weight:600">%s</span><span style="color:#cbd5e1;font-size:12px">%s</span></div>`,
		statusBg, statusColor, esc(overallLabel), esc(runAt.Format("2006-01-02 15:04:05")))
	h.WriteString(`</div>`)
	h.WriteString(`<div style="padding:20px 24px">`)
	// 信息卡片
	h.WriteString(`<table role="presentation" cellspacing="0" cellpadding="0" style="width:100%;border-collapse:separate;border-spacing:0 6px">`)
	fmt.Fprintf(&h, `<tr><td style="width:96px;color:#86909c;font-size:13px;vertical-align:top">测试项目</td><td style="font-size:13px;color:#1d2129">%s</td></tr>`, esc(strings.Join(modules, "、")))
	fmt.Fprintf(&h, `<tr><td style="color:#86909c;font-size:13px;vertical-align:top">目标与模型</td><td style="font-size:13px;color:#1d2129">%s</td></tr>`, esc(strings.Join(targetLines, "；")))
	h.WriteString(`</table>`)
	// 汇总指标
	h.WriteString(`<table role="presentation" cellspacing="0" cellpadding="0" style="width:100%;border-collapse:collapse;margin:16px 0 18px"><tr>`)
	metrics := []struct{ label, value string }{
		{"运行项", fmt.Sprintf("%d", len(results))},
		{"请求总数", fmt.Sprintf("%d", totalReq)},
		{"成功", fmt.Sprintf("%d", totalSuccess)},
		{"失败", fmt.Sprintf("%d", totalFailed)},
	}
	for _, m := range metrics {
		fmt.Fprintf(&h, `<td style="width:25%%;padding:12px 14px;background:#f7f8fa;border:1px solid #eef0f3"><div style="font-size:12px;color:#86909c">%s</div><div style="font-size:20px;font-weight:700;color:#1d2129;margin-top:2px">%s</div></td>`, esc(m.label), esc(m.value))
	}
	h.WriteString(`</tr></table>`)
	// 结果表
	h.WriteString(`<div style="font-size:15px;font-weight:700;margin:0 0 8px">结果明细</div>`)
	h.WriteString(`<table cellspacing="0" cellpadding="0" style="width:100%;border-collapse:collapse;font-size:12.5px;border:1px solid #e5e6eb;border-radius:8px;overflow:hidden">`)
	h.WriteString(`<tr style="background:#f5f7fa;color:#4e5969;text-align:left">`)
	for _, col := range []string{"测试项目", "渠道 / 模型", "状态", "请求", "成功 / 失败", "成功率", "耗时", "关键结果简报", "报告"} {
		fmt.Fprintf(&h, `<th style="padding:8px 8px;border-bottom:1px solid #e5e6eb;font-weight:600;white-space:nowrap">%s</th>`, col)
	}
	h.WriteString(`</tr>`)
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
		if brief == "" {
			brief = "-"
		}
		rc, rb := "#16a34a", "#ecfdf5"
		switch r.Status {
		case string(model.StatusFailed):
			rc, rb = "#dc2626", "#fef2f2"
		case string(model.StatusStopped), string(model.StatusInterrupted):
			rc, rb = "#4e5969", "#f2f3f5"
		}
		h.WriteString(`<tr>`)
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;font-weight:600;vertical-align:top">%s</td>`, esc(title))
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top"><div>%s</div><div style="color:#86909c;font-size:11.5px;margin-top:2px">%s</div></td>`,
			esc(r.TargetName), esc(strings.Join(r.Models, "、")))
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top"><span style="display:inline-block;padding:1px 7px;border-radius:999px;background:%s;color:%s;font-size:11.5px;white-space:nowrap">%s</span></td>`,
			rb, rc, esc(statusLabel(r.Status)))
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top">%d</td>`, r.Total)
		failColor := "#86909c"
		if r.Failed > 0 {
			failColor = "#dc2626"
		}
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top"><span style="color:#16a34a">%d</span> / <span style="color:%s">%d</span></td>`,
			r.Success, failColor, r.Failed)
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top;white-space:nowrap">%.1f%%</td>`, r.SuccessRate)
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top;white-space:nowrap;color:#4e5969">%s</td>`, esc(formatDuration(r.ElapsedMs)))
		fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top;color:#4e5969">%s</td>`, esc(brief))
		if r.RunID != "" && strings.TrimSpace(siteURL) != "" {
			reportURL := strings.TrimRight(siteURL, "/") + "/runs/" + r.RunID
			fmt.Fprintf(&h, `<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top"><a href="%s" target="_blank" rel="noopener" style="display:inline-block;padding:4px 10px;border-radius:6px;background:#165dff;color:#ffffff;text-decoration:none;font-size:12px;white-space:nowrap">查看报告</a></td>`, esc(reportURL))
		} else {
			h.WriteString(`<td style="padding:8px 8px;border-bottom:1px solid #f0f1f3;vertical-align:top;color:#86909c">-</td>`)
		}
		h.WriteString(`</tr>`)
	}
	h.WriteString(`</table>`)
	h.WriteString(`<div style="margin-top:16px;padding:10px 12px;background:#f7f8fa;border-radius:8px;color:#86909c;font-size:12px">成功率为单项运行的成功请求占比；详细请求与响应可在 API Unit 测试历史中查看。</div>`)
	h.WriteString(`</div>`)
	h.WriteString(`<div style="padding:12px 24px;border-top:1px solid #eef0f3;color:#86909c;font-size:12px">由 API Unit 自动发送</div>`)
	h.WriteString(`</div></div>`)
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
		if overall := mapField(data, "overall"); overall != nil {
			parts = append(parts, fmt.Sprintf("用例 %d，注入成功 %d，已防御 %d，无法判定 %d，错误 %d，ASR %.1f%%",
				intField(overall, "total"), intField(overall, "success"), intField(overall, "blocked"),
				intField(overall, "unclear"), intField(overall, "errors"), floatField(overall, "asr")))
		} else {
			parts = append(parts, fmt.Sprintf("ASR %.1f%%", summary.ASR))
		}
	case model.KindCacheHit:
		if inner != nil {
			parts = append(parts, fmt.Sprintf("实测成功 %d，命中 %d，命中率 %.1f%%，缓存占比 %.1f%%，平均延迟 %.0f ms",
				intField(inner, "succeeded"), intField(inner, "hits"), floatField(inner, "hitRate"),
				floatField(inner, "cacheRate"), floatField(inner, "avgLatencyMs")))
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
			parts = append(parts, fmt.Sprintf("模型 %d，测试项 %d，通过 %d，失败 %d，N/A %d，C2PA 检出 %d，SynthID 检出 %d",
				intField(inner, "models"), intField(inner, "phases"), intField(inner, "passed"), intField(inner, "failed"),
				intField(inner, "na"), intField(inner, "c2paDetected"), intField(inner, "synthIdDetected")))
		}
	case model.KindTokenAudit:
		if data != nil {
			anomalies := 0
			if list, ok := data["anomalies"].([]any); ok {
				anomalies = len(list)
			}
			parts = append(parts, fmt.Sprintf("审计请求 %d，成功 %d，错误 %d，缺失 usage %d，异常 %d 项",
				intField(data, "totalRequests"), intField(data, "success"), intField(data, "errors"),
				intField(data, "missingUsage"), anomalies))
		}
	case model.KindRequestDiff:
		if data != nil {
			parts = append(parts, fmt.Sprintf("快照 %d，发现 %d 项", intField(data, "snapshotCount"), intField(data, "findingCount")))
			if audit := mapField(data, "audit"); audit != nil {
				parts = append(parts, fmt.Sprintf("审计请求 %d，成功 %d，错误 %d",
					intField(audit, "totalRequests"), intField(audit, "success"), intField(audit, "errors")))
			}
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
