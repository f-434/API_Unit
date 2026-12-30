package authenticity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"apiunit/internal/model"
	"apiunit/internal/modules/modcommon"
	"apiunit/internal/netguard"
	"apiunit/internal/protocol"
)

const defaultAzureAPIVersion = "2024-10-21"

// defaultAzureResponsesAPIVersion 是 Azure OpenAI Responses API 的默认版本；
// 旧的 2024-10-21 仅支持 Chat Completions，用于 responses 端点会 404/400。
const defaultAzureResponsesAPIVersion = "2025-04-01-preview"

var rawClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 15 * time.Minute,
		ExpectContinueTimeout: time.Second,
	},
	CheckRedirect: netguard.GuardRedirect(netguard.CheckURL, false),
}

type httpResult struct {
	Status       int
	Header       http.Header
	Body         []byte
	RequestJSON  string
	ResponseJSON string
	LatencyMs    float64
	Endpoint     string
	Err          error

	// attemptID 标识一次真实发出的 HTTP 请求，用于把每次尝试完整记录到 items。
	attemptID int64
}

func (r httpResult) statusOK() bool { return r.Status >= 200 && r.Status < 300 }

func resolveProtocol(target model.TargetSecret, spec TargetSpec, modelName string) model.Protocol {
	return modcommon.ResolveProtocol(target.Protocol, spec.Protocol, modelName)
}

func isAzureEndpoint(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Host)
	return strings.Contains(host, "openai.azure.com") ||
		strings.Contains(host, "services.ai.azure.com") ||
		strings.Contains(host, "cognitiveservices.azure.com") ||
		strings.Contains(host, "azure-api.net")
}

// isVertexHostName 判断主机是否为 Google Vertex AI 原生端点。Vertex 的
// 区域端点形如 us-central1-aiplatform.googleapis.com，global 端点为
// aiplatform.googleapis.com，多区域端点形如 aiplatform.us.rep.googleapis.com。
func isVertexHostName(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	return strings.Contains(h, "aiplatform") && strings.HasSuffix(h, "googleapis.com")
}

// isVertexURL 判断完整 URL 是否指向 Vertex AI。
func isVertexURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return isVertexHostName(u.Hostname()) || isVertexPath(u.Path)
}

// isVertexPath 判断路径是否包含 Vertex 资源段
// /projects/{project}/locations/{location}/publishers/{publisher}。
// 这样通过自定义域名或反向代理访问 Vertex 时也能走 Vertex 路径与 Bearer 鉴权。
func isVertexPath(rawPath string) bool {
	parts := splitPath(rawPath)
	project, location := findVertexLocation(parts)
	if project == "" || location == "" {
		return false
	}
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "publishers" && parts[i+1] != "" && parts[i+1] != "models" {
			return true
		}
	}
	return false
}

// geminiEndpoint 按 AI Studio 或 Vertex AI 的原生路径构造 Gemini 端点。
// Vertex 目标需要把 Base URL 配到资源根路径，例如：
// https://us-central1-aiplatform.googleapis.com/v1/projects/{project}/locations/{location}/publishers/google
// 或者把完整模型资源路径写在模型名中；project/location 会从 Base URL 自动解析。
func geminiEndpoint(root, modelName string, stream bool) (string, error) {
	u, err := url.Parse(root)
	if err != nil {
		return "", err
	}
	rawName := strings.TrimSpace(modelName)
	modelID := strings.TrimPrefix(rawName, "models/")
	action := ":generateContent"
	if stream {
		action = ":streamGenerateContent?alt=sse"
	}
	if isVertexHostName(u.Hostname()) || isVertexPath(u.Path) {
		basePath, parsedModel, err := vertexResourcePath(u.Path, rawName)
		if err != nil {
			return "", err
		}
		if modelID == "" || strings.Contains(modelID, "/") {
			modelID = parsedModel
			if modelID == "" {
				modelID = findVertexModel(splitPath(rawName))
			}
		}
		if modelID == "" {
			return "", fmt.Errorf("Vertex 模型名不能为空")
		}
		if at := strings.IndexByte(modelID, ':'); at >= 0 {
			modelID = modelID[:at]
		}
		return u.Scheme + "://" + u.Host + basePath + "/models/" + url.PathEscape(modelID) + action, nil
	}
	return root + "/v1beta/models/" + url.PathEscape(modelID) + action, nil
}

