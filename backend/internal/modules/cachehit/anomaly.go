package cachehit

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"apiunit/internal/model"
)

type cacheModelKey struct {
	target string
	model  string
}

func normalizeAnomalyConfig(a *AnomalyConfig) error {
	if a.MinSamples <= 0 {
		a.MinSamples = 10
	}
	if a.MinSamples < 2 || a.MinSamples > 200 {
		return fmt.Errorf("异常检测最小样本数需在 2 到 200 之间")
	}
	if a.RatioPrecision <= 0 {
		a.RatioPrecision = 3
	}
	if a.RatioPrecision > 8 {
		return fmt.Errorf("异常检测比例精度不能超过 8 位小数")
	}
	if a.ConcentrationThresholdPct <= 0 {
		a.ConcentrationThresholdPct = 50
	}
	if a.ConcentrationThresholdPct > 100 {
		return fmt.Errorf("异常检测集中度阈值不能超过 100%%")
	}
	if a.MinDistinctInputs <= 0 {
		a.MinDistinctInputs = 2
	}
	if a.MinDistinctInputs > 20 {
		return fmt.Errorf("异常检测最小不同输入数不能超过 20")
	}
	if a.MaxSimpleDenominator <= 0 {
		a.MaxSimpleDenominator = 20
	}
	if a.MaxSimpleDenominator < 1 || a.MaxSimpleDenominator > 1000 {
		return fmt.Errorf("异常检测约分分母上限需在 1 到 1000 之间")
	}
	if a.ZeroThinkingMinPromptTokens < 0 {
		return fmt.Errorf("零思考判定最小 prompt Token 不能为负数")
	}
	if a.ZeroThinkingMinPromptTokens == 0 {
		a.ZeroThinkingMinPromptTokens = 30000
	}
	return nil
}

// geminiSupportsThinking 判断 Gemini 模型是否宣称支持 thinking（2.5+ / 3.x+）。
func geminiSupportsThinking(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimPrefix(m, "models/")
	if i := strings.Index(m, "gemini-"); i >= 0 {
		m = m[i:]
	}
	rest := strings.TrimPrefix(m, "gemini-")
	if rest == m {
		return false
	}
	i, major := 0, 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		major = major*10 + int(rest[i]-'0')
		i++
	}
	if i == 0 {
		return false
	}
	if major > 2 {
		return true
	}
	if major < 2 {
		return false
	}
	if i >= len(rest) || rest[i] != '.' {
		return false
	}
	i++
	minor, start := 0, i
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		minor = minor*10 + int(rest[i]-'0')
		i++
	}
	return i > start && minor >= 5
}

func isEmpty200Item(it model.Item) bool {
	if it.Status < 200 || it.Status >= 300 || it.OK {
		return false
	}
	if it.ErrorType == "blocked" || it.ErrorType == "parse" || it.ErrorType == "network" {
		return false
	}
	if strings.TrimSpace(it.OutputPreview) != "" {
		return false
	}
	switch it.ErrorType {
	case "empty", "protocol", "no_usage":
		return true
	case "":
		return it.PromptTokens == 0 && it.CompletionTokens == 0 &&
			it.CachedTokens == 0 && it.ReasoningTokens == 0
	}
	return false
}

type anomalyCandidate struct {
	metric  string
	rule    string
	idx     []int
	count   int
	ratio   float64
	details string
}

