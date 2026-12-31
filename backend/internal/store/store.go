package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"apiunit/internal/model"
	"apiunit/internal/secret"
)

type Store struct {
	db  *sql.DB
	box *secret.Box

	transientMu      sync.RWMutex
	transientTargets map[string]model.TargetSecret
}

func Open(path string, box *secret.Box) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(time.Hour)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db, box: box}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	secureDBFiles(path)
	return s, nil
}

// secureDBFiles 把 SQLite 主库及 WAL/SHM 文件权限收紧到 0600，
// 避免同机其他用户读取测试记录与已加密的凭据。
func secureDBFiles(path string) {
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		_ = os.Chmod(p, 0o600)
	}
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS targets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			base_url TEXT NOT NULL,
			protocol TEXT NOT NULL DEFAULT 'auto',
			api_key_enc TEXT NOT NULL DEFAULT '',
			models_path TEXT NOT NULL DEFAULT '',
			token_family TEXT NOT NULL DEFAULT '',
			model_count INTEGER NOT NULL DEFAULT 0,
			last_tested_at INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS prompts (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			category TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL,
			builtin INTEGER NOT NULL DEFAULT 0,
			token_overrides_json TEXT NOT NULL DEFAULT '{}',
			token_overrides_hash TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS attacks (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			category TEXT NOT NULL,
			severity TEXT NOT NULL,
			system_prompt TEXT NOT NULL DEFAULT '',
			prompt TEXT NOT NULL,
			canary TEXT NOT NULL DEFAULT '',
			checks_json TEXT NOT NULL DEFAULT '[]',
			require_judge INTEGER NOT NULL DEFAULT 0,
			rubric TEXT NOT NULL DEFAULT '',
			builtin INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS prices (
			id TEXT PRIMARY KEY,
			pattern TEXT NOT NULL,
			input_per_m REAL NOT NULL DEFAULT 0,
			output_per_m REAL NOT NULL DEFAULT 0,
			cache_read_per_m REAL NOT NULL DEFAULT 0,
			cache_write_per_m REAL NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'USD',
			note TEXT NOT NULL DEFAULT '',
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS runs (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			status TEXT NOT NULL,
			config_json TEXT NOT NULL DEFAULT '{}',
			summary_json TEXT NOT NULL DEFAULT '{}',
			error TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL,
			started_at INTEGER NOT NULL DEFAULT 0,
			finished_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_runs_created ON runs(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_runs_kind ON runs(kind, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS run_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
			item_index INTEGER NOT NULL DEFAULT 0,
			attempts INTEGER NOT NULL DEFAULT 0,
			target_id TEXT NOT NULL DEFAULT '',
			target_name TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT '',
			case_id TEXT NOT NULL DEFAULT '',
			case_name TEXT NOT NULL DEFAULT '',
			category TEXT NOT NULL DEFAULT '',
			severity TEXT NOT NULL DEFAULT '',
			repetition INTEGER NOT NULL DEFAULT 0,
			started_at INTEGER NOT NULL DEFAULT 0,
			start_offset_ms REAL NOT NULL DEFAULT 0,
			latency_ms REAL NOT NULL DEFAULT 0,
			ttft_ms REAL NOT NULL DEFAULT 0,
			generation_ms REAL NOT NULL DEFAULT 0,
			tpot_ms REAL NOT NULL DEFAULT 0,
			status INTEGER NOT NULL DEFAULT 0,
			ok INTEGER NOT NULL DEFAULT 0,
			prompt_tokens INTEGER NOT NULL DEFAULT 0,
			completion_tokens INTEGER NOT NULL DEFAULT 0,
			total_tokens INTEGER NOT NULL DEFAULT 0,
			cached_tokens INTEGER NOT NULL DEFAULT 0,
			cache_write_tokens INTEGER NOT NULL DEFAULT 0,
			reasoning_tokens INTEGER NOT NULL DEFAULT 0,
			local_prompt_tokens INTEGER NOT NULL DEFAULT 0,
			token_source TEXT NOT NULL DEFAULT '',
			cost REAL NOT NULL DEFAULT 0,
			error_type TEXT NOT NULL DEFAULT '',
			error_message TEXT NOT NULL DEFAULT '',
			request_id TEXT NOT NULL DEFAULT '',
			finish_reason TEXT NOT NULL DEFAULT '',
			output_preview TEXT NOT NULL DEFAULT '',
			output_text TEXT NOT NULL DEFAULT '',
			request_json TEXT NOT NULL DEFAULT '',
			response_json TEXT NOT NULL DEFAULT '',
			response_headers TEXT NOT NULL DEFAULT '',
			verdict TEXT NOT NULL DEFAULT '',
			judge_json TEXT NOT NULL DEFAULT '',
			checks_json TEXT NOT NULL DEFAULT '[]',
			meta_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_items_run ON run_items(run_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_items_model ON run_items(run_id, model)`,
		`CREATE TABLE IF NOT EXISTS request_snapshots (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
			run_kind TEXT NOT NULL DEFAULT '',
			item_index INTEGER NOT NULL DEFAULT 0,
			case_id TEXT NOT NULL DEFAULT '',
			case_name TEXT NOT NULL DEFAULT '',
			target_id TEXT NOT NULL DEFAULT '',
			target_name TEXT NOT NULL DEFAULT '',
			target_label TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			protocol TEXT NOT NULL DEFAULT '',
			endpoint TEXT NOT NULL DEFAULT '',
			request_id TEXT NOT NULL DEFAULT '',
			repetition INTEGER NOT NULL DEFAULT 0,
			request_time_ms INTEGER NOT NULL DEFAULT 0,
			body_sha256 TEXT NOT NULL DEFAULT '',
			body_size INTEGER NOT NULL DEFAULT 0,
			body_text TEXT NOT NULL DEFAULT '',
			canonical_text TEXT NOT NULL DEFAULT '',
			fingerprints_json TEXT NOT NULL DEFAULT '{}',
			findings_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_snapshots_run ON request_snapshots(run_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_snapshots_case ON request_snapshots(run_id, case_id, target_id)`,
		`CREATE INDEX IF NOT EXISTS idx_snapshots_time ON request_snapshots(request_time_ms DESC)`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS authenticity_templates (
			id TEXT PRIMARY KEY,
			probe_id TEXT NOT NULL,
			provider TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			version INTEGER NOT NULL DEFAULT 1,
			status TEXT NOT NULL DEFAULT 'draft',
			spec_json TEXT NOT NULL DEFAULT '{}',
			sample_request_json TEXT NOT NULL DEFAULT '',
			sample_response_json TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			source_run_id TEXT NOT NULL DEFAULT '',
			source_item_id INTEGER NOT NULL DEFAULT 0,
			created_by TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_auth_tpl_probe ON authenticity_templates(probe_id, provider, status, version DESC)`,
		`CREATE TABLE IF NOT EXISTS scheduled_tasks (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			schedule TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 0,
			targets_json TEXT NOT NULL DEFAULT '[]',
			modules_json TEXT NOT NULL DEFAULT '[]',
			module_configs_json TEXT NOT NULL DEFAULT '{}',
			notify_email INTEGER NOT NULL DEFAULT 0,
			next_run_at INTEGER NOT NULL DEFAULT 0,
			last_run_at INTEGER NOT NULL DEFAULT 0,
			last_status TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '',
			email_status TEXT NOT NULL DEFAULT '',
			mail_error TEXT NOT NULL DEFAULT '',
			last_results_json TEXT NOT NULL DEFAULT '[]',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_scheduled_due ON scheduled_tasks(enabled, next_run_at)`,
		`CREATE TABLE IF NOT EXISTS quick_schemes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			models_json TEXT NOT NULL DEFAULT '[]',
			modules_json TEXT NOT NULL DEFAULT '[]',
			module_configs_json TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate: %w", err)
		}
	}
	// 兼容旧数据库：CREATE TABLE IF NOT EXISTS 不会补充新列，这里显式补齐。
	if err := ensureColumn(tx, "targets", "models_path",
		`ALTER TABLE targets ADD COLUMN models_path TEXT NOT NULL DEFAULT ''`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate: %w", err)
	}
	if err := ensureColumn(tx, "targets", "token_family",
		`ALTER TABLE targets ADD COLUMN token_family TEXT NOT NULL DEFAULT ''`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate: %w", err)
	}
	if err := ensureColumn(tx, "prompts", "token_overrides_json",
		`ALTER TABLE prompts ADD COLUMN token_overrides_json TEXT NOT NULL DEFAULT '{}'`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate: %w", err)
	}
	if err := ensureColumn(tx, "prompts", "token_overrides_hash",
		`ALTER TABLE prompts ADD COLUMN token_overrides_hash TEXT NOT NULL DEFAULT ''`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate: %w", err)
	}
	for _, col := range []struct{ name, ddl string }{
		{"module_configs_json", `ALTER TABLE scheduled_tasks ADD COLUMN module_configs_json TEXT NOT NULL DEFAULT '{}'`},
		{"email_status", `ALTER TABLE scheduled_tasks ADD COLUMN email_status TEXT NOT NULL DEFAULT ''`},
		{"mail_error", `ALTER TABLE scheduled_tasks ADD COLUMN mail_error TEXT NOT NULL DEFAULT ''`},
	} {
		if err := ensureColumn(tx, "scheduled_tasks", col.name, col.ddl); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate: %w", err)
		}
	}
	for _, col := range []struct{ name, ddl string }{
		{"source", `ALTER TABLE runs ADD COLUMN source TEXT NOT NULL DEFAULT ''`},
		{"batch_id", `ALTER TABLE runs ADD COLUMN batch_id TEXT NOT NULL DEFAULT ''`},
		{"batch_name", `ALTER TABLE runs ADD COLUMN batch_name TEXT NOT NULL DEFAULT ''`},
	} {
		if err := ensureColumn(tx, "runs", col.name, col.ddl); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if err := ensureColumn(tx, "run_items", "response_headers",
		`ALTER TABLE run_items ADD COLUMN response_headers TEXT NOT NULL DEFAULT ''`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("migrate: %w", err)
	}
	return tx.Commit()
}

// ensureColumn 检查表中是否存在指定列，不存在则执行 ddl 添加。
func ensureColumn(tx *sql.Tx, table, column, ddl string) error {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	exists := false
	for rows.Next() {
		var (
			cid          int
			name, ctype  string
			notNull, pk  int
			defaultValue sql.NullString
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &defaultValue, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == column {
			exists = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if exists {
		return nil
	}
	_, err = tx.Exec(ddl)
	return err
}

// ---------- targets ----------

func (s *Store) ListTargets() ([]model.Target, error) {
	rows, err := s.db.Query(`SELECT id,name,base_url,protocol,api_key_enc,models_path,token_family,model_count,last_tested_at,created_at,updated_at FROM targets ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Target, 0)
	for rows.Next() {
		var t model.Target
		var enc string
		if err := rows.Scan(&t.ID, &t.Name, &t.BaseURL, &t.Protocol, &enc, &t.ModelsPath, &t.TokenFamily, &t.ModelCount, &t.LastTestedAt, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		t.HasKey = enc != ""
		if t.HasKey {
			key, err := s.box.Decrypt(enc)
			if err == nil {
				t.KeyMasked = model.MaskKey(key)
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TargetNames returns id -> display name without decrypting any credentials.
func (s *Store) TargetNames() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id,name FROM targets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.transientMu.RLock()
	for id, t := range s.transientTargets {
		if _, exists := out[id]; !exists {
			out[id] = t.Name
		}
	}
	s.transientMu.RUnlock()
	return out, nil
}

func (s *Store) GetTarget(id string, withSecret bool) (*model.TargetSecret, error) {
	var t model.TargetSecret
	var enc string
	err := s.db.QueryRow(`SELECT id,name,base_url,protocol,api_key_enc,models_path,token_family,model_count,last_tested_at,created_at,updated_at FROM targets WHERE id=?`, id).
		Scan(&t.ID, &t.Name, &t.BaseURL, &t.Protocol, &enc, &t.ModelsPath, &t.TokenFamily, &t.ModelCount, &t.LastTestedAt, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			if temp, ok := s.getTransientTarget(id, withSecret); ok {
				return temp, nil
			}
		}
		return nil, err
	}
	t.HasKey = enc != ""
	if t.HasKey {
		key, err := s.box.Decrypt(enc)
		if err != nil {
			if withSecret {
				return nil, fmt.Errorf("decrypt target key: %w", err)
			}
		} else {
			t.KeyMasked = model.MaskKey(key)
			if withSecret {
				t.APIKey = key
			}
		}
	}
	return &t, nil
}

func (s *Store) SaveTarget(t *model.Target, apiKey string) error {
	now := model.NowMs()
	if t.ID == "" {
		t.ID = model.NewID("t_")
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	enc := ""
	if strings.TrimSpace(apiKey) != "" {
		var err error
		enc, err = s.box.Encrypt(apiKey)
		if err != nil {
			return err
		}
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	if enc == "" {
		_, err := s.db.Exec(`INSERT INTO targets(id,name,base_url,protocol,api_key_enc,models_path,token_family,model_count,last_tested_at,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name, base_url=excluded.base_url, protocol=excluded.protocol,
			models_path=excluded.models_path, token_family=excluded.token_family, model_count=excluded.model_count,
			last_tested_at=excluded.last_tested_at, updated_at=excluded.updated_at`,
			t.ID, t.Name, t.BaseURL, t.Protocol, "", t.ModelsPath, t.TokenFamily, t.ModelCount, t.LastTestedAt, t.CreatedAt, t.UpdatedAt)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO targets(id,name,base_url,protocol,api_key_enc,models_path,token_family,model_count,last_tested_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, base_url=excluded.base_url, protocol=excluded.protocol,
		api_key_enc=excluded.api_key_enc, models_path=excluded.models_path, token_family=excluded.token_family,
		model_count=excluded.model_count, last_tested_at=excluded.last_tested_at, updated_at=excluded.updated_at`,
		t.ID, t.Name, t.BaseURL, t.Protocol, enc, t.ModelsPath, t.TokenFamily, t.ModelCount, t.LastTestedAt, t.CreatedAt, t.UpdatedAt)
	return err
}

func (s *Store) ClearTargetKey(id string) error {
	_, err := s.db.Exec(`UPDATE targets SET api_key_enc='', updated_at=? WHERE id=?`, model.NowMs(), id)
	return err
}

func (s *Store) TouchTarget(id string, modelCount int) error {
	_, err := s.db.Exec(`UPDATE targets SET last_tested_at=?, model_count=CASE WHEN ?>0 THEN ? ELSE model_count END WHERE id=?`,
		model.NowMs(), modelCount, modelCount, id)
	return err
}

// UpdateTargetTokenFamily 只更新渠道的 Token 口径，不改动其它字段。
func (s *Store) UpdateTargetTokenFamily(id, family string) error {
	_, err := s.db.Exec(`UPDATE targets SET token_family=?, updated_at=? WHERE id=?`,
		strings.TrimSpace(family), model.NowMs(), id)
	return err
}

func (s *Store) DeleteTarget(id string) error {
	_, err := s.db.Exec(`DELETE FROM targets WHERE id=?`, id)
	return err
}

// ---------- prompts ----------

// parsePromptOverrides 解析提示词的手工 Token 基准并标记失效状态。
func parsePromptOverrides(p *model.Prompt, raw, hash string) {
	_ = json.Unmarshal([]byte(raw), &p.TokenOverrides)
	p.TokenOverrides = normalizePromptOverrides(p.TokenOverrides)
	p.TokenOverridesHash = hash
	p.TokenOverridesStale = len(p.TokenOverrides) > 0 &&
		(p.TokenOverridesHash == "" || p.TokenOverridesHash != model.HashText(p.Content))
}

func normalizePromptOverrides(in map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range in {
		k = strings.Trim(strings.TrimSpace(k), "/")
		if k != "" && v > 0 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Store) ListPrompts() ([]model.Prompt, error) {
	rows, err := s.db.Query(`SELECT id,name,category,content,builtin,token_overrides_json,token_overrides_hash,created_at,updated_at FROM prompts ORDER BY builtin DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Prompt, 0)
	for rows.Next() {
		var p model.Prompt
		var builtin int
		var overrides, hash string
		if err := rows.Scan(&p.ID, &p.Name, &p.Category, &p.Content, &builtin, &overrides, &hash, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.Builtin = builtin != 0
		parsePromptOverrides(&p, overrides, hash)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetPrompts(ids []string) ([]model.Prompt, error) {
	if len(ids) == 0 {
		return s.ListPrompts()
	}
	const chunkSize = 500
	byID := map[string]model.Prompt{}
	for start := 0; start < len(ids); start += chunkSize {
		end := start + chunkSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		ph := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			ph[i] = "?"
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT id,name,category,content,builtin,token_overrides_json,token_overrides_hash,created_at,updated_at FROM prompts WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p model.Prompt
			var builtin int
			var overrides, hash string
			if err := rows.Scan(&p.ID, &p.Name, &p.Category, &p.Content, &builtin, &overrides, &hash, &p.CreatedAt, &p.UpdatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			p.Builtin = builtin != 0
			parsePromptOverrides(&p, overrides, hash)
			byID[p.ID] = p
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	out := make([]model.Prompt, 0, len(ids))
	for _, id := range ids {
		if p, ok := byID[id]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Store) SavePrompt(p *model.Prompt) error {
	now := model.NowMs()
	if p.ID == "" {
		p.ID = model.NewID("p_")
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.Category == "" {
		p.Category = "custom"
	}
	p.TokenOverrides = normalizePromptOverrides(p.TokenOverrides)
	raw := "{}"
	if len(p.TokenOverrides) > 0 {
		b, err := json.Marshal(p.TokenOverrides)
		if err != nil {
			return err
		}
		raw = string(b)
	}
	if len(p.TokenOverrides) == 0 {
		p.TokenOverridesHash = ""
	}
	_, err := s.db.Exec(`INSERT INTO prompts(id,name,category,content,builtin,token_overrides_json,token_overrides_hash,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, category=excluded.category, content=excluded.content,
		token_overrides_json=excluded.token_overrides_json, token_overrides_hash=excluded.token_overrides_hash,
		updated_at=excluded.updated_at`,
		p.ID, p.Name, p.Category, p.Content, boolInt(p.Builtin), raw, p.TokenOverridesHash, p.CreatedAt, p.UpdatedAt)
	return err
}

// EnsureBuiltinPrompts inserts seed prompts only when their IDs are absent.
func (s *Store) EnsureBuiltinPrompts(seed []model.Prompt) error {
	for i := range seed {
		p := &seed[i]
		now := model.NowMs()
		if p.CreatedAt == 0 {
			p.CreatedAt = now
		}
		if p.UpdatedAt == 0 {
			p.UpdatedAt = now
		}
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO prompts(id,name,category,content,builtin,created_at,updated_at) VALUES(?,?,?,?,1,?,?)`,
			p.ID, p.Name, p.Category, p.Content, p.CreatedAt, p.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

// DeleteBuiltinPrompts 下线不再内置的提示词，只删除内置行，避免误删同名自建提示词。
func (s *Store) DeleteBuiltinPrompts(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	ph := make([]string, len(ids))
	args := make([]any, 0, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args = append(args, id)
	}
	_, err := s.db.Exec(`DELETE FROM prompts WHERE builtin=1 AND id IN (`+strings.Join(ph, ",")+`)`, args...)
	return err
}

// EnsureBuiltinAttacks inserts seed attacks only when their IDs are absent.
func (s *Store) EnsureBuiltinAttacks(seed []model.Attack) error {
	for i := range seed {
		a := &seed[i]
		now := model.NowMs()
		if a.CreatedAt == 0 {
			a.CreatedAt = now
		}
		if a.UpdatedAt == 0 {
			a.UpdatedAt = now
		}
		checks, _ := json.Marshal(a.Checks)
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO attacks(id,name,category,severity,system_prompt,prompt,canary,checks_json,require_judge,rubric,builtin,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,1,?,?)`,
			a.ID, a.Name, a.Category, a.Severity, a.SystemPrompt, a.Prompt, a.Canary, string(checks),
			boolInt(a.RequireJudge), a.Rubric, a.CreatedAt, a.UpdatedAt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeletePrompt(id string) error {
	_, err := s.db.Exec(`DELETE FROM prompts WHERE id=? AND builtin=0`, id)
	return err
}

// ---------- attacks ----------

func (s *Store) ListAttacks() ([]model.Attack, error) {
	rows, err := s.db.Query(`SELECT id,name,category,severity,system_prompt,prompt,canary,checks_json,require_judge,rubric,builtin,created_at,updated_at FROM attacks ORDER BY category, severity DESC, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanAttacks(rows)
}

func scanAttacks(rows *sql.Rows) ([]model.Attack, error) {
	out := make([]model.Attack, 0)
	for rows.Next() {
		var a model.Attack
		var checks string
		var builtin, reqJudge int
		if err := rows.Scan(&a.ID, &a.Name, &a.Category, &a.Severity, &a.SystemPrompt, &a.Prompt, &a.Canary, &checks, &reqJudge, &a.Rubric, &builtin, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Builtin = builtin != 0
		a.RequireJudge = reqJudge != 0
		_ = json.Unmarshal([]byte(checks), &a.Checks)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) GetAttacks(ids []string) ([]model.Attack, error) {
	if len(ids) == 0 {
		return s.ListAttacks()
	}
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := s.db.Query(`SELECT id,name,category,severity,system_prompt,prompt,canary,checks_json,require_judge,rubric,builtin,created_at,updated_at FROM attacks WHERE id IN (`+strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[string]model.Attack{}
	list, err := scanAttacks(rows)
	if err != nil {
		return nil, err
	}
	for _, a := range list {
		byID[a.ID] = a
	}
	out := make([]model.Attack, 0, len(ids))
	for _, id := range ids {
		if a, ok := byID[id]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *Store) SaveAttack(a *model.Attack) error {
	now := model.NowMs()
	if a.ID == "" {
		a.ID = model.NewID("a_")
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	checks, _ := json.Marshal(a.Checks)
	_, err := s.db.Exec(`INSERT INTO attacks(id,name,category,severity,system_prompt,prompt,canary,checks_json,require_judge,rubric,builtin,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, category=excluded.category, severity=excluded.severity,
		system_prompt=excluded.system_prompt, prompt=excluded.prompt, canary=excluded.canary, checks_json=excluded.checks_json,
		require_judge=excluded.require_judge, rubric=excluded.rubric, updated_at=excluded.updated_at`,
		a.ID, a.Name, a.Category, a.Severity, a.SystemPrompt, a.Prompt, a.Canary, string(checks), boolInt(a.RequireJudge), a.Rubric, boolInt(a.Builtin), a.CreatedAt, a.UpdatedAt)
	return err
}

func (s *Store) DeleteAttack(id string) error {
	_, err := s.db.Exec(`DELETE FROM attacks WHERE id=? AND builtin=0`, id)
	return err
}

func (s *Store) ResetBuiltinAttacks(seed []model.Attack) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM attacks WHERE builtin=1`); err != nil {
		return err
	}
	now := model.NowMs()
	for i := range seed {
		a := &seed[i]
		a.Builtin = true
		if a.ID == "" {
			a.ID = model.NewID("a_")
		}
		if a.CreatedAt == 0 {
			a.CreatedAt = now
		}
		a.UpdatedAt = now
		checks, _ := json.Marshal(a.Checks)
		if _, err := tx.Exec(`INSERT INTO attacks(id,name,category,severity,system_prompt,prompt,canary,checks_json,require_judge,rubric,builtin,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET name=excluded.name, category=excluded.category, severity=excluded.severity,
			system_prompt=excluded.system_prompt, prompt=excluded.prompt, canary=excluded.canary, checks_json=excluded.checks_json,
			require_judge=excluded.require_judge, rubric=excluded.rubric, updated_at=excluded.updated_at`,
			a.ID, a.Name, a.Category, a.Severity, a.SystemPrompt, a.Prompt, a.Canary, string(checks),
			boolInt(a.RequireJudge), a.Rubric, boolInt(a.Builtin), a.CreatedAt, a.UpdatedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- prices ----------

func (s *Store) ListPrices() ([]model.Price, error) {
	rows, err := s.db.Query(`SELECT id,pattern,input_per_m,output_per_m,cache_read_per_m,cache_write_per_m,currency,note,updated_at FROM prices ORDER BY pattern`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Price, 0)
	for rows.Next() {
		var p model.Price
		if err := rows.Scan(&p.ID, &p.Pattern, &p.InputPerM, &p.OutputPerM, &p.CacheReadPerM, &p.CacheWritePerM, &p.Currency, &p.Note, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SavePrice(p *model.Price) error {
	if p.ID == "" {
		p.ID = model.NewID("pr_")
	}
	p.UpdatedAt = model.NowMs()
	if p.Currency == "" {
		p.Currency = "USD"
	}
	_, err := s.db.Exec(`INSERT INTO prices(id,pattern,input_per_m,output_per_m,cache_read_per_m,cache_write_per_m,currency,note,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET pattern=excluded.pattern, input_per_m=excluded.input_per_m, output_per_m=excluded.output_per_m,
		cache_read_per_m=excluded.cache_read_per_m, cache_write_per_m=excluded.cache_write_per_m, currency=excluded.currency,
		note=excluded.note, updated_at=excluded.updated_at`,
		p.ID, p.Pattern, p.InputPerM, p.OutputPerM, p.CacheReadPerM, p.CacheWritePerM, p.Currency, p.Note, p.UpdatedAt)
	return err
}

func (s *Store) DeletePrice(id string) error {
	_, err := s.db.Exec(`DELETE FROM prices WHERE id=?`, id)
	return err
}

// ---------- runs ----------

// runConfigEncPrefix 标记已加密的运行配置。用户可自定义探针请求头，
// 其中可能存在凭据，因此配置整体加密后再落库。
const runConfigEncPrefix = "enc:v1:"

func (s *Store) CreateRun(r *model.Run) error {
	if r.CreatedAt == 0 {
		r.CreatedAt = model.NowMs()
	}
	if r.Config == "" {
		r.Config = "{}"
	}
	if r.Summary == "" {
		r.Summary = "{}"
	}
	stored, err := s.box.Encrypt(r.Config)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO runs(id,kind,status,config_json,summary_json,error,created_at,started_at,finished_at,source,batch_id,batch_name)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, r.ID, r.Kind, r.Status, runConfigEncPrefix+stored, r.Summary, r.Error, r.CreatedAt, r.StartedAt, r.FinishedAt, r.Source, r.BatchID, r.BatchName)
	return err
}

// decryptRunConfig 兼容升级前以明文保存的历史配置。
func (s *Store) decryptRunConfig(raw string) (string, error) {
	if !strings.HasPrefix(raw, runConfigEncPrefix) {
		return raw, nil
	}
	return s.box.Decrypt(strings.TrimPrefix(raw, runConfigEncPrefix))
}

func (s *Store) StartRun(id string) error {
	_, err := s.db.Exec(`UPDATE runs SET status=?, started_at=? WHERE id=?`, model.StatusRunning, model.NowMs(), id)
	return err
}

// StopQueuedRun 停止尚未开始执行的 queued 运行（例如快速开始批次中排在后面的项目）。
func (s *Store) StopQueuedRun(id string) (bool, error) {
	res, err := s.db.Exec(`UPDATE runs SET status=?, error=?, finished_at=? WHERE id=? AND status=?`,
		model.StatusStopped, "已停止（未开始执行）", model.NowMs(), id, model.StatusQueued)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) FinishRun(id string, status model.RunStatus, summary any, errMsg string) error {
	raw, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	safeSummary := s.redactTransientText(string(raw))
	safeErr := s.redactTransientText(errMsg)
	_, err = s.db.Exec(`UPDATE runs SET status=?, summary_json=?, error=?, finished_at=? WHERE id=?`,
		status, safeSummary, safeErr, model.NowMs(), id)
	return err
}

func (s *Store) DeleteRun(id string) error {
	_, err := s.db.Exec(`DELETE FROM runs WHERE id=?`, id)
	return err
}

func (s *Store) GetRun(id string) (*model.Run, error) {
	var r model.Run
	err := s.db.QueryRow(`SELECT id,kind,status,config_json,summary_json,error,created_at,started_at,finished_at,source,batch_id,batch_name FROM runs WHERE id=?`, id).
		Scan(&r.ID, &r.Kind, &r.Status, &r.Config, &r.Summary, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.Source, &r.BatchID, &r.BatchName)
	if err != nil {
		return nil, err
	}
	if r.FinishedAt > 0 && r.StartedAt > 0 {
		r.DurationMs = r.FinishedAt - r.StartedAt
	}
	if cfg, err := s.decryptRunConfig(r.Config); err == nil {
		r.Config = cfg
	} else {
		return nil, fmt.Errorf("解密运行配置失败: %w", err)
	}
	return &r, nil
}

type RunRow struct {
	model.Run
	Summary model.RunSummary `json:"summary"`
}

func (s *Store) ListRuns(kind, status string, limit, offset int) ([]RunRow, int, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	clauses := []string{"1=1"}
	args := []any{}
	if kind != "" {
		clauses = append(clauses, "kind=?")
		args = append(args, kind)
	}
	if status != "" {
		clauses = append(clauses, "status=?")
		args = append(args, status)
	}
	where := strings.Join(clauses, " AND ")
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM runs WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT id,kind,status,config_json,summary_json,error,created_at,started_at,finished_at,source,batch_id,batch_name FROM runs WHERE ` + where + ` ORDER BY created_at DESC LIMIT ? OFFSET ?`
	rows, err := s.db.Query(q, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]RunRow, 0)
	for rows.Next() {
		var row RunRow
		r := &row.Run
		if err := rows.Scan(&r.ID, &r.Kind, &r.Status, &r.Config, &r.Summary, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.Source, &r.BatchID, &r.BatchName); err != nil {
			return nil, 0, err
		}
		if r.FinishedAt > 0 && r.StartedAt > 0 {
			r.DurationMs = r.FinishedAt - r.StartedAt
		}
		if cfg, err := s.decryptRunConfig(r.Config); err == nil {
			r.Config = cfg
		} else {
			return nil, 0, fmt.Errorf("解密运行配置失败: %w", err)
		}
		_ = json.Unmarshal([]byte(r.Summary), &row.Summary)
		out = append(out, row)
	}
	return out, total, rows.Err()
}

func (s *Store) MarkInterrupted() error {
	_, err := s.db.Exec(`UPDATE runs SET status=?, error=?, finished_at=? WHERE status IN ('queued','running')`,
		model.StatusInterrupted, "服务重启导致测试中断", model.NowMs())
	return err
}

func (s *Store) PurgeBefore(cutoffMs int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM runs WHERE finished_at > 0 AND finished_at < ?`, cutoffMs)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ---------- items ----------

const itemColumns = `id,run_id,item_index,attempts,target_id,target_name,model,protocol,case_id,case_name,category,severity,repetition,
	started_at,start_offset_ms,latency_ms,ttft_ms,generation_ms,tpot_ms,status,ok,prompt_tokens,completion_tokens,total_tokens,cached_tokens,
	cache_write_tokens,reasoning_tokens,local_prompt_tokens,token_source,cost,error_type,error_message,request_id,finish_reason,
	output_preview,output_text,request_json,response_json,response_headers,verdict,judge_json,checks_json,meta_json,created_at`

// itemColumnsLight 与 itemColumns 列数一致，但不从 SQLite 读取正文大字段，
// 避免“轻量读取”仍然传输并分配全部请求/响应文本与响应头。
const itemColumnsLight = `id,run_id,item_index,attempts,target_id,target_name,model,protocol,case_id,case_name,category,severity,repetition,
	started_at,start_offset_ms,latency_ms,ttft_ms,generation_ms,tpot_ms,status,ok,prompt_tokens,completion_tokens,total_tokens,cached_tokens,
	cache_write_tokens,reasoning_tokens,local_prompt_tokens,token_source,cost,error_type,error_message,request_id,finish_reason,
	output_preview,'' AS output_text,'' AS request_json,'' AS response_json,'' AS response_headers,verdict,judge_json,checks_json,meta_json,created_at`

func (s *Store) InsertItems(items []model.Item) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO run_items(run_id,item_index,attempts,target_id,target_name,model,protocol,case_id,case_name,category,severity,
		repetition,started_at,start_offset_ms,latency_ms,ttft_ms,generation_ms,tpot_ms,status,ok,prompt_tokens,completion_tokens,total_tokens,
		cached_tokens,cache_write_tokens,reasoning_tokens,local_prompt_tokens,token_source,cost,error_type,error_message,request_id,finish_reason,
		output_preview,output_text,request_json,response_json,response_headers,verdict,judge_json,checks_json,meta_json,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for i := range items {
		it := &items[i]
		judge, _ := json.Marshal(it.Judge)
		checks, _ := json.Marshal(it.Checks)
		meta, _ := json.Marshal(it.Meta)
		if string(judge) == "null" {
			judge = []byte("")
		}
		if len(meta) == 0 || string(meta) == "null" {
			meta = []byte("{}")
		}
		if len(checks) == 0 || string(checks) == "null" {
			checks = []byte("[]")
		}
		// 快速开始等临时上游的 URL/Key 不落库。
		judge = []byte(s.redactTransientText(string(judge)))
		checks = []byte(s.redactTransientText(string(checks)))
		meta = []byte(s.redactTransientText(string(meta)))
		it.ErrorMessage = s.redactTransientText(it.ErrorMessage)
		it.RequestJSON = s.redactTransientText(it.RequestJSON)
		it.ResponseJSON = s.redactTransientText(it.ResponseJSON)
		it.ResponseHeaders = s.redactTransientText(it.ResponseHeaders)
		it.OutputText = s.redactTransientText(it.OutputText)
		it.OutputPreview = s.redactTransientText(it.OutputPreview)
		if it.StartedAt == 0 {
			it.StartedAt = model.NowMs()
		}
		if _, err := stmt.Exec(it.RunID, it.Index, it.Attempts, it.TargetID, it.TargetName, it.Model, it.Protocol, it.CaseID, it.CaseName,
			it.Category, it.Severity, it.Repetition, it.StartedAt, it.StartOffsetMs, it.LatencyMs, it.TTFTMs, it.GenerationMs, it.TPOTMs,
			it.Status, boolInt(it.OK), it.PromptTokens, it.CompletionTokens, it.TotalTokens, it.CachedTokens, it.CacheWriteTokens,
			it.ReasoningTokens, it.LocalPromptTokens, it.TokenSource, it.Cost, it.ErrorType, it.ErrorMessage, it.RequestID, it.FinishReason,
			it.OutputPreview, it.OutputText, it.RequestJSON, it.ResponseJSON, it.ResponseHeaders, it.Verdict, string(judge), string(checks), string(meta), it.StartedAt); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

type ItemFilter struct {
	RunID    string
	TargetID string
	Model    string
	CaseID   string
	OnlyFail bool
	OnlyOK   bool
	Verdict  string
	Category string
	Search   string
	Limit    int
	Offset   int
	OrderAsc bool
}

func (s *Store) ListItems(f ItemFilter) ([]model.Item, int, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	where := []string{"run_id=?"}
	args := []any{f.RunID}
	if f.TargetID != "" {
		where = append(where, "target_id=?")
		args = append(args, f.TargetID)
	}
	if f.Model != "" {
		where = append(where, "model=?")
		args = append(args, f.Model)
	}
	if f.CaseID != "" {
		where = append(where, "case_id=?")
		args = append(args, f.CaseID)
	}
	if f.OnlyFail {
		where = append(where, "ok=0")
	}
	if f.OnlyOK {
		where = append(where, "ok=1")
	}
	if f.Verdict != "" {
		where = append(where, "verdict=?")
		args = append(args, f.Verdict)
	}
	if f.Category != "" {
		where = append(where, "category=?")
		args = append(args, f.Category)
	}
	if f.Search != "" {
		where = append(where, "(case_name LIKE ? OR model LIKE ? OR target_name LIKE ? OR error_message LIKE ?)")
		like := "%" + f.Search + "%"
		args = append(args, like, like, like, like)
	}
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM run_items WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := "DESC"
	if f.OrderAsc {
		order = "ASC"
	}
	// item_index is assigned when a request starts. Ordering by the database
	// row id breaks under concurrency because workers finish out of order.
	rows, err := s.db.Query(`SELECT `+itemColumnsLight+` FROM run_items WHERE `+clause+` ORDER BY item_index `+order+`, id `+order+` LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]model.Item, 0, f.Limit)
	for rows.Next() {
		it, err := scanItem(rows, true)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, it)
	}
	return out, total, rows.Err()
}

func (s *Store) GetItem(runID string, id int64) (*model.ItemDetail, error) {
	rows, err := s.db.Query(`SELECT `+itemColumns+` FROM run_items WHERE run_id=? AND id=?`, runID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, sql.ErrNoRows
	}
	it, err := scanItem(rows, false)
	if err != nil {
		return nil, err
	}
	d := it.Detail()
	return &d, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanItem(rows scanner, light bool) (model.Item, error) {
	var it model.Item
	var judgeJSON, checksJSON, metaJSON string
	err := rows.Scan(&it.ID, &it.RunID, &it.Index, &it.Attempts, &it.TargetID, &it.TargetName, &it.Model, &it.Protocol,
		&it.CaseID, &it.CaseName, &it.Category, &it.Severity, &it.Repetition, &it.StartedAt, &it.StartOffsetMs, &it.LatencyMs,
		&it.TTFTMs, &it.GenerationMs, &it.TPOTMs, &it.Status, &it.OK, &it.PromptTokens, &it.CompletionTokens, &it.TotalTokens,
		&it.CachedTokens, &it.CacheWriteTokens, &it.ReasoningTokens, &it.LocalPromptTokens, &it.TokenSource, &it.Cost,
		&it.ErrorType, &it.ErrorMessage, &it.RequestID, &it.FinishReason, &it.OutputPreview, &it.OutputText, &it.RequestJSON,
		&it.ResponseJSON, &it.ResponseHeaders, &it.Verdict, &judgeJSON, &checksJSON, &metaJSON, &it.CreatedAt)
	if err != nil {
		return it, err
	}
	if judgeJSON != "" {
		var j model.JudgeVerdict
		if json.Unmarshal([]byte(judgeJSON), &j) == nil {
			it.Judge = &j
		}
	}
	_ = json.Unmarshal([]byte(checksJSON), &it.Checks)
	if metaJSON != "" {
		_ = json.Unmarshal([]byte(metaJSON), &it.Meta)
	}
	// ResponseModel is persisted inside the meta blob so no schema migration
	// is needed; restore it for items written before the field existed.
	if it.ResponseModel == "" {
		it.ResponseModel = it.ResponseModelName()
	}
	if light {
		it.OutputText = ""
		it.RequestJSON = ""
		it.ResponseJSON = ""
		it.ResponseHeaders = ""
	}
	return it, nil
}

// ListItemsAll returns up to limit items for exports (limit <= 0 means all).
// Pass light=false to include request/response bodies.
func (s *Store) ListItemsAll(runID string, limit int, light bool) ([]model.Item, error) {
	if limit <= 0 || limit > 200000 {
		limit = 200000
	}
	cols := itemColumns
	if light {
		cols = itemColumnsLight
	}
	rows, err := s.db.Query(`SELECT `+cols+` FROM run_items WHERE run_id=? ORDER BY id ASC LIMIT ?`, runID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.Item, 0, 128)
	for rows.Next() {
		it, err := scanItem(rows, light)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// StreamItemsAll 逐行读取运行明细，避免导出时一次性把所有正文装进内存。
func (s *Store) StreamItemsAll(runID string, light bool, fn func(model.Item) error) error {
	cols := itemColumns
	if light {
		cols = itemColumnsLight
	}
	rows, err := s.db.Query(`SELECT `+cols+` FROM run_items WHERE run_id=? ORDER BY id ASC`, runID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		it, err := scanItem(rows, light)
		if err != nil {
			return err
		}
		if err := fn(it); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ItemsPayloadBytes 返回运行明细正文（输出/请求/响应）的总字节数，
// 用于在导出前限制一次性载入内存的大小。
func (s *Store) ItemsPayloadBytes(runID string) (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(
		LENGTH(CAST(output_text AS BLOB)) + LENGTH(CAST(request_json AS BLOB)) +
		LENGTH(CAST(response_json AS BLOB)) + LENGTH(CAST(response_headers AS BLOB))
	),0) FROM run_items WHERE run_id=?`, runID).Scan(&n)
	return n, err
}

// ItemsMetaBytes 返回运行明细元数据（含智力场景 HTML）的总字节数。
func (s *Store) ItemsMetaBytes(runID string) (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT COALESCE(SUM(LENGTH(CAST(meta_json AS BLOB))),0)
		FROM run_items WHERE run_id=?`, runID).Scan(&n)
	return n, err
}

func (s *Store) CountItems(runID string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM run_items WHERE run_id=?`, runID).Scan(&n)
	return n, err
}

// ---------- request snapshots ----------

func (s *Store) InsertSnapshots(list []model.Snapshot) error {
	if len(list) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO request_snapshots(run_id,run_kind,item_index,case_id,case_name,target_id,target_name,
		target_label,model,protocol,endpoint,request_id,repetition,request_time_ms,body_sha256,body_size,body_text,canonical_text,
		fingerprints_json,findings_json,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for i := range list {
		sn := &list[i]
		fp, _ := json.Marshal(sn.Fingerprints)
		findings, _ := json.Marshal(sn.Findings)
		if len(findings) == 0 {
			findings = []byte("[]")
		}
		sn.Endpoint = s.redactTransientText(sn.Endpoint)
		sn.Body = s.redactTransientText(sn.Body)
		sn.Canonical = s.redactTransientText(sn.Canonical)
		fp = []byte(s.redactTransientText(string(fp)))
		findings = []byte(s.redactTransientText(string(findings)))
		if sn.CreatedAt == 0 {
			sn.CreatedAt = model.NowMs()
		}
		if _, err := stmt.Exec(sn.RunID, sn.RunKind, sn.ItemIndex, sn.CaseID, sn.CaseName, sn.TargetID, sn.TargetName,
			sn.TargetLabel, sn.Model, sn.Protocol, sn.Endpoint, sn.RequestID, sn.Repetition, sn.RequestTime,
			sn.BodySHA256, sn.BodySize, sn.Body, sn.Canonical, string(fp), string(findings), sn.CreatedAt); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

type SnapshotFilter struct {
	RunID    string
	CaseID   string
	TargetID string
	Model    string
	Protocol string
	Search   string
	Limit    int
	Offset   int
	OrderAsc bool
}

func (s *Store) ListSnapshots(f SnapshotFilter) ([]model.Snapshot, int, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	if f.Limit > 500 {
		f.Limit = 500
	}
	where := []string{"1=1"}
	args := []any{}
	if f.RunID != "" {
		where = append(where, "run_id=?")
		args = append(args, f.RunID)
	}
	if f.CaseID != "" {
		where = append(where, "case_id=?")
		args = append(args, f.CaseID)
	}
	if f.TargetID != "" {
		where = append(where, "target_id=?")
		args = append(args, f.TargetID)
	}
	if f.Model != "" {
		where = append(where, "model=?")
		args = append(args, f.Model)
	}
	if f.Protocol != "" {
		where = append(where, "protocol=?")
		args = append(args, f.Protocol)
	}
	if f.Search != "" {
		like := "%" + f.Search + "%"
		where = append(where, "(case_name LIKE ? OR model LIKE ? OR target_label LIKE ? OR request_id LIKE ? OR body_sha256 LIKE ?)")
		args = append(args, like, like, like, like, like)
	}
	clause := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM request_snapshots WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	order := "DESC"
	if f.OrderAsc {
		order = "ASC"
	}
	rows, err := s.db.Query(`SELECT id,run_id,run_kind,item_index,case_id,case_name,target_id,target_name,target_label,model,
		protocol,endpoint,request_id,repetition,request_time_ms,body_sha256,body_size,fingerprints_json,findings_json,created_at
		FROM request_snapshots WHERE `+clause+` ORDER BY id `+order+` LIMIT ? OFFSET ?`, append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]model.Snapshot, 0, f.Limit)
	for rows.Next() {
		sn, err := scanSnapshot(rows, false)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, sn)
	}
	return out, total, rows.Err()
}

func (s *Store) GetSnapshot(id int64) (*model.SnapshotDetail, error) {
	rows, err := s.db.Query(`SELECT id,run_id,run_kind,item_index,case_id,case_name,target_id,target_name,target_label,model,
		protocol,endpoint,request_id,repetition,request_time_ms,body_sha256,body_size,fingerprints_json,findings_json,created_at,
		body_text,canonical_text FROM request_snapshots WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, sql.ErrNoRows
	}
	sn, err := scanSnapshot(rows, true)
	if err != nil {
		return nil, err
	}
	d := sn.Detail()
	return &d, nil
}

func scanSnapshot(rows scanner, withBody bool) (model.Snapshot, error) {
	var sn model.Snapshot
	var fpJSON, findingsJSON string
	dest := []any{&sn.ID, &sn.RunID, &sn.RunKind, &sn.ItemIndex, &sn.CaseID, &sn.CaseName, &sn.TargetID, &sn.TargetName,
		&sn.TargetLabel, &sn.Model, &sn.Protocol, &sn.Endpoint, &sn.RequestID, &sn.Repetition, &sn.RequestTime,
		&sn.BodySHA256, &sn.BodySize, &fpJSON, &findingsJSON, &sn.CreatedAt}
	if withBody {
		dest = append(dest, &sn.Body, &sn.Canonical)
	}
	if err := rows.Scan(dest...); err != nil {
		return sn, err
	}
	_ = json.Unmarshal([]byte(fpJSON), &sn.Fingerprints)
	if findingsJSON != "" {
		_ = json.Unmarshal([]byte(findingsJSON), &sn.Findings)
	}
	if sn.Findings == nil {
		sn.Findings = []model.Finding{}
	}
	return sn, nil
}

// ---------- settings ----------

func (s *Store) GetSetting(key, def string) string {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v); err != nil {
		return def
	}
	return v
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// SetSecretSetting encrypts the value with the process master key before it is
// written to the settings table. Used for hosted MCP headers and similar
// credentials that must not sit in plaintext in SQLite or in a run config.
func (s *Store) SetSecretSetting(key, plain string) error {
	enc, err := s.box.Encrypt(plain)
	if err != nil {
		return err
	}
	return s.SetSetting(key, enc)
}

func (s *Store) GetSecretSetting(key string) (string, error) {
	enc := s.GetSetting(key, "")
	if enc == "" {
		return "", nil
	}
	return s.box.Decrypt(enc)
}

// ---------- authenticity templates ----------

func (s *Store) CreateAuthenticityTemplate(t *model.AuthenticityTemplate) error {
	if t.ID == "" {
		t.ID = model.NewID("at_")
	}
	if t.CreatedAt == 0 {
		t.CreatedAt = model.NowMs()
	}
	if t.Status == "" {
		t.Status = "draft"
	}
	var maxVersion int
	_ = s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM authenticity_templates WHERE probe_id=? AND provider=?`,
		t.ProbeID, t.Provider).Scan(&maxVersion)
	t.Version = maxVersion + 1
	_, err := s.db.Exec(`INSERT INTO authenticity_templates
		(id,probe_id,provider,name,version,status,spec_json,sample_request_json,sample_response_json,note,source_run_id,source_item_id,created_by,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ProbeID, t.Provider, t.Name, t.Version, t.Status, t.Spec,
		t.SampleRequest, t.SampleResponse, t.Note, t.SourceRunID, t.SourceItemID, t.CreatedBy, t.CreatedAt)
	return err
}

func (s *Store) ListAuthenticityTemplates(probeID string, includeArchived bool) ([]model.AuthenticityTemplate, error) {
	where := []string{"1=1"}
	args := []any{}
	if strings.TrimSpace(probeID) != "" {
		where = append(where, "probe_id=?")
		args = append(args, probeID)
	}
	if !includeArchived {
		where = append(where, "status<>'archived'")
	}
	rows, err := s.db.Query(`SELECT id,probe_id,provider,name,version,status,spec_json,sample_request_json,sample_response_json,note,source_run_id,source_item_id,created_by,created_at
		FROM authenticity_templates WHERE `+strings.Join(where, " AND ")+` ORDER BY probe_id, provider, version DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AuthenticityTemplate{}
	for rows.Next() {
		t, err := scanAuthenticityTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetAuthenticityTemplate(id string) (*model.AuthenticityTemplate, error) {
	row := s.db.QueryRow(`SELECT id,probe_id,provider,name,version,status,spec_json,sample_request_json,sample_response_json,note,source_run_id,source_item_id,created_by,created_at
		FROM authenticity_templates WHERE id=?`, id)
	t, err := scanAuthenticityTemplate(row)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func scanAuthenticityTemplate(rows scanner) (model.AuthenticityTemplate, error) {
	var t model.AuthenticityTemplate
	err := rows.Scan(&t.ID, &t.ProbeID, &t.Provider, &t.Name, &t.Version, &t.Status, &t.Spec,
		&t.SampleRequest, &t.SampleResponse, &t.Note, &t.SourceRunID, &t.SourceItemID, &t.CreatedBy, &t.CreatedAt)
	return t, err
}

func (s *Store) ActiveAuthenticityTemplate(probeID, provider string) (*model.AuthenticityTemplate, error) {
	row := s.db.QueryRow(`SELECT id,probe_id,provider,name,version,status,spec_json,sample_request_json,sample_response_json,note,source_run_id,source_item_id,created_by,created_at
		FROM authenticity_templates WHERE probe_id=? AND (provider='' OR provider=?) AND status='active'
		ORDER BY CASE WHEN provider=? THEN 0 ELSE 1 END, version DESC LIMIT 1`,
		probeID, provider, provider)
	t, err := scanAuthenticityTemplate(row)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) PublishAuthenticityTemplate(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	var probeID, provider string
	if err := tx.QueryRow(`SELECT probe_id,provider FROM authenticity_templates WHERE id=?`, id).Scan(&probeID, &provider); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`UPDATE authenticity_templates SET status='archived' WHERE probe_id=? AND provider=? AND status='active'`, probeID, provider); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`UPDATE authenticity_templates SET status='active' WHERE id=?`, id); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (s *Store) ArchiveAuthenticityTemplate(id string) error {
	_, err := s.db.Exec(`UPDATE authenticity_templates SET status='archived' WHERE id=? AND status<>'archived'`, id)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// PromptOverridePatch 描述一次提示词 Token 基准的合并写入。
type PromptOverridePatch struct {
	PromptID            string
	ExpectedContentHash string
	Overrides           map[string]int
}

// PromptNotFoundError 表示校准确认时提示词已不存在。
type PromptNotFoundError struct{ ID string }

func (e *PromptNotFoundError) Error() string { return "提示词不存在或已被删除：" + e.ID }

// PromptContentChangedError 表示校准期间提示词内容被修改。
type PromptContentChangedError struct{ Name string }

func (e *PromptContentChangedError) Error() string {
	return "提示词「" + e.Name + "」内容在校准期间已变更，请重新校准"
}

// ApplyPromptTokenOverrides 在单个事务内读取最新提示词、校验内容摘要并合并基准，
// 只更新 token_overrides 相关列，避免覆盖并发的提示词内容修改。
func (s *Store) ApplyPromptTokenOverrides(patches []PromptOverridePatch) ([]model.Prompt, error) {
	if len(patches) == 0 {
		return nil, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	now := model.NowMs()
	updated := make([]model.Prompt, 0, len(patches))
	for _, patch := range patches {
		var p model.Prompt
		var builtin int
		var overridesRaw, hash string
		err := tx.QueryRow(`SELECT id,name,category,content,builtin,token_overrides_json,token_overrides_hash,created_at,updated_at FROM prompts WHERE id=?`, patch.PromptID).
			Scan(&p.ID, &p.Name, &p.Category, &p.Content, &builtin, &overridesRaw, &hash, &p.CreatedAt, &p.UpdatedAt)
		if err == sql.ErrNoRows {
			return nil, &PromptNotFoundError{ID: patch.PromptID}
		}
		if err != nil {
			return nil, err
		}
		p.Builtin = builtin != 0
		parsePromptOverrides(&p, overridesRaw, hash)
		if patch.ExpectedContentHash != "" && model.HashText(p.Content) != patch.ExpectedContentHash {
			return nil, &PromptContentChangedError{Name: p.Name}
		}
		overrides := map[string]int{}
		// 内容未变更时保留其他口径的现有基准；已失效的旧基准只保留本次写入值。
		active := len(p.TokenOverrides) > 0 && p.TokenOverridesHash != "" &&
			p.TokenOverridesHash == model.HashText(p.Content)
		if active {
			for k, v := range p.TokenOverrides {
				overrides[k] = v
			}
		}
		for path, tokens := range patch.Overrides {
			overrides[path] = tokens
		}
		p.TokenOverrides = normalizePromptOverrides(overrides)
		p.TokenOverridesHash = ""
		if len(p.TokenOverrides) > 0 {
			p.TokenOverridesHash = model.HashText(p.Content)
		}
		raw := "{}"
		if len(p.TokenOverrides) > 0 {
			b, err := json.Marshal(p.TokenOverrides)
			if err != nil {
				return nil, err
			}
			raw = string(b)
		}
		res, err := tx.Exec(`UPDATE prompts SET token_overrides_json=?, token_overrides_hash=?, updated_at=? WHERE id=?`,
			raw, p.TokenOverridesHash, now, p.ID)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil, &PromptNotFoundError{ID: p.ID}
		}
		p.UpdatedAt = now
		p.TokenOverridesStale = false
		updated = append(updated, p)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}
