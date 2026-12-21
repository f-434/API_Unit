// Package tokenmeta 维护 Token 口径（家族/平台）的动态树，以及提示词库中
// 按口径手工维护的本地 Token 基准。
package tokenmeta

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"apiunit/internal/model"
	"apiunit/internal/modelfamily"
	"apiunit/internal/store"
)

// TaxonomyKey 是设置在 settings 表中的键名。
const TaxonomyKey = "token.families"

// MaxDepth 是口径树的层级上限：家族 → 平台 → 模型。
const MaxDepth = 3

// PlatformDepth 是平台所在层级；渠道只能标注到该层级，模型级由审计请求自动拼接。
const PlatformDepth = 2

// nodeKeyRe 限制路径节点只能使用小写字母、数字、点、下划线、短横线、冒号和 @。
// 允许点是因为模型 ID 常含版本号（如 gemini-2.5-pro）；
// 斜杠会与路径分隔符冲突，统一由 ModelKey 规范为短横线。
var nodeKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:@-]*$`)

// Node 是 Token 口径树的一个节点。
type Node struct {
	Key      string `json:"key"`
	Label    string `json:"label"`
	Children []Node `json:"children,omitempty"`
}

// Taxonomy 是口径树的根节点列表。
type Taxonomy []Node

// DefaultTaxonomy 返回内置的口径树。用户可在设置页动态增删。
func DefaultTaxonomy() Taxonomy {
	return Taxonomy{
		{Key: "gemini", Label: "Gemini", Children: []Node{
			{Key: "as", Label: "AI Studio"},
			{Key: "vt", Label: "Vertex AI"},
		}},
		{Key: "gpt", Label: "GPT", Children: []Node{
			{Key: "openai", Label: "OpenAI"},
			{Key: "az", Label: "Azure"},
		}},
		{Key: "claude", Label: "Claude", Children: []Node{
			{Key: "an", Label: "Anthropic"},
			{Key: "awsb", Label: "AWS Bedrock"},
		}},
	}
}

// Load 读取已保存的口径树；未配置或内容损坏时回退内置树。
func Load(st *store.Store) Taxonomy {
	if st == nil {
		return DefaultTaxonomy()
	}
	raw := strings.TrimSpace(st.GetSetting(TaxonomyKey, ""))
	if raw == "" {
		return DefaultTaxonomy()
	}
	var t Taxonomy
	if err := json.Unmarshal([]byte(raw), &t); err != nil || t.Validate() != nil {
		return DefaultTaxonomy()
	}
	return t
}

// Save 校验并保存口径树，首尾空白会被清理。
func Save(st *store.Store, t Taxonomy) error {
	taxonomyMu.Lock()
	defer taxonomyMu.Unlock()
	return saveLocked(st, t)
}

// saveLocked 在持有 taxonomyMu 时校验并保存口径树，避免与其他写入口互相覆盖。
func saveLocked(st *store.Store, t Taxonomy) error {
	t = normalizeTaxonomy(t)
	if err := t.Validate(); err != nil {
		return err
	}
	if err := t.ValidateDepth(); err != nil {
		return err
	}
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return st.SetSetting(TaxonomyKey, string(raw))
}

func normalizeTaxonomy(nodes []Node) Taxonomy {
	out := make(Taxonomy, len(nodes))
	for i, n := range nodes {
		out[i] = Node{Key: strings.TrimSpace(n.Key), Label: strings.TrimSpace(n.Label)}
		if len(n.Children) > 0 {
			out[i].Children = normalizeTaxonomy(n.Children)
		}
	}
	return out
}

// Validate 检查标识、名称是否合法，以及同级标识是否重复。
// 为兼容历史数据，读取时不限制层级；新增保存由 ValidateDepth 把关。
func (t Taxonomy) Validate() error {
	if len(t) == 0 {
		return fmt.Errorf("至少保留一个根节点")
	}
	count := 0
	var walk func(nodes []Node, prefix string) error
	walk = func(nodes []Node, prefix string) error {
		seen := map[string]bool{}
		for _, n := range nodes {
			count++
			if count > 500 {
				return fmt.Errorf("口径节点过多（上限 500）")
			}
			key := strings.TrimSpace(n.Key)
			if !nodeKeyRe.MatchString(key) {
				return fmt.Errorf("标识 %q 只能包含小写字母、数字、点、下划线、短横线、冒号和 @", n.Key)
			}
			if seen[key] {
				return fmt.Errorf("同级标识重复：%s%s", prefix, key)
			}
			seen[key] = true
			if strings.TrimSpace(n.Label) == "" {
				return fmt.Errorf("节点 %s 缺少名称", prefix+key)
			}
			if err := walk(n.Children, prefix+key+"/"); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(t, "")
}

// ValidateDepth 检查口径树不超过“家族 → 平台 → 模型”三级。
func (t Taxonomy) ValidateDepth() error {
	var walk func(nodes []Node, depth int) bool
	walk = func(nodes []Node, depth int) bool {
		if len(nodes) == 0 {
			return true
		}
		if depth > MaxDepth {
			return false
		}
		for _, n := range nodes {
			if !walk(n.Children, depth+1) {
				return false
			}
		}
		return true
	}
	if !walk(t, 1) {
		return fmt.Errorf("口径最多 %d 级：家族 → 平台 → 模型", MaxDepth)
	}
	return nil
}

// Paths 返回所有节点的完整路径，例如 gemini、gemini/vt。
func (t Taxonomy) Paths() []string {
	out := make([]string, 0, len(t))
	var walk func(nodes []Node, prefix string)
	walk = func(nodes []Node, prefix string) {
		for _, n := range nodes {
			p := n.Key
			if prefix != "" {
				p = prefix + "/" + n.Key
			}
			out = append(out, p)
			walk(n.Children, p)
		}
	}
	walk(t, "")
	return out
}

// HasPath 判断路径是否对应树中的真实节点。
func (t Taxonomy) HasPath(path string) bool {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" {
		return false
	}
	for _, p := range t.Paths() {
		if p == path {
			return true
		}
	}
	return false
}

// PathDepth 返回路径层级；空路径为 0。
func PathDepth(path string) int {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" {
		return 0
	}
	return len(strings.Split(path, "/"))
}

// ModelKey 把模型 ID 规范为口径路径的末级标识：
// 转小写、去掉 Gemini 的 models/ 前缀、把非法字符折叠成短横线。
// 审计请求与提示词基准都经同一规则，保证末级可以直接比对。
func ModelKey(modelName string) string {
	s := strings.ToLower(strings.TrimSpace(modelName))
	s = strings.TrimPrefix(s, "models/")
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '_' || r == '-' || r == ':' || r == '@'
		if ok {
			b.WriteRune(r)
			lastDash = r == '-'
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	for len(out) > 0 && !((out[0] >= 'a' && out[0] <= 'z') || (out[0] >= '0' && out[0] <= '9')) {
		out = out[1:]
	}
	return strings.Trim(out, "-")
}

// JoinModel 在平台级口径后拼接模型级，形成审计实际使用的末级路径。
// 只有两级（家族/平台）的口径才拼模型；家族级或空口径保持原样。
func JoinModel(familyPath, modelName string) string {
	family := strings.Trim(strings.TrimSpace(familyPath), "/")
	if family == "" {
		return ""
	}
	if PathDepth(family) != PlatformDepth {
		return family
	}
	key := ModelKey(modelName)
	if key == "" {
		return family
	}
	return family + "/" + key
}

// ResolveForModel 从模型级开始逐级向上匹配手工基准，使用内置家族根节点。
func ResolveForModel(p model.Prompt, familyPath, modelName string) (tokens int, matched string, ok bool) {
	return ResolveForModelWithTaxonomy(p, familyPath, modelName, nil)
}

// ResolveForModelWithTaxonomy 在 ResolveForModel 的基础上接收当前口径树，
// 兼容用户自定义的家族根节点。渠道口径具体到平台时按“模型 → 平台 → 家族”
// 回退；口径只到家族或未标注时，先按模型名匹配模型级基准（同一模型跨平台
// 取值一致才采用），再回退家族级。
func ResolveForModelWithTaxonomy(p model.Prompt, familyPath, modelName string, tax Taxonomy) (tokens int, matched string, ok bool) {
	caliber := strings.Trim(strings.TrimSpace(familyPath), "/")
	keys := modelKeys(modelName)
	if len(keys) == 0 || !OverridesActive(p) {
		return 0, "", false
	}
	// 平台级及以上口径：先按完整模型名/基础模型名精确匹配，再逐级回退。
	if PathDepth(caliber) >= PlatformDepth {
		full := JoinModel(caliber, modelName)
		for _, key := range keys {
			candidate := replaceModelLeaf(full, key)
			if candidate == "" {
				continue
			}
			if v := p.TokenOverrides[candidate]; v > 0 {
				return v, candidate, true
			}
		}
		return ResolveOverride(p, full)
	}
	var roots []string
	if caliber != "" {
		roots = familyCaliberRoots(caliber, modelName, tax)
	}
	if n, path, ok := modelLevelOverride(p, keys, roots); ok {
		return n, path, true
	}
	if n, path, ok := familyLevelOverride(p, caliber, modelName, tax); ok {
		return n, path, true
	}
	return 0, "", false
}

// modelKeys 返回请求模型可用于匹配基准的末级标识：完整规范名与基础模型名。
// 基础模型名会去掉命名空间/provider 前缀和渠道变体后缀（:free、Bedrock 的 :0）。
func modelKeys(modelName string) []string {
	key := ModelKey(modelName)
	if key == "" {
		return nil
	}
	base := ModelKey(modelfamily.VariantBase(modelName))
	if base == "" || base == key {
		return []string{key}
	}
	return []string{key, base}
}

// replaceModelLeaf 把路径末级替换为 key；路径不足以替换时返回空。
func replaceModelLeaf(path, key string) string {
	parts := strings.Split(path, "/")
	if len(parts) < 2 || key == "" {
		return ""
	}
	parts[len(parts)-1] = key
	return strings.Join(parts, "/")
}

// modelLevelOverride 查找模型级基准。roots 为空时允许跨平台匹配，但只有
// 同一模型在所有平台的取值一致才采用，避免在口径缺失时误选其他平台数值。
func modelLevelOverride(p model.Prompt, keys, roots []string) (int, string, bool) {
	value, path := 0, ""
	for candidate, v := range p.TokenOverrides {
		parts := strings.Split(candidate, "/")
		if len(parts) != MaxDepth {
			continue
		}
		if !containsKey(keys, parts[MaxDepth-1]) {
			continue
		}
		if !rootAllowed(parts[0], roots) {
			continue
		}
		if value == 0 {
			value, path = v, candidate
			continue
		}
		if v != value {
			return 0, "", false
		}
		if candidate < path {
			path = candidate
		}
	}
	return value, path, value > 0
}

func containsKey(keys []string, leaf string) bool {
	for _, key := range keys {
		if key == leaf {
			return true
		}
	}
	return false
}

func rootAllowed(root string, roots []string) bool {
	if len(roots) == 0 {
		return true
	}
	for _, r := range roots {
		if r == root {
			return true
		}
	}
	return false
}

// familyLevelOverride 在家族级回退：口径已到家族时取该家族可用根节点；
// 口径缺失时按模型名推断家族，优先使用当前口径树里的根节点。
func familyLevelOverride(p model.Prompt, root, modelName string, tax Taxonomy) (int, string, bool) {
	var candidates []string
	if root != "" {
		candidates = familyCaliberRoots(root, modelName, tax)
	} else {
		candidates = familyRoots(modelName, tax)
	}
	for _, family := range candidates {
		if v := p.TokenOverrides[family]; v > 0 {
			return v, family, true
		}
	}
	return 0, "", false
}

// familyCaliberRoots 返回家族级口径可用的根节点：口径本身、同一家族在
// 口径树中的别名，以及按模型名推断的家族根节点。模型家族与口径明显不一致
// 时只信任口径本身，避免误用其他家族的基准。
func familyCaliberRoots(caliber, modelName string, tax Taxonomy) []string {
	out := []string{caliber}
	if fam := FamilyForRoot(caliber); fam != "" {
		if modelFam := FamilyForModel(modelName); modelFam != "" && modelFam != fam {
			return out
		}
	}
	return uniqueStrings(append(out, familyRoots(modelName, tax)...))
}

func uniqueStrings(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// familyRoots 返回模型可能对应的家族根节点。当前口径树里的根节点优先，
// 再用内置别名兜底，避免别名并存或根节点改名后漏掉基准。
func familyRoots(modelName string, tax Taxonomy) []string {
	fam := FamilyForModel(modelName)
	if fam == "" {
		return nil
	}
	out := make([]string, 0, 4)
	seen := map[string]bool{}
	add := func(key string) {
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}
	for _, node := range tax {
		if FamilyForRoot(node.Key) == fam || FamilyForRoot(node.Label) == fam ||
			FamilyForModel(node.Label) == fam || familyOfLabel(node.Label) == fam {
			add(node.Key)
		}
	}
	for _, key := range defaultFamilyRoots(fam) {
		add(key)
	}
	return out
}

// defaultFamilyRoots 是内置口径树常见的家族根节点写法。
func defaultFamilyRoots(fam string) []string {
	switch fam {
	case "gemini":
		return []string{"gemini", "google"}
	case "openai":
		return []string{"gpt", "openai", "azure", "az"}
	case "claude":
		return []string{"claude", "anthropic"}
	default:
		return nil
	}
}

// FamilyForModel 按模型名推断家族，无法识别时返回空。
func FamilyForModel(name string) string {
	return modelfamily.Of(name)
}

// familyOfLabel 按名称中的关键词识别家族，兼容 "Google AI" 这类自定义根节点名称。
func familyOfLabel(label string) string {
	l := strings.ToLower(label)
	// 先匹配明确的模型家族关键词，最后才用 "google" 兜底，避免
	// “OpenAI via Google Vertex” 这类混合名称被误判为 Gemini。
	switch {
	case strings.Contains(l, "claude") || strings.Contains(l, "anthropic"):
		return "claude"
	case strings.Contains(l, "gemini") || strings.Contains(l, "learnlm"):
		return "gemini"
	case strings.Contains(l, "gpt") || strings.Contains(l, "openai") || strings.Contains(l, "azure"):
		return "openai"
	case strings.Contains(l, "google"):
		return "gemini"
	default:
		return ""
	}
}

// FamilyForRoot 把口径树的家族根节点归一到标准家族。
func FamilyForRoot(key string) string {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "gemini", "google":
		return "gemini"
	case "gpt", "openai", "azure", "az":
		return "openai"
	case "claude", "anthropic":
		return "claude"
	default:
		return ""
	}
}

// AcceptsPath 判断路径能否作为提示词基准的键：
// 命中口径树节点，或恰好是平台节点下的模型级路径（模型可由回填自动登记）。
func (t Taxonomy) AcceptsPath(path string) bool {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" {
		return false
	}
	if t.HasPath(path) {
		return true
	}
	parts := strings.Split(path, "/")
	if len(parts) != MaxDepth || !nodeKeyRe.MatchString(parts[len(parts)-1]) {
		return false
	}
	return t.HasPath(strings.Join(parts[:len(parts)-1], "/"))
}

// taxonomyMu 保护“读取-修改-写回”的口径树更新。
var taxonomyMu sync.Mutex

// EnsureModelPaths 把多个模型级路径一次性挂到口径树上，便于设置页直接维护。
// 只在父级平台存在时追加；路径非法或父级不存在时跳过。
func EnsureModelPaths(st *store.Store, paths []string) error {
	if st == nil || len(paths) == 0 {
		return nil
	}
	taxonomyMu.Lock()
	defer taxonomyMu.Unlock()
	tax := Load(st)
	changed := false
	for _, raw := range paths {
		path := strings.Trim(strings.TrimSpace(raw), "/")
		parts := strings.Split(path, "/")
		if len(parts) != MaxDepth || !nodeKeyRe.MatchString(parts[len(parts)-1]) {
			continue
		}
		if tax.HasPath(path) {
			continue
		}
		parent := strings.Join(parts[:len(parts)-1], "/")
		if !tax.HasPath(parent) {
			continue
		}
		tax = attachModelNode(tax, parts[0], parts[1], parts[2])
		changed = true
	}
	if !changed {
		return nil
	}
	return saveLocked(st, tax)
}

// EnsureModelPath 把单个模型级路径挂到口径树上。
func EnsureModelPath(st *store.Store, path string) error {
	return EnsureModelPaths(st, []string{path})
}

// attachModelNode 返回追加模型节点后的新树，不修改入参。
func attachModelNode(nodes []Node, family, platform, modelKey string) Taxonomy {
	out := make(Taxonomy, len(nodes))
	for i, n := range nodes {
		out[i] = n
		if n.Key != family {
			continue
		}
		children := make([]Node, len(n.Children))
		copy(children, n.Children)
		for j := range children {
			if children[j].Key != platform {
				continue
			}
			grand := append([]Node(nil), children[j].Children...)
			children[j].Children = append(grand, Node{Key: modelKey, Label: modelKey})
		}
		out[i].Children = children
	}
	return out
}

// NormalizeOverrides 丢弃非法或非正数的基准，并统一路径写法。
func NormalizeOverrides(in map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range in {
		path := strings.Trim(strings.TrimSpace(k), "/")
		if path == "" || v <= 0 {
			continue
		}
		out[path] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// OverridesActive 判断手工基准是否仍然适用于当前内容。
func OverridesActive(p model.Prompt) bool {
	return len(p.TokenOverrides) > 0 &&
		p.TokenOverridesHash != "" &&
		p.TokenOverridesHash == model.HashText(p.Content)
}

// ResolveOverride 按“完整路径 → 逐级父路径”的顺序匹配手工基准。
func ResolveOverride(p model.Prompt, familyPath string) (tokens int, matched string, ok bool) {
	if !OverridesActive(p) {
		return 0, "", false
	}
	parts := strings.Split(strings.Trim(strings.TrimSpace(familyPath), "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return 0, "", false
	}
	for i := len(parts); i >= 1; i-- {
		key := strings.Join(parts[:i], "/")
		if v := p.TokenOverrides[key]; v > 0 {
			return v, key, true
		}
	}
	return 0, "", false
}

// OverridesEqual 判断两份基准是否完全一致，用于识别用户是否主动重新校准。
func OverridesEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
