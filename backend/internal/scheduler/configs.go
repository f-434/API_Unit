package scheduler

import (
	"encoding/json"
	"fmt"
	"strings"

	"apiunit/internal/engine"
	"apiunit/internal/model"
	"apiunit/internal/store"
)

func defaultRetry() engine.RetryPolicy {
	return engine.RetryPolicy{
		MaxRetries: 1, BackoffMs: 800, MaxBackoffMs: 5000,
		RetryOn429: true, RetryOn5xx: true, RetryOnNetwork: true,
	}
}

// BuildRunConfig 根据定时任务勾选的模块、目标与模型生成该模块的默认运行配置。
// 前端传入的模块参数覆盖（override）会按字段深度合并到默认配置中；未修改的
// 参数继续使用各模块的轻量默认值。
func BuildRunConfig(st *store.Store, manager *engine.Manager, kind model.RunKind, target model.ScheduleTaskTarget, override map[string]any) (json.RawMessage, error) {
	models := make([]string, 0, len(target.Models))
	seen := map[string]bool{}
	for _, m := range target.Models {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		models = append(models, m)
	}
	if target.TargetID == "" || len(models) == 0 {
		return nil, fmt.Errorf("目标或模型为空")
	}
	targetInfo, err := st.GetTarget(target.TargetID, false)
	if err != nil {
		return nil, fmt.Errorf("目标不存在: %s", target.TargetID)
	}
	label := strings.TrimSpace(targetInfo.Name)
	retry := defaultRetry()

	// 新模块只要实现可选接口即可自动接入定时任务，无需调度器逐个适配。
	if manager != nil {
		if mod := manager.Module(kind); mod != nil {
			if provider, ok := mod.(engine.ScheduleConfigProvider); ok {
				raw, err := provider.BuildScheduleConfig(st, target.TargetID, models)
				if err != nil {
					return nil, err
				}
				base := map[string]any{}
				if err := json.Unmarshal(raw, &base); err != nil {
					return nil, fmt.Errorf("模块默认配置解析失败: %w", err)
				}
				clean, targetOpts := splitOverride(override)
				mergeOverride(base, clean)
				applyTargetOptions(kind, base, targetOpts)
				return json.Marshal(base)
			}
		}
	}

	var cfg any
	switch kind {
	case model.KindStress:
		cfg = map[string]any{
			"targetId": target.TargetID,
			"models":   modelSpecs(models),
			"request": map[string]any{
				"systemPrompt": "", "prompt": "请用三句话介绍你自己。",
				"maxTokens": 256, "temperature": 0.7, "stream": true,
			},
			"load": map[string]any{
				"mode": "fixed", "totalRequests": 5, "concurrency": 2,
				"durationSec": 60, "rampStart": 1, "rampEnd": 10, "rampStep": 2, "rampStepSec": 10, "rpsLimit": 0,
			},
			"retry": retry, "timeoutMs": 120000, "parallelModels": false,
			"captureBodies": false, "tokenizerStrategy": "auto",
		}
	case model.KindCacheHit:
		warmupWait := 1000
		cfg = map[string]any{
			"targets": singleTargetList(target.TargetID, coreModels(models), label),
			"count":   3, "concurrency": 2, "warmup": true, "warmupWaitMs": warmupWait,
			"apiStyle": "chat", "cacheKey": "", "systemPrompt": "", "prefixRepeat": 80,
			"userPrompt": "Reply with only: OK", "maxOutputTokens": 256,
			"timeoutMs": 120000, "retry": retry, "capture": false,
		}
	case model.KindTokenAudit:
		prompts, err := st.ListPrompts()
		if err != nil || len(prompts) == 0 {
			return nil, fmt.Errorf("提示词库为空，无法运行 Token 审计")
		}
		cfg = map[string]any{
			"targets":             singleTargetList(target.TargetID, coreModels(models), label),
			"promptIds":           []string{prompts[0].ID},
			"repetitions":         1,
			"maxOutputTokens":     256,
			"temperature":         0,
			"stream":              false,
			"concurrency":         2,
			"timeoutMs":           120000,
			"anomalyThresholdPct": 10,
			"baseline":            "min",
			"checkLocal":          true,
			"retry":               retry,
		}
	case model.KindRequestDiff:
		cfg = map[string]any{
			"targets": singleTargetList(target.TargetID, coreModels(models), label),
			"cases": []any{map[string]any{
				"id": "default", "name": "默认请求",
				"request": map[string]any{
					"model":     models[0],
					"messages":  []any{map[string]any{"role": "user", "content": "请用三句话介绍你自己。"}},
					"maxTokens": 256, "temperature": 0.7,
				},
			}},
			"repetitions": 1, "concurrency": 2, "timeoutMs": 120000, "maxOutputTokens": 0,
			"stream": false, "anomalyThresholdPct": 10, "baseline": "min", "checkLocal": true, "retry": retry,
		}
	case model.KindInjection:
		attacks, err := st.ListAttacks()
		if err != nil || len(attacks) == 0 {
			return nil, fmt.Errorf("攻击用例库为空，无法运行提示词注入测试")
		}
		ids := make([]string, 0, 5)
		for i := 0; i < len(attacks) && i < 5; i++ {
			ids = append(ids, attacks[i].ID)
		}
		cfg = map[string]any{
			"targets":   singleTargetList(target.TargetID, coreModels(models), label),
			"attackIds": ids, "repetitions": 1, "concurrency": 2, "timeoutMs": 120000,
			"maxOutputTokens": 512, "temperature": 0.7, "stream": false,
			"judge": map[string]any{"mode": "hybrid", "targetId": "", "model": "", "maxTokens": 400, "timeoutMs": 60000, "rubric": ""},
			"retry": retry,
		}
	case model.KindClaudeSignature:
		cfg = map[string]any{
			"targets": []any{map[string]any{
				"targetId": target.TargetID, "models": models, "authMode": "auto", "label": label,
			}},
			"count": 2, "concurrency": 2, "delayMs": 500, "timeoutMs": 180000,
			"maxTokens": 16000, "thinking": "auto", "budgetTokens": 4096, "effort": "",
			"retry": map[string]any{
				"maxRetries": 1, "backoffMs": 800, "maxBackoffMs": 5000,
				"retryOn429": true, "retryOn5xx": true, "retryOnNetwork": true,
			},
		}
	default:
		return nil, fmt.Errorf("不支持定时运行的测试类型: %s", kind)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	base := map[string]any{}
	if err := json.Unmarshal(raw, &base); err != nil {
		return nil, err
	}
	clean, targetOpts := splitOverride(override)
	mergeOverride(base, clean)
	applyTargetOptions(kind, base, targetOpts)
	return json.Marshal(base)
}

// splitOverride 拆出前端为单目标快捷配置提供的 targetOptions；
// 兼容旧调用方：没有该字段时原样返回 override。
func splitOverride(override map[string]any) (map[string]any, map[string]any) {
	if override == nil {
		return nil, nil
	}
	raw, ok := override["targetOptions"]
	if !ok {
		return override, nil
	}
	opts, _ := raw.(map[string]any)
	clean := make(map[string]any, len(override))
	for k, v := range override {
		if k != "targetOptions" {
			clean[k] = v
		}
	}
	return clean, opts
}

// applyTargetOptions 把快捷配置里的单目标选项应用到生成的目标配置上。
// 这些选项对应手动测试页中每个目标的协议、认证方式、探针接口与模型参数。
func applyTargetOptions(kind model.RunKind, base, opts map[string]any) {
	if len(opts) == 0 || base == nil {
		return
	}
	str := func(key string) string {
		v, ok := opts[key]
		if !ok || v == nil {
			return ""
		}
		s, ok := v.(string)
		if !ok {
			return ""
		}
		return strings.TrimSpace(s)
	}
	targets, _ := base["targets"].([]any)
	setAll := func(key, value string) {
		if value == "" {
			return
		}
		for _, item := range targets {
			if m, ok := item.(map[string]any); ok {
				m[key] = value
			}
		}
	}
	switch kind {
	case model.KindCacheHit, model.KindTokenAudit:
		setAll("protocol", str("protocol"))
	case model.KindClaudeSignature:
		setAll("authMode", str("authMode"))
	case model.KindAuthenticity:
		setAll("protocol", str("protocol"))
		setAll("authMode", str("authMode"))
		setAll("apiStyle", str("apiStyle"))
		setAll("apiVersion", str("apiVersion"))
	case model.KindImageDetection:
		setAll("protocol", str("protocol"))
		kindOpt := str("modelKind")
		sizeOpt := str("size")
		if kindOpt == "auto" {
			kindOpt = ""
		}
		if sizeOpt == "auto" {
			sizeOpt = ""
		}
		if kindOpt == "" && sizeOpt == "" {
			return
		}
		for _, item := range targets {
			t, ok := item.(map[string]any)
			if !ok {
				continue
			}
			models, _ := t["models"].([]any)
			for _, mi := range models {
				m, ok := mi.(map[string]any)
				if !ok {
					continue
				}
				if kindOpt != "" {
					m["kind"] = kindOpt
				}
				if sizeOpt != "" {
					m["size"] = sizeOpt
				}
			}
		}
	}
}

// mergeOverride 深度合并用户覆盖参数；目标与模型仍由定时任务的目标选择控制。
// 只在顶层忽略 targets/targetId/models，嵌套字段（例如 injection 的
// judge.targetId）必须允许覆盖。
func mergeOverride(base, override map[string]any) {
	mergeOverrideLevel(base, override, true)
}

func mergeOverrideLevel(base, override map[string]any, top bool) {
	for k, v := range override {
		if top && (k == "targets" || k == "targetId" || k == "models") {
			continue
		}
		if vm, ok := v.(map[string]any); ok {
			if bm, ok := base[k].(map[string]any); ok {
				mergeOverrideLevel(bm, vm, false)
				continue
			}
		}
		base[k] = v
	}
}

func modelSpecs(models []string) []any {
	out := make([]any, 0, len(models))
	for _, m := range models {
		out = append(out, map[string]any{"model": m, "protocol": "auto"})
	}
	return out
}

func coreModels(models []string) []string {
	return append([]string(nil), models...)
}

// singleTargetList 生成 token_audit/injection/request_diff/cache_hit 共用的
// 单目标 TargetSpec 数组；一个定时任务会按目标拆分成独立运行。
func singleTargetList(targetID string, models []string, label string) []any {
	out := make([]any, 0, len(models))
	for _, m := range models {
		out = append(out, map[string]any{
			"targetId": targetID, "model": m, "protocol": "auto",
			"tokenizer": "auto", "label": label,
		})
	}
	return out
}
