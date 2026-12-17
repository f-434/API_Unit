package model

// ScheduleTaskTarget 描述定时任务中一个目标渠道及其勾选的模型。
type ScheduleTaskTarget struct {
	TargetID   string   `json:"targetId"`
	TargetName string   `json:"targetName,omitempty"`
	Models     []string `json:"models"`
}

// ScheduleRunResult 是一次定时任务中单个模块/目标运行的结果摘要。
type ScheduleRunResult struct {
	Kind        RunKind  `json:"kind"`
	Title       string   `json:"title,omitempty"`
	RunID       string   `json:"runId,omitempty"`
	TargetID    string   `json:"targetId"`
	TargetName  string   `json:"targetName,omitempty"`
	Models      []string `json:"models"`
	Status      string   `json:"status"`
	Error       string   `json:"error,omitempty"`
	Total       int64    `json:"total,omitempty"`
	Success     int64    `json:"success,omitempty"`
	Failed      int64    `json:"failed,omitempty"`
	SuccessRate float64  `json:"successRate,omitempty"`
	ElapsedMs   float64  `json:"elapsedMs,omitempty"`
	Cost        float64  `json:"cost,omitempty"`
	Brief       string   `json:"brief,omitempty"`
}

// ScheduledTask 是持久化的定时任务。
type ScheduledTask struct {
	ID       string               `json:"id"`
	Name     string               `json:"name"`
	Schedule string               `json:"schedule"` // 5 段 Cron：分 时 日 月 周
	Enabled  bool                 `json:"enabled"`
	Targets  []ScheduleTaskTarget `json:"targets"`
	Modules  []RunKind            `json:"modules"`
	// ModuleConfigs 按模块保存参数覆盖（与各测试页面表单字段一致），
	// 未提供的参数由后端默认配置补齐。
	ModuleConfigs map[string]any      `json:"moduleConfigs,omitempty"`
	NotifyEmail   bool                `json:"notifyEmail"`
	NextRunAt     int64               `json:"nextRunAt"`
	LastRunAt     int64               `json:"lastRunAt,omitempty"`
	LastStatus    string              `json:"lastStatus,omitempty"`
	LastError     string              `json:"lastError,omitempty"`
	EmailStatus   string              `json:"emailStatus,omitempty"` // sent | failed | skipped
	MailError     string              `json:"mailError,omitempty"`
	LastResults   []ScheduleRunResult `json:"lastResults,omitempty"`
	CreatedAt     int64               `json:"createdAt"`
	UpdatedAt     int64               `json:"updatedAt"`
}
