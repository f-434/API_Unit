package store

import (
	"encoding/json"
	"strings"

	"apiunit/internal/model"
)

const scheduleColumns = `id,name,schedule,enabled,targets_json,modules_json,module_configs_json,notify_email,next_run_at,last_run_at,last_status,last_error,email_status,mail_error,last_results_json,created_at,updated_at`

func scanScheduledTask(sc interface{ Scan(dest ...any) error }) (*model.ScheduledTask, error) {
	var t model.ScheduledTask
	var enabled, notify int
	var targetsJSON, modulesJSON, configsJSON, resultsJSON string
	if err := sc.Scan(&t.ID, &t.Name, &t.Schedule, &enabled, &targetsJSON, &modulesJSON, &configsJSON, &notify,
		&t.NextRunAt, &t.LastRunAt, &t.LastStatus, &t.LastError, &t.EmailStatus, &t.MailError,
		&resultsJSON, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return nil, err
	}
	t.Enabled = enabled != 0
	t.NotifyEmail = notify != 0
	if strings.TrimSpace(targetsJSON) != "" {
		_ = json.Unmarshal([]byte(targetsJSON), &t.Targets)
	}
	if strings.TrimSpace(modulesJSON) != "" {
		_ = json.Unmarshal([]byte(modulesJSON), &t.Modules)
	}
	if strings.TrimSpace(configsJSON) != "" {
		_ = json.Unmarshal([]byte(configsJSON), &t.ModuleConfigs)
	}
	if strings.TrimSpace(resultsJSON) != "" {
		_ = json.Unmarshal([]byte(resultsJSON), &t.LastResults)
	}
	return &t, nil
}

func (s *Store) ListScheduledTasks() ([]model.ScheduledTask, error) {
	rows, err := s.db.Query(`SELECT ` + scheduleColumns + ` FROM scheduled_tasks ORDER BY updated_at DESC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.ScheduledTask, 0)
	for rows.Next() {
		t, err := scanScheduledTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Store) GetScheduledTask(id string) (*model.ScheduledTask, error) {
	row := s.db.QueryRow(`SELECT `+scheduleColumns+` FROM scheduled_tasks WHERE id=?`, id)
	return scanScheduledTask(row)
}

func (s *Store) CreateScheduledTask(t *model.ScheduledTask) error {
	now := model.NowMs()
	if t.ID == "" {
		t.ID = model.NewID("sc_")
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	targets, modules, configs, results := marshalScheduleParts(t)
	_, err := s.db.Exec(`INSERT INTO scheduled_tasks(`+scheduleColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.Name, t.Schedule, boolInt(t.Enabled), targets, modules, configs, boolInt(t.NotifyEmail),
		t.NextRunAt, t.LastRunAt, t.LastStatus, t.LastError, t.EmailStatus, t.MailError, results, t.CreatedAt, t.UpdatedAt)
	return err
}

func (s *Store) UpdateScheduledTask(t *model.ScheduledTask) error {
	t.UpdatedAt = model.NowMs()
	targets, modules, configs, _ := marshalScheduleParts(t)
	// 只更新任务定义字段，避免编辑任务时覆盖正在进行的运行状态或历史结果。
	_, err := s.db.Exec(`UPDATE scheduled_tasks SET name=?, schedule=?, enabled=?, targets_json=?, modules_json=?,
		module_configs_json=?, notify_email=?, next_run_at=?, updated_at=? WHERE id=?`,
		t.Name, t.Schedule, boolInt(t.Enabled), targets, modules, configs, boolInt(t.NotifyEmail),
		t.NextRunAt, t.UpdatedAt, t.ID)
	return err
}

func marshalScheduleParts(t *model.ScheduledTask) (string, string, string, string) {
	targets, _ := json.Marshal(t.Targets)
	if len(t.Targets) == 0 {
		targets = []byte("[]")
	}
	modules, _ := json.Marshal(t.Modules)
	if len(t.Modules) == 0 {
		modules = []byte("[]")
	}
	configs, _ := json.Marshal(t.ModuleConfigs)
	if len(t.ModuleConfigs) == 0 {
		configs = []byte("{}")
	}
	results, _ := json.Marshal(t.LastResults)
	if len(t.LastResults) == 0 {
		results = []byte("[]")
	}
	return string(targets), string(modules), string(configs), string(results)
}

func (s *Store) DeleteScheduledTask(id string) error {
	_, err := s.db.Exec(`DELETE FROM scheduled_tasks WHERE id=?`, id)
	return err
}

func (s *Store) SetScheduledTaskEnabled(id string, enabled bool, nextRunAt int64) error {
	if !enabled {
		nextRunAt = 0
	}
	_, err := s.db.Exec(`UPDATE scheduled_tasks SET enabled=?, next_run_at=?, updated_at=? WHERE id=?`,
		boolInt(enabled), nextRunAt, model.NowMs(), id)
	return err
}

func (s *Store) ListDueScheduledTasks(now int64) ([]model.ScheduledTask, error) {
	rows, err := s.db.Query(`SELECT `+scheduleColumns+` FROM scheduled_tasks WHERE enabled=1 AND next_run_at>0 AND next_run_at<=? ORDER BY next_run_at ASC`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.ScheduledTask, 0)
	for rows.Next() {
		t, err := scanScheduledTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// MarkScheduledTaskRunning 在触发任务前更新 next_run_at，避免下一次轮询重复触发。
func (s *Store) MarkScheduledTaskRunning(id string, startedAt, nextRunAt int64) error {
	_, err := s.db.Exec(`UPDATE scheduled_tasks SET last_run_at=?, last_status='running', last_error='', email_status='', mail_error='', next_run_at=?, updated_at=? WHERE id=?`,
		startedAt, nextRunAt, model.NowMs(), id)
	return err
}

func (s *Store) FinishScheduledTaskRun(id, status, errMsg, emailStatus, mailError string, results []model.ScheduleRunResult, nextRunAt int64) error {
	if results == nil {
		results = []model.ScheduleRunResult{}
	}
	raw, _ := json.Marshal(results)
	_, err := s.db.Exec(`UPDATE scheduled_tasks SET last_status=?, last_error=?, email_status=?, mail_error=?, last_results_json=?,
		next_run_at=CASE WHEN enabled=1 THEN ? ELSE 0 END, updated_at=? WHERE id=?`,
		status, errMsg, emailStatus, mailError, string(raw), nextRunAt, model.NowMs(), id)
	return err
}

func (s *Store) ResetScheduledTaskRunning() error {
	_, err := s.db.Exec(`UPDATE scheduled_tasks SET last_status='interrupted',
		last_error=CASE WHEN last_error='' THEN '服务重启中断' ELSE last_error END WHERE last_status='running'`)
	return err
}