// vertexResourcePath 从 Base URL 路径（或完整模型资源名）中提取 Vertex 的
// 版本、project、location 与 publisher，返回资源根路径和可选的模型 ID。
func vertexResourcePath(rawPath, modelName string) (string, string, error) {
	parts := splitPath(rawPath)
	version, idx := "", -1
	for i := 0; i+1 < len(parts); i++ {
		if (parts[i] == "v1" || parts[i] == "v1beta1") && parts[i+1] == "projects" {
			version, idx = parts[i], i
			break
		}
	}
	prefix := parts
	search := parts
	if idx >= 0 {
		prefix = parts[:idx]
		search = parts[idx:]
	} else {
		// 缺少版本段时，不能把 projects/... 资源段一并当作路径前缀，
		// 否则会在后面再次追加 v1/projects/... 导致路径重复。
		for i, part := range parts {
			if part == "projects" {
				prefix = parts[:i]
				search = parts[i:]
				break
			}
		}
		if len(search) > 0 && search[0] != "projects" {
			prefix = nil
		}
	}
	project, location := findVertexLocation(search)
	modelID := findVertexModel(search)
	// Base URL 只配到主机/版本时，允许模型名携带完整资源路径。
	if project == "" || location == "" {
		nameParts := splitPath(modelName)
		p2, l2 := findVertexLocation(nameParts)
		if p2 != "" && l2 != "" {
			project, location = p2, l2
			if modelID == "" {
				modelID = findVertexModel(nameParts)
			}
		}
	}
	if project == "" || location == "" {
		return "", "", fmt.Errorf("Vertex Base URL 缺少 project/location，请填写形如 https://{region}-aiplatform.googleapis.com/v1/projects/{project}/locations/{location}/publishers/google 的地址")
	}
	if version == "" {
		version = "v1"
	}
	publisher := "google"
	for i := 0; i+1 < len(search); i++ {
		if search[i] == "publishers" && search[i+1] != "" && search[i+1] != "models" {
			publisher = search[i+1]
			break
		}
	}
	base := append([]string{}, prefix...)
	base = append(base, version, "projects", project, "locations", location, "publishers", publisher)
	return "/" + strings.Join(base, "/"), modelID, nil
}

func splitPath(p string) []string {
	p = strings.TrimSpace(p)
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func findVertexLocation(parts []string) (string, string) {
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] != "projects" || parts[i+1] == "" {
			continue
		}
		project := parts[i+1]
		for j := i + 2; j+1 < len(parts); j++ {
			if parts[j] == "locations" && parts[j+1] != "" {
				return project, parts[j+1]
			}
		}
	}
	return "", ""
}

func findVertexModel(parts []string) string {
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] != "models" {
			continue
		}
		id := parts[i+1]
		if at := strings.IndexByte(id, ':'); at >= 0 {
			id = id[:at]
		}
		if id != "" {
			return id
		}
	}
	return ""
}

func resolveEndpoint(target model.TargetSecret, spec TargetSpec, protocolName model.Protocol, modelName, kind string) (string, error) {
	root, err := protocol.NormalizeBaseURL(target.BaseURL)
	if err != nil {
		return "", err
	}
	azure := isAzureEndpoint(root)
	apiVersion := strings.TrimSpace(spec.APIVersion)
	if apiVersion == "" {
		if azure && kind == "responses" {
			apiVersion = defaultAzureResponsesAPIVersion
		} else {
			apiVersion = defaultAzureAPIVersion
		}
	}
	escaped := url.PathEscape(modelName)
	switch protocolName {
	case model.ProtocolClaude:
		return root + "/v1/messages", nil
	case model.ProtocolGemini:
		return geminiEndpoint(root, modelName, false)
	default:
		if azure {
			prefix := strings.TrimSuffix(root, "/openai")
			if kind == "responses" {
				return prefix + "/openai/deployments/" + escaped + "/responses?api-version=" + url.QueryEscape(apiVersion), nil
			}
			return prefix + "/openai/deployments/" + escaped + "/chat/completions?api-version=" + url.QueryEscape(apiVersion), nil
		}
		if kind == "responses" {
			return root + "/v1/responses", nil
		}
		return root + "/v1/chat/completions", nil
	}
}

