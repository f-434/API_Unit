package store

import (
	"strings"

	"apiunit/internal/model"
)

// RegisterTransientTarget 在内存中登记一个仅本次测试使用的临时上游。
// URL/Key 不写入数据库，进程重启或 RemoveTransientTarget 后即消失。
func (s *Store) RegisterTransientTarget(t model.TargetSecret) {
	s.transientMu.Lock()
	if s.transientTargets == nil {
		s.transientTargets = map[string]model.TargetSecret{}
	}
	s.transientTargets[t.ID] = t
	s.transientMu.Unlock()
}

func (s *Store) RemoveTransientTarget(id string) {
	s.transientMu.Lock()
	delete(s.transientTargets, id)
	s.transientMu.Unlock()
}

func (s *Store) getTransientTarget(id string, withSecret bool) (*model.TargetSecret, bool) {
	s.transientMu.RLock()
	t, ok := s.transientTargets[id]
	s.transientMu.RUnlock()
	if !ok {
		return nil, false
	}
	if !withSecret {
		t.APIKey = ""
	}
	t.HasKey = t.APIKey != "" || t.KeyMasked != ""
	return &t, true
}

// redactTransientText 移除所有临时上游的 URL 与 Key，确保快速开始的敏感
// 信息不会通过 endpoint、错误消息、报告或快照落库。
func (s *Store) redactTransientText(text string) string {
	if text == "" {
		return text
	}
	s.transientMu.RLock()
	defer s.transientMu.RUnlock()
	for _, t := range s.transientTargets {
		if t.BaseURL != "" {
			text = strings.ReplaceAll(text, t.BaseURL, "[临时上游]")
		}
		if len(t.APIKey) >= 4 {
			text = strings.ReplaceAll(text, t.APIKey, "***")
		}
	}
	return text
}