func analyzeCacheAnomalies(cfg *Config, requests []RequestReport, models map[cacheModelKey]*ModelReport, summary *Summary) {
	a := &cfg.Anomaly
	hasFlag := func(r *RequestReport, flag string) bool {
		for _, f := range r.Flags {
			if f == flag {
				return true
			}
		}
		return false
	}
	addFlag := func(r *RequestReport, flag string) {
		if !hasFlag(r, flag) {
			r.Flags = append(r.Flags, flag)
		}
	}

	byModel := make(map[cacheModelKey][]int, len(models))
	for i := range requests {
		r := &requests[i]
		k := cacheModelKey{r.TargetID, r.Model}
		if m := models[k]; m != nil {
			if r.Warmup {
				continue
			}
			byModel[k] = append(byModel[k], i)
			if r.Empty200 {
				m.Empty200++
			}
			if r.Status != "error" {
				m.ReasoningTokens += int64(r.ReasoningTokens)
				if a.enabled() && r.Protocol == string(model.ProtocolGemini) &&
					geminiSupportsThinking(r.Model) &&
					r.PromptTokens >= a.ZeroThinkingMinPromptTokens && r.ReasoningTokens == 0 {
					r.ZeroThinking = true
					addFlag(r, "zero_thinking")
					m.ZeroThinking++
				}
			}
		}
	}

	for k, m := range models {
		indices := byModel[k]
		if m.Succeeded > 0 {
			m.AvgReasoningTokens = float64(m.ReasoningTokens) / float64(m.Succeeded)
			m.ZeroThinkingRate = float64(m.ZeroThinking) / float64(m.Succeeded) * 100
		}
		if m.ZeroThinking > 0 {
			m.AnomalyFlags = appendUnique(m.AnomalyFlags, "zero_thinking")
		}
		if m.Empty200 > 0 {
			m.AnomalyFlags = appendUnique(m.AnomalyFlags, "empty_200")
		}

		if a.enabled() {
			var cachedIdx []int
			for _, idx := range indices {
				r := requests[idx]
				if r.Status != "error" && r.PromptTokens > 0 && r.CachedTokens > 0 {
					cachedIdx = append(cachedIdx, idx)
				}
			}
			if len(cachedIdx) >= a.MinSamples {
				cand := bestFixedRatioCandidate(cachedIdx, requests, a)
				if cand != nil {
					m.SuspiciousFixedRatio = true
					m.FixedRatioCount = int64(cand.count)
					m.FixedRatioRate = float64(cand.count) / float64(len(cachedIdx)) * 100
					m.DominantCacheRatioPct = cand.ratio * 100
					m.FixedRatioMetric = cand.metric
					m.FixedRatioRule = cand.rule
					m.AnomalyFlags = appendUnique(m.AnomalyFlags, "fixed_cache_ratio")
					for _, idx := range cand.idx {
						addFlag(&requests[idx], "fixed_cache_ratio")
					}
				}
			}
		}

		m.Groups = buildBehaviorGroups(m, indices, requests, hasFlag)
		summary.Empty200 += m.Empty200
		summary.ZeroThinking += m.ZeroThinking
		summary.ReasoningTokens += m.ReasoningTokens
		if m.SuspiciousFixedRatio {
			summary.SuspiciousModels++
			summary.FixedRatioCount += m.FixedRatioCount
		}
	}
}

func bestFixedRatioCandidate(cachedIdx []int, requests []RequestReport, a *AnomalyConfig) *anomalyCandidate {
	metrics := []struct {
		name string
		den  func(RequestReport) int
	}{
		{"cached/prompt", func(r RequestReport) int { return r.PromptTokens }},
		{"cached/(prompt+cached)", func(r RequestReport) int { return r.PromptTokens + r.CachedTokens }},
	}
	var best *anomalyCandidate
	for _, metric := range metrics {
		if c := concentrationCandidate(cachedIdx, requests, a, metric.name, metric.den); betterCandidate(c, best) {
			best = c
		}
		if c := simpleFractionCandidate(cachedIdx, requests, a, metric.name, metric.den); betterCandidate(c, best) {
			best = c
		}
	}
	return best
}

func betterCandidate(c, best *anomalyCandidate) bool {
	if c == nil {
		return false
	}
	if best == nil {
		return true
	}
	if c.count != best.count {
		return c.count > best.count
	}
	// 同等数量下优先精确整数比规则，证据更强。
	if c.rule != best.rule {
		return c.rule == "simple_fraction"
	}
	return false
}

func concentrationCandidate(cachedIdx []int, requests []RequestReport, a *AnomalyConfig, metric string, denom func(RequestReport) int) *anomalyCandidate {
	scale := math.Pow10(a.RatioPrecision)
	buckets := map[int64][]int{}
	denoms := map[int64]map[int]bool{}
	ratioSum := map[int64]float64{}
	for _, idx := range cachedIdx {
		r := requests[idx]
		d := denom(r)
		if d <= 0 || r.CachedTokens <= 0 {
			continue
		}
		ratio := float64(r.CachedTokens) / float64(d)
		key := int64(math.Round(ratio * scale))
		buckets[key] = append(buckets[key], idx)
		if denoms[key] == nil {
			denoms[key] = map[int]bool{}
		}
		denoms[key][d] = true
		ratioSum[key] += ratio
	}
	total := len(cachedIdx)
	var best *anomalyCandidate
	for key, idxs := range buckets {
		share := float64(len(idxs)) / float64(total) * 100
		distinct := len(denoms[key])
		if share < a.ConcentrationThresholdPct || distinct < a.MinDistinctInputs {
			continue
		}
		ratio := ratioSum[key] / float64(len(idxs))
		cand := &anomalyCandidate{
			metric: metric, rule: "concentration", idx: idxs, count: len(idxs), ratio: ratio,
			details: fmt.Sprintf("集中度 %.1f%%，不同输入长度 %d 个", share, distinct),
		}
		if betterCandidate(cand, best) {
			best = cand
		}
	}
	return best
}

