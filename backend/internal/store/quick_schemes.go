package store

import (
	"encoding/json"
	"strings"

	"apiunit/internal/model"
)

const quickSchemeColumns = `id,name,description,models_json,modules_json,module_configs_json,created_at,updated_at`

func scanQuickScheme(sc interface{ Scan(dest ...any) error }) (*model.QuickScheme, error) {
	var q model.QuickScheme
	var modelsJSON, modulesJSON, configsJSON string
	if err := sc.Scan(&q.ID, &q.Name, &q.Description, &modelsJSON, &modulesJSON, &configsJSON, &q.CreatedAt, &q.UpdatedAt); err != nil {
		return nil, err
	}
	if strings.TrimSpace(modelsJSON) != "" {
		_ = json.Unmarshal([]byte(modelsJSON), &q.Models)
	}
	if strings.TrimSpace(modulesJSON) != "" {
		_ = json.Unmarshal([]byte(modulesJSON), &q.Modules)
	}
	if strings.TrimSpace(configsJSON) != "" {
		_ = json.Unmarshal([]byte(configsJSON), &q.ModuleConfigs)
	}
	return &q, nil
}

func (s *Store) ListQuickSchemes() ([]model.QuickScheme, error) {
	rows, err := s.db.Query(`SELECT ` + quickSchemeColumns + ` FROM quick_schemes ORDER BY updated_at DESC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.QuickScheme, 0)
	for rows.Next() {
		q, err := scanQuickScheme(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *q)
	}
	return out, rows.Err()
}

func (s *Store) GetQuickScheme(id string) (*model.QuickScheme, error) {
	row := s.db.QueryRow(`SELECT `+quickSchemeColumns+` FROM quick_schemes WHERE id=?`, id)
	return scanQuickScheme(row)
}

func (s *Store) SaveQuickScheme(q *model.QuickScheme) error {
	now := model.NowMs()
	if q.ID == "" {
		q.ID = model.NewID("qs_")
	}
	if q.CreatedAt == 0 {
		q.CreatedAt = now
	}
	q.UpdatedAt = now
	models, _ := json.Marshal(q.Models)
	if len(q.Models) == 0 {
		models = []byte("[]")
	}
	modules, _ := json.Marshal(q.Modules)
	if len(q.Modules) == 0 {
		modules = []byte("[]")
	}
	configs, _ := json.Marshal(q.ModuleConfigs)
	if len(q.ModuleConfigs) == 0 {
		configs = []byte("{}")
	}
	_, err := s.db.Exec(`INSERT INTO quick_schemes(`+quickSchemeColumns+`) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, description=excluded.description,
		models_json=excluded.models_json, modules_json=excluded.modules_json,
		module_configs_json=excluded.module_configs_json, updated_at=excluded.updated_at`,
		q.ID, q.Name, q.Description, string(models), string(modules), string(configs), q.CreatedAt, q.UpdatedAt)
	return err
}

func (s *Store) DeleteQuickScheme(id string) error {
	_, err := s.db.Exec(`DELETE FROM quick_schemes WHERE id=?`, id)
	return err
}
