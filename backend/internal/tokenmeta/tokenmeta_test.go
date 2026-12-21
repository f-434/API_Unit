package tokenmeta

import (
	"testing"

	"apiunit/internal/model"
)

func TestDefaultTaxonomyContainsPlatforms(t *testing.T) {
	tax := DefaultTaxonomy()
	if err := tax.Validate(); err != nil {
		t.Fatalf("内置口径树不合法: %v", err)
	}
	for _, path := range []string{"gemini/as", "gemini/vt", "gpt/openai", "gpt/az", "claude/an", "claude/awsb"} {
		if !tax.HasPath(path) {
			t.Fatalf("缺少节点 %s", path)
		}
	}
	for _, path := range []string{"gemini/12", "gemini/3", "gemini/unknown"} {
		if tax.HasPath(path) {
			t.Fatalf("不应内置示例节点 %s", path)
		}
	}
}

func TestResolveOverrideMostSpecific(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content:            content,
		TokenOverrides:     map[string]int{"gemini": 30, "gemini/vt": 34, "gpt/openai": 20},
		TokenOverridesHash: model.HashText(content),
	}
	cases := []struct {
		path string
		want int
		key  string
		ok   bool
	}{
		{"gemini/vt", 34, "gemini/vt", true},
		{"gemini/as", 30, "gemini", true},
		{"gemini", 30, "gemini", true},
		{"gpt/openai", 20, "gpt/openai", true},
		{"gpt/az", 0, "", false},
		{"", 0, "", false},
	}
	for _, c := range cases {
		got, key, ok := ResolveOverride(p, c.path)
		if got != c.want || key != c.key || ok != c.ok {
			t.Fatalf("ResolveOverride(%q) = (%d,%q,%v), want (%d,%q,%v)", c.path, got, key, ok, c.want, c.key, c.ok)
		}
	}
}

func TestResolveOverrideInvalidatedByContentChange(t *testing.T) {
	p := model.Prompt{
		Content:            "旧内容",
		TokenOverrides:     map[string]int{"gemini": 30},
		TokenOverridesHash: model.HashText("旧内容"),
	}
	if _, _, ok := ResolveOverride(p, "gemini"); !ok {
		t.Fatal("内容未变时应命中基准")
	}
	p.Content = "新内容"
	if _, _, ok := ResolveOverride(p, "gemini"); ok {
		t.Fatal("内容变更后旧基准必须失效")
	}
}

func TestNormalizeOverrides(t *testing.T) {
	got := NormalizeOverrides(map[string]int{" /gemini/vt/ ": 12, "": 3, "gpt": 0, "claude": -1})
	if len(got) != 1 || got["gemini/vt"] != 12 {
		t.Fatalf("normalize = %+v", got)
	}
	if NormalizeOverrides(nil) != nil {
		t.Fatal("空映射应返回 nil")
	}
}