func simpleFractionCandidate(cachedIdx []int, requests []RequestReport, a *AnomalyConfig, metric string, denom func(RequestReport) int) *anomalyCandidate {
	groups := map[string][]int{}
	denoms := map[string]map[int]bool{}
	ratioSum := map[string]float64{}
	for _, idx := range cachedIdx {
		r := requests[idx]
		d := denom(r)
		if d <= 0 || r.CachedTokens <= 0 || r.CachedTokens >= d {
			continue
		}
		g := gcdInt(r.CachedTokens, d)
		num, den := r.CachedTokens/g, d/g
		if den <= 1 || den > a.MaxSimpleDenominator {
			continue
		}
		key := fmt.Sprintf("%d/%d", num, den)
		groups[key] = append(groups[key], idx)
		if denoms[key] == nil {
			denoms[key] = map[int]bool{}
		}
		denoms[key][d] = true
		ratioSum[key] += float64(r.CachedTokens) / float64(d)
	}
	total := len(cachedIdx)
	var best *anomalyCandidate
	for key, idxs := range groups {
		share := float64(len(idxs)) / float64(total) * 100
		distinct := len(denoms[key])
		if share < a.ConcentrationThresholdPct || distinct < a.MinDistinctInputs {
			continue
		}
		ratio := ratioSum[key] / float64(len(idxs))
		cand := &anomalyCandidate{
			metric: metric, rule: "simple_fraction", idx: idxs, count: len(idxs), ratio: ratio,
			details: fmt.Sprintf("约分比例 %s，不同输入长度 %d 个，占比 %.1f%%", key, distinct, share),
		}
		if betterCandidate(cand, best) {
			best = cand
		}
	}
	return best
}

func gcdInt(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func buildBehaviorGroups(m *ModelReport, indices []int, requests []RequestReport, hasFlag func(*RequestReport, string) bool) []BehaviorGroup {
	type acc struct {
		group     BehaviorGroup
		latSum    float64
		latN      int
		reasonSum int64
		reasonN   int64
	}
	accs := map[string]*acc{}
	order := []string{"fixed_ratio", "natural_cache", "no_cache", "empty_200", "error"}
	names := map[string]string{
		"fixed_ratio":   "疑似固定比例缓存",
		"natural_cache": "自然缓存命中",
		"no_cache":      "未命中缓存",
		"empty_200":     "空包 200",
		"error":         "请求失败",
	}
	get := func(key string) *acc {
		a := accs[key]
		if a == nil {
			a = &acc{group: BehaviorGroup{Key: key, Name: names[key]}}
			accs[key] = a
		}
		return a
	}
	for _, idx := range indices {
		r := requests[idx]
		key := "natural_cache"
		switch {
		case r.Empty200:
			key = "empty_200"
		case r.Status == "error":
			key = "error"
		case r.Status == "miss":
			key = "no_cache"
		case hasFlag(&r, "fixed_cache_ratio"):
			key = "fixed_ratio"
		}
		a := get(key)
		a.group.Requests++
		if r.Status == "error" {
			a.group.Failed++
		} else {
			a.group.Succeeded++
			a.group.InputTokens += int64(r.PromptTokens)
			a.group.CachedTokens += int64(r.CachedTokens)
			a.reasonSum += int64(r.ReasoningTokens)
			a.reasonN++
		}
		if r.Status == "hit" {
			a.group.Hits++
		}
		if r.Empty200 {
			a.group.Empty200++
		}
		if r.ZeroThinking {
			a.group.ZeroThinking++
		}
		if r.LatencyMs > 0 {
			a.latSum += r.LatencyMs
			a.latN++
		}
	}
	out := make([]BehaviorGroup, 0, len(accs))
	for _, key := range order {
		a := accs[key]
		if a == nil {
			continue
		}
		g := a.group
		if g.Succeeded > 0 {
			g.HitRate = float64(g.Hits) / float64(g.Succeeded) * 100
			if g.InputTokens > 0 {
				g.CacheRate = float64(g.CachedTokens) / float64(g.InputTokens) * 100
			}
			g.AvgReasoningTokens = float64(a.reasonSum) / float64(g.Succeeded)
		}
		if a.latN > 0 {
			g.AvgLatencyMs = a.latSum / float64(a.latN)
		}
		out = append(out, g)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return groupOrderIndex(order, out[i].Key) < groupOrderIndex(order, out[j].Key)
	})
	return out
}

func groupOrderIndex(order []string, key string) int {
	for i, k := range order {
		if k == key {
			return i
		}
	}
	return len(order)
}