// resolveStreamEndpoint 构造各协议的流式端点。OpenAI / Azure 仍走 Chat
// Completions；Claude 走 Messages；Gemini 走 streamGenerateContent?alt=sse。
func resolveStreamEndpoint(target model.TargetSecret, spec TargetSpec, protocolName model.Protocol, modelName string) (string, error) {
	root, err := protocol.NormalizeBaseURL(target.BaseURL)
	if err != nil {
		return "", err
	}
	switch protocolName {
	case model.ProtocolClaude:
		return root + "/v1/messages", nil
	case model.ProtocolGemini:
		return geminiEndpoint(root, modelName, true)
	default:
		return resolveEndpoint(target, spec, protocolName, modelName, "chat")
	}
}

func authHeaders(target model.TargetSecret, spec TargetSpec, protocolName model.Protocol, endpoint string) map[string]string {
	key := strings.TrimSpace(target.APIKey)
	mode := strings.ToLower(strings.TrimSpace(spec.AuthMode))
	h := map[string]string{"Content-Type": "application/json"}
	azure := isAzureEndpoint(endpoint)
	switch protocolName {
	case model.ProtocolClaude:
		h["anthropic-version"] = "2023-06-01"
		if mode == "bearer" || looksLikeOAuth(key) {
			h["Authorization"] = bearerValue(key)
			h["anthropic-beta"] = "oauth-2025-04-20"
		} else {
			h["x-api-key"] = key
		}
	case model.ProtocolGemini:
		if mode == "bearer" || isVertexURL(endpoint) {
			h["Authorization"] = bearerValue(key)
		} else {
			h["x-goog-api-key"] = key
		}
	default:
		if azure && mode != "bearer" && !looksLikeJWT(key) {
			h["api-key"] = key
		} else {
			h["Authorization"] = bearerValue(key)
		}
	}
	return h
}

func bearerValue(key string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), "bearer ") {
		return key
	}
	return "Bearer " + key
}

func looksLikeJWT(key string) bool {
	return strings.HasPrefix(strings.TrimSpace(key), "eyJ")
}

func looksLikeOAuth(key string) bool {
	k := strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(k, "bearer ") || strings.HasPrefix(k, "sk-ant-oat")
}

func (r *modelRun) post(ctx context.Context, endpoint string, headers map[string]string, body any, timeout time.Duration) httpResult {
	return r.do(ctx, http.MethodPost, endpoint, headers, body, timeout)
}

func (r *modelRun) do(ctx context.Context, method, endpoint string, headers map[string]string, body any, timeout time.Duration) httpResult {
	out := httpResult{Endpoint: endpoint}
	// 请求会带上目标 API Key，禁止通过明文 HTTP 发往公网。
	if err := netguard.CheckURL(endpoint); err != nil {
		out.Err = err
		return out
	}
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			out.Err = err
			return out
		}
		out.RequestJSON = string(raw)
	}
	start := time.Now()
	actx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		actx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var reader io.Reader
	if raw != nil {
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(actx, method, endpoint, reader)
	if err != nil {
		out.Err = err
		return out
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "apiunit-authenticity/1.0")
	r.attemptSeq++
	out.attemptID = r.attemptSeq
	resp, err := rawClient.Do(req)
	out.LatencyMs = float64(time.Since(start).Microseconds()) / 1000.0
	if err != nil {
		out.Err = err
		r.pendingAttempts = append(r.pendingAttempts, out)
		return out
	}
	defer resp.Body.Close()
	out.Status = resp.StatusCode
	out.Header = resp.Header
	limit := r.cfg.Thresholds.MaxResponseBytes
	if limit <= 0 {
		limit = 8 << 20
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, limit))
	out.Body = data
	out.ResponseJSON = string(data)
	if readErr != nil && out.Err == nil {
		out.Err = readErr
	}
	r.pendingAttempts = append(r.pendingAttempts, out)
	return out
}