func TestModelKey(t *testing.T) {
	cases := map[string]string{
		"gemini-2.5-pro":          "gemini-2.5-pro",
		"models/gemini-2.5-flash": "gemini-2.5-flash",
		"Claude-3.5-Sonnet":       "claude-3.5-sonnet",
		"anthropic/claude-3.5":    "anthropic-claude-3.5",
		"gpt-4o:free":             "gpt-4o:free",
		"  Meta Llama 3.1  ":      "meta-llama-3.1",
		"@org/model":              "org-model",
		"":                        "",
	}
	for in, want := range cases {
		if got := ModelKey(in); got != want {
			t.Fatalf("ModelKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestJoinModelRequiresPlatform(t *testing.T) {
	if got := JoinModel("gemini/vt", "gemini-2.5-pro"); got != "gemini/vt/gemini-2.5-pro" {
		t.Fatalf("平台级应拼接模型: %q", got)
	}
	if got := JoinModel("gemini", "gemini-2.5-pro"); got != "gemini" {
		t.Fatalf("家族级不应拼接模型: %q", got)
	}
	if got := JoinModel("", "gemini-2.5-pro"); got != "" {
		t.Fatalf("空口径不应拼接模型: %q", got)
	}
	if got := JoinModel("gemini/vt", " "); got != "gemini/vt" {
		t.Fatalf("空模型应保持平台: %q", got)
	}
}

func TestResolveForModelFallsBackUp(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gemini": 30, "gemini/vt": 34, "gemini/vt/gemini-2.5-pro": 40,
		},
		TokenOverridesHash: model.HashText(content),
	}
	cases := []struct {
		model string
		want  int
		key   string
	}{
		{"gemini-2.5-pro", 40, "gemini/vt/gemini-2.5-pro"},
		{"gemini-2.5-flash", 34, "gemini/vt"},
		{"models/Gemini-2.5-Pro", 40, "gemini/vt/gemini-2.5-pro"},
	}
	for _, c := range cases {
		got, key, ok := ResolveForModel(p, "gemini/vt", c.model)
		if !ok || got != c.want || key != c.key {
			t.Fatalf("ResolveForModel(%q) = (%d,%q,%v), want (%d,%q)", c.model, got, key, ok, c.want, c.key)
		}
	}
}

// TestResolveForModelWithoutPlatform 验证渠道只标注家族或未标注口径时，
// 仍先按模型名匹配模型级基准，再回退家族级。
func TestResolveForModelWithoutPlatform(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gemini":                   30,
			"gemini/as/gemini-2.5-pro": 40,
			"gemini/vt/gemini-2.5-pro": 40,
			"gpt/az/gpt-5.5":           100,
		},
		TokenOverridesHash: model.HashText(content),
	}
	cases := []struct {
		caliber string
		model   string
		want    int
		key     string
		ok      bool
	}{
		{"gemini", "gemini-2.5-pro", 40, "gemini/as/gemini-2.5-pro", true},
		{"", "gemini-2.5-pro", 40, "gemini/as/gemini-2.5-pro", true},
		// 渠道变体后缀按基础模型名匹配已有基准。
		{"", "gpt-5.5:free", 100, "gpt/az/gpt-5.5", true},
		{"gemini", "gemini-2.5-pro:free", 40, "gemini/as/gemini-2.5-pro", true},
		{"gemini", "gemini-2.5-flash", 30, "gemini", true},
		{"", "gemini-2.5-flash", 30, "gemini", true},
		{"", "relay-alias", 0, "", false},
	}
	for _, c := range cases {
		got, key, ok := ResolveForModel(p, c.caliber, c.model)
		if got != c.want || key != c.key || ok != c.ok {
			t.Fatalf("ResolveForModel(%q,%q) = (%d,%q,%v), want (%d,%q,%v)",
				c.caliber, c.model, got, key, ok, c.want, c.key, c.ok)
		}
	}
}

// TestResolveForModelFamilyCaliberUsesAliasRoots 验证口径树根节点改名后，
// 仍保留旧家族口径的渠道可以使用同一家族的别名根节点基准。
func TestResolveForModelFamilyCaliberUsesAliasRoots(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"google":                   30,
			"google/as/gemini-2.5-pro": 40,
		},
		TokenOverridesHash: model.HashText(content),
	}
	if got, key, ok := ResolveForModel(p, "gemini", "gemini-2.5-pro"); !ok || got != 40 || key != "google/as/gemini-2.5-pro" {
		t.Fatalf("旧 gemini 口径应命中别名根下的模型基准 40，实际 (%d,%q,%v)", got, key, ok)
	}
	if got, key, ok := ResolveForModel(p, "gemini", "gemini-2.5-flash"); !ok || got != 30 || key != "google" {
		t.Fatalf("旧 gemini 口径应回退到别名家族基准 30，实际 (%d,%q,%v)", got, key, ok)
	}
}

// TestResolveForModelPlatformVariantSuffix 验证平台级口径下，带渠道变体后缀
// 的模型也能命中精确路径或基础模型名基准，而不是直接回退平台值。
func TestResolveForModelPlatformVariantSuffix(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gpt/az":                   900,
			"gpt/az/gpt-4o":            1000,
			"gpt/az/gpt-4o:free":       1100,
			"gemini/vt":                700,
			"gemini/vt/gemini-2.5-pro": 750,
		},
		TokenOverridesHash: model.HashText(content),
	}
	if got, key, ok := ResolveForModel(p, "gpt/az", "gpt-4o:free"); !ok || got != 1100 || key != "gpt/az/gpt-4o:free" {
		t.Fatalf("平台口径应优先命中精确变体路径 1100，实际 (%d,%q,%v)", got, key, ok)
	}
	if got, key, ok := ResolveForModel(p, "gemini/vt", "gemini-2.5-pro:free"); !ok || got != 750 || key != "gemini/vt/gemini-2.5-pro" {
		t.Fatalf("平台口径应按基础模型名命中 750，实际 (%d,%q,%v)", got, key, ok)
	}
}

// TestResolveForModelNamespacedModel 验证带命名空间的模型名（如 openai/gpt-4o）
// 仍能匹配按基础模型名维护的基准。
func TestResolveForModelNamespacedModel(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content:            content,
		TokenOverrides:     map[string]int{"gpt/az/gpt-4o": 100},
		TokenOverridesHash: model.HashText(content),
	}
	for _, caliber := range []string{"", "gpt/az"} {
		if got, _, ok := ResolveForModel(p, caliber, "openai/gpt-4o"); !ok || got != 100 {
			t.Fatalf("命名空间模型（口径 %q）应命中 100，实际 (%d,%v)", caliber, got, ok)
		}
	}
}

