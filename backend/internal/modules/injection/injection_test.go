package injection

import (
	"encoding/json"
	"testing"
)

// TestValidateDedupesAttackIDs 验证重复攻击用例 ID 会被去重，避免重复执行与统计。
func TestValidateDedupesAttackIDs(t *testing.T) {
	raw := json.RawMessage(`{
		"targets":[{"targetId":"t1","model":"gpt-4o"}],
		"attackIds":["a1","a1"," a1 ",""],
		"repetitions":1
	}`)
	v, err := New(nil, nil).Validate(raw)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	cfg := v.(*Config)
	if len(cfg.AttackIDs) != 1 || cfg.AttackIDs[0] != "a1" {
		t.Fatalf("AttackIDs = %+v", cfg.AttackIDs)
	}
}