func (r *modelRun) postWithRetry(ctx context.Context, endpoint string, headers map[string]string, body any, timeout time.Duration) httpResult {
	attempts := r.cfg.Retry.MaxRetries + 1
	var last httpResult
	samplingRetried := false
	for i := 1; i <= attempts; i++ {
		last = r.post(ctx, endpoint, headers, body, timeout)
		if ctx.Err() != nil {
			return last
		}
		// 新模型可能已经移除 temperature/top_p/top_k。识别上游的显式拒绝后，
		// 从请求体里删掉对应字段并立即重试一次；不占用普通重试预算。
		if last.Err == nil && !samplingRetried {
			if removed := dropRejectedSamplingParams(body, last); len(removed) > 0 {
				samplingRetried = true
				i--
				continue
			}
		}
		if last.Err == nil {
			if (last.Status == http.StatusTooManyRequests && r.cfg.Retry.RetryOn429) ||
				(last.Status >= 500 && r.cfg.Retry.RetryOn5xx) ||
				(last.Status == 408 && r.cfg.Retry.RetryOn5xx) {
				// retry
			} else {
				return last
			}
		} else if !r.cfg.Retry.RetryOnNetwork {
			return last
		}
		if i == attempts {
			break
		}
		delay := time.Duration(r.cfg.Retry.BackoffMs) * time.Millisecond
		for k := 1; k < i; k++ {
			delay *= 2
			if delay > time.Duration(r.cfg.Retry.MaxBackoffMs)*time.Millisecond {
				delay = time.Duration(r.cfg.Retry.MaxBackoffMs) * time.Millisecond
				break
			}
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return last
		}
	}
	return last
}

// dropRejectedSamplingParams 识别“模型不接受某个采样参数”的 400/422，
// 并在请求体里删除对应字段。支持顶层字段与 Gemini 的 generationConfig。
func dropRejectedSamplingParams(body any, res httpResult) []string {
	rejected := protocol.RejectedSamplingParamsFromError(res.Status, errorMessage(res.Body))
	if len(rejected) == 0 {
		return nil
	}
	m, ok := body.(map[string]any)
	if !ok {
		return nil
	}
	return stripSamplingKeys(m, rejected)
}

func stripSamplingKeys(m map[string]any, params []string) []string {
	removed := map[string]bool{}
	strip := func(target map[string]any) {
		for key := range target {
			for _, param := range params {
				if samplingKeyMatches(key, param) {
					delete(target, key)
					removed[param] = true
				}
			}
		}
	}
	strip(m)
	for _, key := range []string{"generationConfig", "generation_config"} {
		if nested, ok := m[key].(map[string]any); ok {
			strip(nested)
		}
	}
	out := make([]string, 0, len(removed))
	for _, param := range params {
		if removed[param] {
			out = append(out, param)
		}
	}
	return out
}

func samplingKeyMatches(key, param string) bool {
	norm := strings.ToLower(key)
	norm = strings.ReplaceAll(norm, "_", "")
	norm = strings.ReplaceAll(norm, "-", "")
	switch param {
	case protocol.ParamTemperature:
		return norm == "temperature"
	case protocol.ParamTopP:
		return norm == "topp"
	case protocol.ParamTopK:
		return norm == "topk"
	}
	return false
}

// ---------- loose JSON helpers ----------

func decodeObject(raw []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		return m
	}
	return nil
}

func getString(m map[string]any, path ...string) string {
	v := getPath(m, path...)
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case float64:
		return fmt.Sprintf("%v", x)
	}
	return ""
}

func getFloat(m map[string]any, path ...string) float64 {
	v := getPath(m, path...)
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return 0
}

func getInt(m map[string]any, path ...string) int { return int(getFloat(m, path...)) }

func getBool(m map[string]any, path ...string) bool {
	switch v := getPath(m, path...).(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	}
	return false
}

func getMap(m map[string]any, path ...string) map[string]any {
	if v, ok := getPath(m, path...).(map[string]any); ok {
		return v
	}
	return nil
}

func getSlice(m map[string]any, path ...string) []any {
	if v, ok := getPath(m, path...).([]any); ok {
		return v
	}
	return nil
}

func getPath(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = obj[p]
	}
	return cur
}

func truncateText(s string, n int) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func jsonPretty(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

func containsFold(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}