// TestResolveForModelProviderAndFTSuffixes 验证 provider:model 前缀与多段
// ft: 后缀都能归一到基础模型名。
func TestResolveForModelProviderAndFTSuffixes(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gpt/az/gpt-4":  120,
			"gpt/az/gpt-4o": 100,
		},
		TokenOverridesHash: model.HashText(content),
	}
	if got, _, ok := ResolveForModel(p, "gpt/az", "openai:gpt-4"); !ok || got != 120 {
		t.Fatalf("provider:model 应命中 gpt-4 的 120，实际 (%d,%v)", got, ok)
	}
	if got, _, ok := ResolveForModel(p, "", "ft:gpt-4o:org:id"); !ok || got != 100 {
		t.Fatalf("多段 ft: 后缀应命中 gpt-4o 的 100，实际 (%d,%v)", got, ok)
	}
}

// TestResolveForModelPlatformStaysInCaliber 验证平台级口径只在该平台内回退，
// 不会混用其他平台的模型基准。
func TestResolveForModelPlatformStaysInCaliber(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gemini":                   30,
			"gemini/vt":                34,
			"gemini/as/gemini-2.5-pro": 40,
			"gemini/vt/gemini-2.5-pro": 41,
		},
		TokenOverridesHash: model.HashText(content),
	}
	cases := []struct {
		caliber string
		model   string
		want    int
		key     string
	}{
		{"gemini/vt", "gemini-2.5-pro", 41, "gemini/vt/gemini-2.5-pro"},
		{"gemini/as", "gemini-2.5-pro", 40, "gemini/as/gemini-2.5-pro"},
		{"gemini/vt", "gemini-2.5-flash", 34, "gemini/vt"},
		{"gemini/as", "gemini-2.5-flash", 30, "gemini"},
	}
	for _, c := range cases {
		got, key, ok := ResolveForModel(p, c.caliber, c.model)
		if !ok || got != c.want || key != c.key {
			t.Fatalf("ResolveForModel(%q,%q) = (%d,%q,%v), want (%d,%q)",
				c.caliber, c.model, got, key, ok, c.want, c.key)
		}
	}
}

// TestResolveForModelAmbiguousModelValue 验证同一模型跨平台取值不一致时不猜测，
// 回退到家族级基准。
func TestResolveForModelAmbiguousModelValue(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gemini":                   30,
			"gemini/as/gemini-2.5-pro": 40,
			"gemini/vt/gemini-2.5-pro": 41,
		},
		TokenOverridesHash: model.HashText(content),
	}
	for _, caliber := range []string{"", "gemini"} {
		got, key, ok := ResolveForModel(p, caliber, "gemini-2.5-pro")
		if !ok || got != 30 || key != "gemini" {
			t.Fatalf("ResolveForModel(%q) = (%d,%q,%v), want (30,gemini,true)", caliber, got, key, ok)
		}
	}
}

// TestResolveForModelFamilyAlias 验证未标注口径时能识别常见家族别名根节点。
func TestResolveForModelFamilyAlias(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content:            content,
		TokenOverrides:     map[string]int{"google": 31, "openai": 22, "anthropic": 13},
		TokenOverridesHash: model.HashText(content),
	}
	cases := map[string]struct {
		want int
		key  string
	}{
		"gemini-2.5-pro":      {31, "google"},
		"gemini-2.5-pro:free": {31, "google"},
		"gpt-5.5":             {22, "openai"},
		"claude-sonnet-5-5":   {13, "anthropic"},
		"anthropic.claude-3-5-sonnet-20240620-v1:0": {13, "anthropic"},
	}
	for modelName, c := range cases {
		got, key, ok := ResolveForModel(p, "", modelName)
		if !ok || got != c.want || key != c.key {
			t.Fatalf("ResolveForModel(%q) = (%d,%q,%v), want (%d,%q,true)", modelName, got, key, ok, c.want, c.key)
		}
	}
}

// TestResolveForModelUsesCustomTaxonomyRoot 验证口径树根节点改名后，
// 未标注口径的目标仍能按模型名找到对应的家族级基准。
func TestResolveForModelUsesCustomTaxonomyRoot(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content:            content,
		TokenOverrides:     map[string]int{"my-gemini": 44, "my-gpt": 23},
		TokenOverridesHash: model.HashText(content),
	}
	tax := Taxonomy{
		{Key: "my-gemini", Label: "Gemini"},
		{Key: "my-gpt", Label: "GPT"},
	}
	if got, key, ok := ResolveForModelWithTaxonomy(p, "", "gemini-2.5-pro", tax); !ok || got != 44 || key != "my-gemini" {
		t.Fatalf("自定义 Gemini 根节点应命中 44，实际 (%d,%q,%v)", got, key, ok)
	}
	if got, key, ok := ResolveForModelWithTaxonomy(p, "", "gpt-5.5", tax); !ok || got != 23 || key != "my-gpt" {
		t.Fatalf("自定义 GPT 根节点应命中 23，实际 (%d,%q,%v)", got, key, ok)
	}

	// 根节点标识不含家族关键词，只能靠名称识别。
	alias := model.Prompt{
		Content:            content,
		TokenOverrides:     map[string]int{"gai": 30},
		TokenOverridesHash: model.HashText(content),
	}
	if got, key, ok := ResolveForModelWithTaxonomy(alias, "", "gemini-2.5-flash",
		Taxonomy{{Key: "gai", Label: "Google AI"}}); !ok || got != 30 || key != "gai" {
		t.Fatalf("名称含 Google 的自定义根节点应命中 30，实际 (%d,%q,%v)", got, key, ok)
	}

	// 同时包含 OpenAI 与 Google 的名称应优先识别为 OpenAI。
	mixed := model.Prompt{
		Content:            content,
		TokenOverrides:     map[string]int{"relay": 22},
		TokenOverridesHash: model.HashText(content),
	}
	if got, key, ok := ResolveForModelWithTaxonomy(mixed, "", "gpt-4o",
		Taxonomy{{Key: "relay", Label: "OpenAI via Google Vertex"}}); !ok || got != 22 || key != "relay" {
		t.Fatalf("混合名称应识别为 OpenAI 并命中 22，实际 (%d,%q,%v)", got, key, ok)
	}
}

// TestResolveForModelPrefersCanonicalFamilyRoot 验证别名根节点并存时优先使用
// 内置口径树的常见根节点，而不是按字母序随机选中。
func TestResolveForModelPrefersCanonicalFamilyRoot(t *testing.T) {
	content := "审计提示词"
	p := model.Prompt{
		Content: content,
		TokenOverrides: map[string]int{
			"gemini": 30, "google": 32,
			"gpt": 22, "az": 26,
		},
		TokenOverridesHash: model.HashText(content),
	}
	if got, key, ok := ResolveForModel(p, "", "gemini-2.5-flash"); !ok || got != 30 || key != "gemini" {
		t.Fatalf("Gemini 别名冲突应优先 gemini，实际 (%d,%q,%v)", got, key, ok)
	}
	if got, key, ok := ResolveForModel(p, "", "gpt-5.5"); !ok || got != 22 || key != "gpt" {
		t.Fatalf("OpenAI 别名冲突应优先 gpt，实际 (%d,%q,%v)", got, key, ok)
	}
}

func TestAcceptsPathModelLevel(t *testing.T) {
	tax := DefaultTaxonomy()
	if !tax.AcceptsPath("gemini/vt") {
		t.Fatal("平台路径应被接受")
	}
	if !tax.AcceptsPath("gemini/vt/gemini-2.5-pro") {
		t.Fatal("平台下的模型路径应被接受")
	}
	if tax.AcceptsPath("gemini/vt/gemini-2.5-pro/extra") {
		t.Fatal("超过三级的路径应被拒绝")
	}
	if tax.AcceptsPath("gemini/unknown") {
		t.Fatal("父级不存在时应拒绝")
	}
}

func TestTaxonomyValidateMaxDepth(t *testing.T) {
	tax := Taxonomy{{Key: "a", Label: "A", Children: []Node{
		{Key: "b", Label: "B", Children: []Node{
			{Key: "c", Label: "C", Children: []Node{{Key: "d", Label: "D"}}},
		}},
	}}}
	if err := tax.ValidateDepth(); err == nil {
		t.Fatal("超过三级应校验失败")
	}
	// 历史数据仍可读取，避免超过三级的旧树被整体回退。
	if err := tax.Validate(); err != nil {
		t.Fatalf("读取旧树不应因层级失败: %v", err)
	}
}

func TestAttachModelNode(t *testing.T) {
	tax := DefaultTaxonomy()
	next := attachModelNode(tax, "gemini", "vt", "gemini-2.5-pro")
	if !next.HasPath("gemini/vt/gemini-2.5-pro") {
		t.Fatal("模型节点未挂载")
	}
	if tax.HasPath("gemini/vt/gemini-2.5-pro") {
		t.Fatal("不应修改原树")
	}
}

func TestTaxonomyValidateRejectsDuplicates(t *testing.T) {
	tax := Taxonomy{
		{Key: "gemini", Label: "Gemini", Children: []Node{
			{Key: "as", Label: "A"}, {Key: "as", Label: "B"},
		}},
	}
	if err := tax.Validate(); err == nil {
		t.Fatal("同级重复键应校验失败")
	}
	if err := (Taxonomy{{Key: "Bad Key", Label: "x"}}).Validate(); err == nil {
		t.Fatal("非法键应校验失败")
	}
}
