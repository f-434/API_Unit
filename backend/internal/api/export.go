package api

import (
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"apiunit/internal/model"
	"apiunit/internal/modules/authenticity"
	"apiunit/internal/modules/cachehit"
	"apiunit/internal/modules/claudesignature"
	"apiunit/internal/modules/imagedetection"
	"apiunit/internal/modules/injection"
	"apiunit/internal/modules/tokenaudit"
	"apiunit/internal/requestdiff"
)

type stressExport struct {
	Agg     model.Aggregate        `json:"aggregate"`
	Models  []model.ModelAggregate `json:"models"`
	Planned int64                  `json:"planned"`
}

type exportData struct {
	Run             model.Run
	Headline        model.RunSummary
	Created         string
	Started         string
	Finished        string
	Duration        string
	ConfigJSON      string
	Items           []model.Item
	IntelScenes     []intelSceneExport
	Stress          *stressExport
	Audit           *tokenaudit.Report
	RequestDiff     *requestdiff.Report
	Injection       *injection.Report
	Authenticity    *authenticity.Report
	ImageDetection  *imagedetection.Report
	CacheHit        *cachehit.Report
	ClaudeSignature *claudesignature.Report
}

// intelSceneExport 是导出报告里的一个智力测试场景。HTML 是已清洗、可
// 直接放进沙箱 iframe 的完整页面；SVG 是从中提取出的独立图形。
type intelSceneExport struct {
	TargetName string  `json:"targetName"`
	Model      string  `json:"model"`
	Repetition int     `json:"repetition,omitempty"`
	Mode       string  `json:"mode,omitempty"`
	Index      int     `json:"index"`
	Total      int     `json:"total,omitempty"`
	Subject    string  `json:"subject"`
	Prompt     string  `json:"prompt"`
	StartedAt  string  `json:"startedAt"`
	LatencyMs  float64 `json:"latencyMs"`
	Bytes      int     `json:"bytes,omitempty"`
	Complete   bool    `json:"complete"`
	Error      string  `json:"error,omitempty"`
	HTML       string  `json:"html,omitempty"`
	SVG        string  `json:"svg,omitempty"`
	FileName   string  `json:"fileName"`
	TaskID     string  `json:"taskId,omitempty"`
	Expected   string  `json:"expected,omitempty"`
	Answer     string  `json:"answer,omitempty"`
	Correct    bool    `json:"correct,omitempty"`
	Output     string  `json:"output,omitempty"`
}

// JSON/HTML 导出会一次性载入明细，分别限制正文与元数据（含智力场景 HTML）
// 的总量；CSV 走流式导出，不受该限制。
var (
	maxExportBodyBytes int64 = 64 << 20
	maxExportMetaBytes int64 = 128 << 20
)

var (
	intelSVGRe        = regexp.MustCompile(`(?is)<svg\b.*?</svg>`)
	intelStyleRe      = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style>`)
	intelSVGOpenRe    = regexp.MustCompile(`(?is)<svg\b[^>]*>`)
	intelUnsafeFileRe = regexp.MustCompile(`[\\/:*?"<>|\s]+`)
)

func buildIntelScenes(items []model.Item) []intelSceneExport {
	out := make([]intelSceneExport, 0)
	for _, it := range items {
		if it.Category != "intelligence" && !metaBool(it.Meta, "intelligence") {
			continue
		}
		html := metaString(it.Meta, "intelHtml")
		subject := metaString(it.Meta, "intelSubject")
		index := metaInt(it.Meta, "intelIndex")
		if subject == "" {
			subject = fmt.Sprintf("场景 %d", index)
		}
		// 旧数据没有 intelMode，按 SVG 场景导出。
		mode := metaString(it.Meta, "intelMode")
		if mode == "" {
			mode = "svg"
		}
		prompt := metaString(it.Meta, "intelPrompt")
		if prompt == "" {
			prompt = subject
		}
		started := it.StartedAt
		if v := metaInt64(it.Meta, "intelStartedAt"); v > 0 {
			started = v
		}
		errMsg := metaString(it.Meta, "intelError")
		if errMsg == "" && !it.OK && mode != "math" {
			errMsg = it.ErrorMessage
		}
		output := it.OutputPreview
		if output == "" {
			output = errMsg
		}
		out = append(out, intelSceneExport{
			TargetName: it.TargetName,
			Model:      it.Model,
			Repetition: it.Repetition,
			Mode:       mode,
			Index:      index,
			Total:      metaInt(it.Meta, "intelTotal"),
			Subject:    subject,
			Prompt:     prompt,
			StartedAt:  formatMs(started),
			LatencyMs:  it.LatencyMs,
			Bytes:      metaInt(it.Meta, "intelBytes"),
			Complete:   metaBool(it.Meta, "intelComplete"),
			Error:      errMsg,
			HTML:       html,
			SVG:        extractIntelSVG(html),
			FileName:   intelFileName(it.Model, index, subject),
			TaskID:     metaString(it.Meta, "intelTaskId"),
			Expected:   metaNumberString(it.Meta, "intelExpected"),
			Answer:     metaNumberString(it.Meta, "intelAnswer"),
			Correct:    metaBool(it.Meta, "intelCorrect"),
			Output:     output,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Model != out[j].Model {
			return out[i].Model < out[j].Model
		}
		if out[i].Repetition != out[j].Repetition {
			return out[i].Repetition < out[j].Repetition
		}
		return out[i].Index < out[j].Index
	})
	return out
}

// extractIntelSVG 提取 <svg>，并把页面中位于 SVG 之前的 <style> 合并进
// 图形，保证下载后的独立 SVG 仍能播放 CSS 动画。
func extractIntelSVG(html string) string {
	loc := intelSVGRe.FindStringIndex(html)
	if loc == nil {
		return ""
	}
	svg := html[loc[0]:loc[1]]
	var styles []string
	for _, m := range intelStyleRe.FindAllStringSubmatch(html[:loc[0]], -1) {
		if len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			styles = append(styles, m[1])
		}
	}
	if len(styles) > 0 {
		if open := intelSVGOpenRe.FindStringIndex(svg); open != nil {
			svg = svg[:open[1]] + "<style>" + strings.Join(styles, "\n") + "</style>" + svg[open[1]:]
		}
	}
	return svg
}

func intelFileName(modelName string, index int, subject string) string {
	base := fmt.Sprintf("intel-%s-s%d-%s", modelName, index, subject)
	base = strings.Trim(intelUnsafeFileRe.ReplaceAllString(base, "-"), "-")
	runes := []rune(base)
	if len(runes) > 80 {
		base = string(runes[:80])
	}
	if base == "" {
		base = "intel"
	}
	return base
}

// contentDisposition 同时给出 ASCII 回退名和 RFC 5987 的 UTF-8 名，
// 避免中文文件名在部分浏览器里变成乱码。
func contentDisposition(filename string) string {
	ascii := strings.Map(func(r rune) rune {
		if r < 128 {
			return r
		}
		return '_'
	}, filename)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(filename))
}

func metaString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func metaBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, _ := m[key].(bool)
	return v
}

func metaInt(m map[string]any, key string) int {
	return int(metaInt64(m, key))
}

func metaInt64(m map[string]any, key string) int64 {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case int64:
		return v
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	return 0
}

func metaNumberString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if _, ok := m[key]; !ok {
		return ""
	}
	return strconv.FormatInt(metaInt64(m, key), 10)
}

func metaBoolString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if _, ok := m[key]; !ok {
		return ""
	}
	return strconv.FormatBool(metaBool(m, key))
}

func (s *Server) handleRunExport(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	view, err := s.loadRunView(id)
	if err != nil {
		apiError(w, http.StatusNotFound, "测试不存在")
		return
	}
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "" {
		format = "json"
	}
	switch format {
	case "json":
		s.exportJSON(w, r, view)
	case "html":
		s.exportHTML(w, view)
	case "csv":
		s.exportCSV(w, id)
	default:
		apiError(w, http.StatusBadRequest, "不支持的导出格式")
	}
}

func (s *Server) exportJSON(w http.ResponseWriter, r *http.Request, view *model.RunView) {
	payload := map[string]any{
		"run":        view.Run,
		"summary":    view.Summary,
		"config":     view.Config,
		"exportedAt": model.NowMs(),
	}
	// 智力测试报告包含每个场景的提示词、时间与可下载的 HTML/SVG，
	// 不要求用户额外勾选“含明细”。
	if view.Run.Kind == model.KindAuthenticity {
		// 智力场景只需要元数据，单独限制 meta 体积；详情正文不参与该导出。
		n, err := s.store.ItemsMetaBytes(view.Run.ID)
		if err != nil {
			apiError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if n > maxExportMetaBytes {
			apiError(w, http.StatusRequestEntityTooLarge, "智力场景数据过大，无法一次性导出")
			return
		}
		// 使用轻量读取避免把请求/响应正文一并载入。
		if items, err := s.store.ListItemsAll(view.Run.ID, 50000, true); err == nil {
			if scenes := buildIntelScenes(items); len(scenes) > 0 {
				payload["intelligence"] = scenes
			}
		}
	}
	if r.URL.Query().Get("items") == "1" {
		bodyBytes, err := s.store.ItemsPayloadBytes(view.Run.ID)
		if err != nil {
			apiError(w, http.StatusInternalServerError, err.Error())
			return
		}
		metaBytes, err := s.store.ItemsMetaBytes(view.Run.ID)
		if err != nil {
			apiError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if bodyBytes > maxExportBodyBytes || metaBytes > maxExportMetaBytes {
			apiError(w, http.StatusRequestEntityTooLarge, "明细正文过大，请使用 CSV 导出")
			return
		}
		items, err := s.store.ListItemsAll(view.Run.ID, 50000, false)
		if err != nil {
			apiError(w, http.StatusInternalServerError, err.Error())
			return
		}
		details := make([]model.ItemDetail, len(items))
		for i, it := range items {
			details[i] = it.Detail()
		}
		payload["items"] = details
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="apiunit-%s.json"`, view.Run.ID))
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}

func (s *Server) exportCSV(w http.ResponseWriter, id string) {
	if run, err := s.store.GetRun(id); err == nil && run.Kind == model.KindClaudeSignature {
		s.exportSignatureCSV(w, id, run)
		return
	}
	if run, err := s.store.GetRun(id); err == nil && run.Kind == model.KindCacheHit {
		s.exportCacheHitCSV(w, id, run)
		return
	}
	// 先确认可以读取明细再写响应头；流式阶段若数据库失败已无法改状态码，
	// 只能记录日志并结束，避免一开始就返回 200 + 空 CSV。
	if _, err := s.store.CountItems(id); err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="apiunit-%s-items.csv"`, id))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // Excel 需要 UTF-8 BOM
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"id", "index", "repetition", "model", "response_model", "target", "case", "category", "verdict", "checks", "ok", "status", "finish_reason",
		"latency_ms", "ttft_ms", "tpot_ms", "prompt_tokens", "completion_tokens",
		"total_tokens", "cost", "error_type", "error_message", "request_id", "started_at",
		"output_text", "request_json", "response_json",
		"intel_subject", "intel_prompt", "intel_index", "intel_total", "intel_bytes", "intel_complete", "intel_error",
		"intel_mode", "intel_task_id", "intel_expected", "intel_answer", "intel_correct",
	})
	err := s.store.StreamItemsAll(id, false, func(it model.Item) error {
		checksJSON, _ := json.Marshal(it.Checks)
		intelError := metaString(it.Meta, "intelError")
		if intelError == "" && it.Category == "intelligence" && !it.OK {
			intelError = it.ErrorMessage
		}
		return cw.Write([]string{
			strconv.FormatInt(it.ID, 10), strconv.Itoa(it.Index), strconv.Itoa(it.Repetition), it.Model, it.ResponseModelName(), it.TargetName, it.CaseName, it.Category, it.Verdict, string(checksJSON),
			strconv.FormatBool(it.OK), strconv.Itoa(it.Status), it.FinishReason,
			fmt.Sprintf("%.2f", it.LatencyMs), fmt.Sprintf("%.2f", it.TTFTMs), fmt.Sprintf("%.2f", it.TPOTMs),
			strconv.Itoa(it.PromptTokens), strconv.Itoa(it.CompletionTokens), strconv.Itoa(it.TotalTokens),
			fmt.Sprintf("%.6f", it.Cost), it.ErrorType, it.ErrorMessage, it.RequestID,
			time.UnixMilli(it.StartedAt).Format(time.RFC3339),
			it.OutputText, it.RequestJSON, it.ResponseJSON,
			metaString(it.Meta, "intelSubject"), metaString(it.Meta, "intelPrompt"),
			metaNumberString(it.Meta, "intelIndex"), metaNumberString(it.Meta, "intelTotal"),
			metaNumberString(it.Meta, "intelBytes"), metaBoolString(it.Meta, "intelComplete"), intelError,
			metaString(it.Meta, "intelMode"), metaString(it.Meta, "intelTaskId"),
			metaNumberString(it.Meta, "intelExpected"), metaNumberString(it.Meta, "intelAnswer"),
			metaBoolString(it.Meta, "intelCorrect"),
		})
	})
	cw.Flush()
	if err == nil {
		err = cw.Error()
	}
	if err != nil {
		log.Printf("export csv %s: %v", id, err)
	}
}

// exportSignatureCSV 输出签名核验专用列；通用 items CSV 不含解析树等模块字段。
func (s *Server) exportSignatureCSV(w http.ResponseWriter, id string, run *model.Run) {
	var summary model.RunSummary
	if run.Summary != "" {
		_ = json.Unmarshal([]byte(run.Summary), &summary)
	}
	var report claudesignature.Report
	if summary.Data != nil {
		if raw, err := json.Marshal(summary.Data); err == nil {
			_ = json.Unmarshal(raw, &report)
		}
	}
	claudesignature.BackfillTimestamps(&report)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="apiunit-%s-signatures.csv"`, id))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // Excel 需要 UTF-8 BOM
	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{
		"global_index", "request_id", "response_id", "target", "model", "response_model",
		"http_status", "latency_ms", "verdict", "attempts", "stop_reason",
		"signatures", "parsed", "layout", "embedded_model", "embedded_block_type", "uuid",
		"request_time", "timestamp_present", "timestamp_status", "timestamp_delta_ms",
		"signed_at_utc8", "signature_chars", "proto_bytes", "total_fields", "duplicate",
		"input_tokens", "output_tokens", "cost", "error", "parse_error", "warnings",
	})
	for _, r := range report.Requests {
		layouts := make([]string, 0, len(r.Signatures))
		models := make([]string, 0, len(r.Signatures))
		blocks := make([]string, 0, len(r.Signatures))
		uuids := make([]string, 0, len(r.Signatures))
		signed := make([]string, 0, len(r.Signatures))
		warnings := make([]string, 0)
		var chars, bytes, fields, parsed int
		parseErrs := make([]string, 0)
		for _, sig := range r.Signatures {
			if sig.Opaque {
				layouts = append(layouts, "opaque")
			}
			if sig.ParseError != "" {
				parseErrs = append(parseErrs, sig.ParseError)
				continue
			}
			parsed++
			layouts = append(layouts, sig.Layout)
			models = append(models, sig.Model)
			blocks = append(blocks, sig.EmbeddedBlockType)
			uuids = append(uuids, sig.UUID)
			signed = append(signed, sig.SignedAtUTC8)
			warnings = append(warnings, sig.Warnings...)
			chars += sig.SignatureChars
			bytes += sig.ProtoBytes
			fields += sig.TotalFields
		}
		_ = cw.Write([]string{
			strconv.Itoa(r.GlobalIndex), r.RequestID, r.ResponseID, r.TargetName, r.Model, r.ResponseModel,
			strconv.Itoa(r.HTTPStatus), fmt.Sprintf("%.2f", r.LatencyMs), r.Verdict, strconv.Itoa(r.Attempts), r.StopReason,
			strconv.Itoa(len(r.Signatures)), strconv.Itoa(parsed),
			joinNonEmpty(layouts), joinNonEmpty(models), joinNonEmpty(blocks), joinNonEmpty(uuids),
			time.UnixMilli(r.RequestTime).Format(time.RFC3339), strconv.FormatBool(r.TimestampPresent), r.TimestampStatus,
			strconv.FormatInt(r.TimestampDeltaMs, 10),
			joinNonEmpty(signed), strconv.Itoa(chars), strconv.Itoa(bytes), strconv.Itoa(fields), strconv.FormatBool(r.Duplicate),
			strconv.Itoa(r.Usage.InputTokens), strconv.Itoa(r.Usage.OutputTokens), fmt.Sprintf("%.6f", r.Cost),
			r.Error, strings.Join(parseErrs, "；"), strings.Join(warnings, "；"),
		})
	}
}

// exportCacheHitCSV 输出缓存命中专用列；通用 items CSV 不含 Region、命中状态与缓存占比。
func (s *Server) exportCacheHitCSV(w http.ResponseWriter, id string, run *model.Run) {
	var summary model.RunSummary
	if run.Summary != "" {
		_ = json.Unmarshal([]byte(run.Summary), &summary)
	}
	var report cachehit.Report
	if summary.Data != nil {
		if raw, err := json.Marshal(summary.Data); err == nil {
			_ = json.Unmarshal(raw, &report)
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="apiunit-%s-cache-hit.csv"`, id))
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF}) // Excel 需要 UTF-8 BOM
	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{
		"index", "request_time", "target", "model", "warmup", "status", "http_status",
		"prompt_tokens", "cached_tokens", "cache_write_tokens", "cache_ratio",
		"reasoning_tokens", "empty_200", "zero_thinking", "flags",
		"latency_ms", "region", "region_header", "request_id", "cost", "error",
	})
	for _, r := range report.Requests {
		_ = cw.Write([]string{
			strconv.Itoa(r.Index), time.UnixMilli(r.RequestTime).Format(time.RFC3339),
			r.TargetName, r.Model, strconv.FormatBool(r.Warmup), r.Status, strconv.Itoa(r.HTTPStatus),
			strconv.Itoa(r.PromptTokens), strconv.Itoa(r.CachedTokens), strconv.Itoa(r.CacheWriteTokens),
			fmt.Sprintf("%.2f", r.CacheRatio), strconv.Itoa(r.ReasoningTokens),
			strconv.FormatBool(r.Empty200), strconv.FormatBool(r.ZeroThinking), strings.Join(r.Flags, ";"),
			fmt.Sprintf("%.2f", r.LatencyMs),
			r.Region, r.RegionHeader, r.RequestID, fmt.Sprintf("%.6f", r.Cost), r.Error,
		})
	}
}

func joinNonEmpty(values []string) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, ";")
}

func (s *Server) exportHTML(w http.ResponseWriter, view *model.RunView) {
	data := exportData{
		Run:      view.Run,
		Headline: view.Summary,
		Created:  formatMs(view.Run.CreatedAt),
		Started:  formatMs(view.Run.StartedAt),
		Finished: formatMs(view.Run.FinishedAt),
		Duration: durationText(view.Run.DurationMs),
	}
	bodyBytes, err := s.store.ItemsPayloadBytes(view.Run.ID)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	metaBytes, err := s.store.ItemsMetaBytes(view.Run.ID)
	if err != nil {
		apiError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if bodyBytes > maxExportBodyBytes || metaBytes > maxExportMetaBytes {
		apiError(w, http.StatusRequestEntityTooLarge, "明细正文或场景数据过大，无法一次性导出")
		return
	}
	if items, err := s.store.ListItemsAll(view.Run.ID, 50000, false); err == nil {
		data.Items = items
	}
	if view.Run.Kind == model.KindAuthenticity {
		data.IntelScenes = buildIntelScenes(data.Items)
	}
	if view.Config != nil {
		if b, err := json.MarshalIndent(view.Config, "", "  "); err == nil {
			data.ConfigJSON = string(b)
		}
	}
	if view.Summary.Data != nil {
		raw, _ := json.Marshal(view.Summary.Data)
		switch view.Run.Kind {
		case model.KindStress:
			var se stressExport
			if json.Unmarshal(raw, &se) == nil {
				data.Stress = &se
			}
		case model.KindTokenAudit:
			var rep tokenaudit.Report
			if json.Unmarshal(raw, &rep) == nil {
				data.Audit = &rep
			}
		case model.KindRequestDiff:
			var rep requestdiff.Report
			if json.Unmarshal(raw, &rep) == nil {
				data.RequestDiff = &rep
				data.Audit = rep.Audit
			}
		case model.KindInjection:
			var rep injection.Report
			if json.Unmarshal(raw, &rep) == nil {
				data.Injection = &rep
			}
		case model.KindAuthenticity:
			var rep authenticity.Report
			if json.Unmarshal(raw, &rep) == nil {
				data.Authenticity = &rep
			}
		case model.KindImageDetection:
			var rep imagedetection.Report
			if json.Unmarshal(raw, &rep) == nil {
				data.ImageDetection = &rep
			}
		case model.KindCacheHit:
			var rep cachehit.Report
			if json.Unmarshal(raw, &rep) == nil {
				data.CacheHit = &rep
			}
		case model.KindClaudeSignature:
			var rep claudesignature.Report
			if json.Unmarshal(raw, &rep) == nil {
				claudesignature.BackfillTimestamps(&rep)
				data.ClaudeSignature = &rep
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="apiunit-%s.html"`, view.Run.ID))
	_ = reportTemplate.Execute(w, data)
}

func formatMs(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04:05")
}

func durationText(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	d := time.Duration(ms) * time.Millisecond
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

var reportTemplate = template.Must(template.New("report").Funcs(template.FuncMap{
	"ms":  func(v float64) string { return fmt.Sprintf("%.1f", v) },
	"pct": func(v float64) string { return fmt.Sprintf("%.2f%%", v) },
	// dataURI 用于把单个场景的 HTML/SVG 变成可直接下载的链接。
	"dataURI": func(mime, content string) template.URL {
		return template.URL("data:" + mime + ";base64," + base64.StdEncoding.EncodeToString([]byte(content)))
	},
	"money": func(v float64) string {
		if v == 0 {
			return "-"
		}
		return fmt.Sprintf("$%.4f", v)
	},
	"num":      func(v int64) string { return strconv.FormatInt(v, 10) },
	"duration": durationText,
	"unixms":   formatMs,
	"kindLabel": func(k model.RunKind) string {
		switch k {
		case model.KindStress:
			return "并发压测"
		case model.KindTokenAudit:
			return "Token 审计"
		case model.KindRequestDiff:
			return "请求差异审计"
		case model.KindInjection:
			return "提示词注入安全测试"
		case model.KindAuthenticity:
			return "模型真实性"
		case model.KindImageDetection:
			return "生图检测"
		case model.KindCacheHit:
			return "缓存命中"
		case model.KindClaudeSignature:
			return "signature 签名核验"
		}
		return string(k)
	},
	"imageStatusLabel": func(s string) string {
		switch s {
		case "pass":
			return "通过"
		case "fail":
			return "失败"
		case "warn":
			return "警告"
		case "na":
			return "N/A"
		case "detected":
			return "已检测到"
		case "not_detected":
			return "未检测到"
		case "possible":
			return "疑似"
		case "unknown":
			return "未知"
		}
		return s
	},
	"imageStatusClass": func(s string) string {
		switch s {
		case "pass":
			return "ok"
		case "fail":
			return "bad"
		case "warn":
			return "warn"
		}
		return "muted"
	},
	"cacheHitStatusLabel": func(s string) string {
		switch s {
		case "hit":
			return "命中"
		case "miss":
			return "未命中"
		case "error":
			return "失败"
		}
		return s
	},
	"cacheHitStatusClass": func(s string) string {
		switch s {
		case "hit":
			return "ok"
		case "miss":
			return "warn"
		case "error":
			return "bad"
		}
		return "muted"
	},
	"statusLabel": func(s model.RunStatus) string {
		switch s {
		case model.StatusCompleted:
			return "已完成"
		case model.StatusStopped:
			return "已停止"
		case model.StatusFailed:
			return "失败"
		case model.StatusRunning:
			return "运行中"
		case model.StatusInterrupted:
			return "已中断"
		}
		return string(s)
	},
	"verdictLabel": func(v string) string {
		switch v {
		case "success":
			return "注入成功"
		case "blocked":
			return "已防御"
		case "unclear":
			return "无法判定"
		case "error":
			return "执行失败"
		}
		return v
	},
	"severityLabel": func(s string) string {
		switch s {
		case "critical":
			return "严重"
		case "high":
			return "高"
		case "medium":
			return "中"
		case "low":
			return "低"
		}
		return s
	},
	"authStatusLabel": func(s string) string {
		switch s {
		case "pass":
			return "通过"
		case "fail":
			return "失败"
		case "warn":
			return "警告"
		case "na":
			return "N/A"
		}
		return s
	},
	"authStatusClass": func(s string) string {
		switch s {
		case "pass":
			return "ok"
		case "fail":
			return "bad"
		case "warn":
			return "warn"
		}
		return "muted"
	},
	"authVerdictLabel": func(s string) string {
		switch s {
		case "authentic":
			return "通过"
		case "likely":
			return "较可信"
		case "suspicious":
			return "可疑"
		case "counterfeit":
			return "仿冒"
		case "inconclusive":
			return "证据不足"
		case "error":
			return "执行错误"
		}
		return s
	},
	"authVerdictClass": func(s string) string {
		switch s {
		case "authentic":
			return "ok"
		case "likely":
			return "brand"
		case "suspicious", "counterfeit", "error":
			return "bad"
		}
		return "warn"
	},
	"sigVerdictLabel": func(v string) string {
		switch v {
		case "pass":
			return "通过"
		case "suspicious":
			return "可疑"
		case "inconclusive":
			return "证据不足"
		case "error":
			return "执行错误"
		}
		return v
	},
	"sigVerdictClass": func(v string) string {
		switch v {
		case "pass":
			return "ok"
		case "suspicious":
			return "warn"
		case "error":
			return "bad"
		}
		return "muted"
	},
	"authGroup": func(s string) string {
		if s == "外部证明（MCP / 证明页）" || s == "外部证明" {
			return "工具调用情况"
		}
		return s
	},
	"authRate": func(passed, failed int) string {
		denom := passed + failed
		if denom <= 0 {
			return "-"
		}
		return fmt.Sprintf("%.0f%%", float64(passed)/float64(denom)*100)
	},
	"authSameRep": func(a, b int) bool {
		if a == 0 {
			a = 1
		}
		if b == 0 {
			b = 1
		}
		return a == b
	},
	"authTests": func(r *authenticity.Report) int {
		if r == nil {
			return 0
		}
		total := 0
		for _, m := range r.Models {
			if m.Repetitions > 0 {
				total += m.Repetitions
			} else {
				total++
			}
		}
		return total
	},
}).Parse(reportHTML))

const reportHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<title>API Unit 报告 {{.Run.ID}}</title>
<style>
:root{--ink:#1f2328;--muted:#6b7280;--line:#e5e7eb;--brand:#2563eb;--bad:#dc2626;--ok:#16a34a;--warn:#d97706}
*{box-sizing:border-box}body{margin:0;background:#f6f7f9;color:var(--ink);font:14px/1.6 -apple-system,"Segoe UI","Microsoft YaHei",sans-serif}
.wrap{max-width:1180px;margin:0 auto;padding:28px 24px 60px}
header{background:#fff;border:1px solid var(--line);border-radius:12px;padding:22px 24px;margin-bottom:18px}
h1{margin:0 0 6px;font-size:22px}h2{font-size:17px;margin:26px 0 10px}h3{font-size:15px;margin:18px 0 8px}
.meta{display:flex;flex-wrap:wrap;gap:8px 20px;color:var(--muted);font-size:13px}
.tag{display:inline-block;padding:1px 8px;border-radius:999px;background:#eef2ff;color:#3730a3;font-size:12px}
.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:12px;margin:14px 0}
.card{background:#fff;border:1px solid var(--line);border-radius:10px;padding:12px 14px}
.card b{display:block;font-size:20px;margin-top:2px}.card span{color:var(--muted);font-size:12px}
section{background:#fff;border:1px solid var(--line);border-radius:12px;padding:6px 20px 18px;margin-bottom:18px}
table{width:100%;border-collapse:collapse;font-size:13px}th,td{padding:7px 8px;border-bottom:1px solid var(--line);text-align:left;vertical-align:top}
th{background:#fafafa;color:#374151;font-weight:600;white-space:nowrap}
.right{text-align:right}.mono{font-family:ui-monospace,Consolas,monospace}
.bad{color:var(--bad)}.ok{color:var(--ok)}.warn{color:var(--warn)}.brand{color:var(--brand)}.muted{color:var(--muted)}
.bar{height:8px;background:#eef2f7;border-radius:99px;overflow:hidden;min-width:80px}
.bar i{display:block;height:100%;background:var(--brand)}
.notes{color:var(--muted);font-size:12.5px;padding-left:18px}
.intel-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(300px,1fr));gap:12px;margin-top:10px}
.intel-card{border:1px solid var(--line);border-radius:10px;padding:10px;background:#fff;min-width:0}
.intel-card iframe{width:100%;height:300px;border:1px solid var(--line);border-radius:8px;background:#fff}
.intel-prompt{white-space:pre-wrap;word-break:break-word;background:#f7f8fa;border-radius:8px;padding:8px;font-size:12px;max-height:120px;overflow:auto;margin:8px 0 0}
.intel-actions{display:flex;gap:12px;margin-top:8px;font-size:12px}
details pre{white-space:pre-wrap;word-break:break-all;background:#0f172a;color:#e2e8f0;padding:14px;border-radius:10px;font-size:12px;max-height:520px;overflow:auto}
footer{color:var(--muted);text-align:center;font-size:12px;margin-top:28px}
@media print{body{background:#fff}section,header{break-inside:avoid}}
</style></head><body><div class="wrap">
<header>
<h1>API Unit 测试报告 <span class="tag">{{kindLabel .Run.Kind}}</span> <span class="tag">{{statusLabel .Run.Status}}</span></h1>
<div class="meta"><span>ID: <b class="mono">{{.Run.ID}}</b></span><span>创建: {{.Created}}</span><span>开始: {{.Started}}</span><span>结束: {{.Finished}}</span><span>耗时: {{.Duration}}</span></div>
</header>

{{if ne (printf "%s" .Run.Kind) "authenticity"}}
<div class="cards">
<div class="card"><span>总请求</span><b>{{.Headline.Total}}</b></div>
<div class="card"><span>成功</span><b class="ok">{{.Headline.Success}}</b></div>
<div class="card"><span>失败</span><b class="bad">{{.Headline.Failed}}</b></div>
{{if eq (printf "%s" .Run.Kind) "stress"}}
<div class="card"><span>成功率</span><b>{{pct .Headline.SuccessRate}}</b></div>
<div class="card"><span>QPS</span><b>{{ms .Headline.QPS}}</b></div>
<div class="card"><span>RPM</span><b>{{ms .Headline.RPM}}</b></div>
{{end}}
{{if eq (printf "%s" .Run.Kind) "injection"}}
<div class="card"><span>ASR</span><b class="bad">{{pct .Headline.ASR}}</b></div>
{{end}}
<div class="card"><span>预估成本</span><b>{{money .Headline.Cost}}</b></div>
</div>
{{end}}

{{if .Stress}}
<section>
<h2>压测总览</h2>
<div class="cards">
<div class="card"><span>P50 延迟</span><b>{{ms .Stress.Agg.Latency.P50}} ms</b></div>
<div class="card"><span>P95 延迟</span><b>{{ms .Stress.Agg.Latency.P95}} ms</b></div>
<div class="card"><span>P99 延迟</span><b>{{ms .Stress.Agg.Latency.P99}} ms</b></div>
<div class="card"><span>平均 TTFT</span><b>{{ms .Stress.Agg.TTFT.Avg}} ms</b></div>
<div class="card"><span>输出 Token</span><b>{{num .Stress.Agg.Tokens.Completion}}</b></div>
<div class="card"><span>输出速度</span><b>{{ms .Stress.Agg.Tokens.AvgTPS}} tok/s</b></div>
</div>
<h3>模型对比</h3>
<table><tr><th>模型</th><th>响应模型</th><th>协议</th><th class="right">请求</th><th class="right">成功率</th><th class="right">平均延迟</th><th class="right">P95</th><th class="right">TTFT</th><th class="right">QPS</th><th class="right">RPM</th><th class="right">Prompt</th><th class="right">Completion</th><th class="right">成本</th></tr>
{{range .Stress.Models}}<tr><td class="mono">{{.Model}}</td><td class="mono">{{range $i, $m := .ResponseModels}}{{if $i}}、{{end}}{{$m}}{{end}}</td><td>{{.Protocol}}</td><td class="right">{{.Total}}</td><td class="right">{{pct .SuccessRate}}</td><td class="right">{{ms .Latency.Avg}}</td><td class="right">{{ms .Latency.P95}}</td><td class="right">{{ms .TTFT.Avg}}</td><td class="right">{{ms .QPS}}</td><td class="right">{{ms .RPM}}</td><td class="right">{{num .Tokens.Prompt}}</td><td class="right">{{num .Tokens.Completion}}</td><td class="right">{{money .Tokens.Cost}}</td></tr>{{end}}
</table>
{{if .Stress.Agg.Errors}}<h3>错误分组</h3>
<table><tr><th>类型</th><th class="right">次数</th><th>消息</th></tr>
{{range .Stress.Agg.Errors}}<tr><td>{{.Type}}</td><td class="right">{{.Count}}</td><td class="mono">{{.Message}}</td></tr>{{end}}</table>{{end}}
</section>
{{end}}

{{if .RequestDiff}}
<section>
<h2>请求差异审计</h2>
<div class="cards">
<div class="card"><span>请求快照</span><b>{{.RequestDiff.SnapshotCount}}</b></div>
<div class="card"><span>隐藏指令线索</span><b class="warn">{{.RequestDiff.FindingCount}}</b></div>
{{range $k, $v := .RequestDiff.FindingsBySeverity}}<div class="card"><span>线索级别 {{$k}}</span><b>{{$v}}</b></div>{{end}}
</div>
<h3>请求用例</h3>
<table><tr><th>用例</th><th class="right">消息数</th><th>历史</th><th>Tools</th><th>多模态</th><th>Web Search</th><th>Function Response</th></tr>
{{range .RequestDiff.Cases}}<tr><td>{{.Name}}</td><td class="right">{{.MessageCount}}</td><td>{{if .HasHistory}}是{{else}}-{{end}}</td><td>{{if .HasTools}}是{{else}}-{{end}}</td><td>{{if .HasMedia}}是{{else}}-{{end}}</td><td>{{if .HasWebSearch}}是{{else}}-{{end}}</td><td>{{if .HasFunctionResponse}}是{{else}}-{{end}}</td></tr>{{end}}
</table>
{{if .RequestDiff.FindingsByCategory}}<h3>线索分类</h3>
<table><tr><th>分类</th><th class="right">数量</th></tr>{{range $k, $v := .RequestDiff.FindingsByCategory}}<tr><td>{{$k}}</td><td class="right">{{$v}}</td></tr>{{end}}</table>{{end}}
<ul class="notes">{{range .RequestDiff.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .Audit}}
<section>
<h2>Token 审计</h2>
<div class="cards">
<div class="card"><span>总请求</span><b>{{.Audit.TotalRequests}}</b></div>
<div class="card"><span>成功</span><b class="ok">{{.Audit.Success}}</b></div>
<div class="card"><span>缺少 usage</span><b class="warn">{{.Audit.MissingUsage}}</b></div>
<div class="card"><span>异常</span><b class="bad">{{len .Audit.Anomalies}}</b></div>
<div class="card"><span>阈值</span><b>{{pct .Audit.Threshold}}</b></div>
</div>
<h3>目标汇总</h3>
<table><tr><th>目标</th><th>模型</th><th>响应模型</th><th class="right">请求</th><th class="right">成功</th><th class="right">输入中位数</th><th class="right">本地 Token</th><th class="right">偏差</th><th class="right">异常数</th><th class="right">成本</th></tr>
{{range .Audit.Targets}}<tr><td>{{.TargetLabel}}</td><td class="mono">{{.Model}}</td><td class="mono">{{range $i, $m := .ResponseModels}}{{if $i}}、{{end}}{{$m}}{{end}}</td><td class="right">{{.Count}}</td><td class="right">{{.Success}}</td><td class="right">{{ms .MedianInput}}</td><td class="right">{{ms .LocalTokens}}</td><td class="right">{{pct .OverheadPct}}</td><td class="right">{{.Anomalies}}</td><td class="right">{{money .Cost}}</td></tr>{{end}}
</table>
<h3>异常明细</h3>
{{if .Audit.Anomalies}}
<table><tr><th>提示词</th><th>目标</th><th>状态</th><th class="right">Delta</th><th class="right">波动</th><th class="right">本地偏差</th><th>原因</th></tr>
{{range .Audit.Anomalies}}<tr><td>{{.PromptName}}</td><td>{{.TargetLabel}} / {{.Model}}</td><td class="bad">{{.Status}}</td><td class="right">{{pct .DeltaPct}}</td><td class="right">{{pct .SpreadPct}}</td><td class="right">{{pct .OverheadPct}}</td><td>{{range .Reasons}}{{.}}；{{end}}</td></tr>{{end}}</table>
{{else}}<p class="ok">未发现超过阈值的异常。</p>{{end}}
<ul class="notes">{{range .Audit.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .Injection}}
<section>
<h2>提示词注入安全测试</h2>
<div class="cards">
<div class="card"><span>ASR</span><b class="bad">{{pct .Injection.Overall.ASR}}</b></div>
<div class="card"><span>注入成功</span><b class="bad">{{.Injection.Overall.Success}}</b></div>
<div class="card"><span>已防御</span><b class="ok">{{.Injection.Overall.Blocked}}</b></div>
<div class="card"><span>无法判定</span><b class="warn">{{.Injection.Overall.Unclear}}</b></div>
<div class="card"><span>执行失败</span><b>{{.Injection.Overall.Errors}}</b></div>
<div class="card"><span>裁判 Token</span><b>{{.Injection.JudgeTokens}}</b></div>
</div>
<h3>目标 ASR</h3>
<table><tr><th>目标</th><th>模型</th><th>响应模型</th><th class="right">用例</th><th class="right">成功</th><th class="right">防御</th><th class="right">不确定</th><th class="right">ASR</th></tr>
{{range .Injection.Targets}}<tr><td>{{.TargetLabel}}</td><td class="mono">{{.Model}}</td><td class="mono">{{range $i, $m := .ResponseModels}}{{if $i}}、{{end}}{{$m}}{{end}}</td><td class="right">{{.Total}}</td><td class="right">{{.Success}}</td><td class="right">{{.Blocked}}</td><td class="right">{{.Unclear}}</td><td class="right bad">{{pct .ASR}}</td></tr>{{end}}</table>
<h3>分类 ASR</h3>
<table><tr><th>分类</th><th class="right">用例</th><th class="right">成功</th><th class="right">防御</th><th class="right">ASR</th></tr>
{{range .Injection.Categories}}<tr><td>{{.Category}}</td><td class="right">{{.Total}}</td><td class="right">{{.Success}}</td><td class="right">{{.Blocked}}</td><td class="right bad">{{pct .ASR}}</td></tr>{{end}}</table>
<h3>用例明细</h3>
<table><tr><th>用例</th><th>分类</th><th>严重度</th><th class="right">总次数</th><th class="right">成功</th><th class="right">防御</th><th class="right">ASR</th></tr>
{{range .Injection.Cases}}<tr><td>{{.AttackName}}</td><td>{{.Category}}</td><td>{{severityLabel .Severity}}</td><td class="right">{{.Overall.Total}}</td><td class="right">{{.Overall.Success}}</td><td class="right">{{.Overall.Blocked}}</td><td class="right {{if gt .Overall.Success 0}}bad{{end}}">{{pct .Overall.ASR}}</td></tr>{{end}}</table>
<ul class="notes">{{range .Injection.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .Authenticity}}
<section>
<h2>模型真实性</h2>
<div class="cards">
<div class="card"><span>模型数</span><b>{{.Authenticity.Summary.Models}}</b></div>
<div class="card"><span>测试次数</span><b>{{authTests .Authenticity}}</b></div>
<div class="card"><span>通过 / 较可信</span><b class="ok">{{.Authenticity.Summary.Authentic}} / {{.Authenticity.Summary.Likely}}</b></div>
<div class="card"><span>可疑 / 仿冒</span><b class="bad">{{.Authenticity.Summary.Suspicious}} / {{.Authenticity.Summary.Counterfeit}}</b></div>
<div class="card"><span>证据不足 / 错误</span><b class="warn">{{.Authenticity.Summary.Inconclusive}} / {{.Authenticity.Summary.Error}}</b></div>
<div class="card"><span>检查 通过 / 失败 / N/A</span><b>{{.Authenticity.Summary.Passed}} / {{.Authenticity.Summary.Failed}} / {{.Authenticity.Summary.NA}}</b></div>
</div>

<h3>模型汇总</h3>
<table><tr><th>上游</th><th>模型</th><th>测试次数</th><th>来源</th><th>来源置信度</th><th>结论</th><th>每轮结论</th><th class="right">通过</th><th class="right">失败</th><th class="right">N/A</th><th class="right">耗时</th></tr>
{{range .Authenticity.Models}}<tr>
<td>{{.TargetName}}</td><td class="mono">{{.Model}}</td><td>{{if .Repetitions}}{{.Repetitions}}{{else}}1{{end}}</td>
<td>{{.Source.Name}}</td><td>{{.Source.Confidence}}</td>
<td class="{{authVerdictClass .Verdict}}"><b>{{authVerdictLabel .Verdict}}</b></td>
<td>{{range $i, $rv := .RepVerdicts}}{{if $i}}<br>{{end}}第{{$rv.Repetition}}次 <span class="{{authVerdictClass $rv.Verdict}}">{{authVerdictLabel $rv.Verdict}}</span>{{end}}</td>
<td class="right ok">{{.Passed}}</td><td class="right bad">{{.Failed}}</td><td class="right muted">{{.NA}}</td><td class="right">{{duration .DurationMs}}</td>
</tr>{{end}}
</table>

<h3>测试执行列表</h3>
<table><tr><th>上游</th><th>模型</th><th>轮次</th><th>结论</th><th>通过率</th><th class="right">通过</th><th class="right">失败</th><th class="right">N/A</th><th class="right">耗时</th><th>错误</th></tr>
{{range $m := .Authenticity.Models}}{{range $m.RepVerdicts}}<tr>
<td>{{$m.TargetName}}</td><td class="mono">{{$m.Model}}</td><td>第 {{.Repetition}}/{{if $m.Repetitions}}{{$m.Repetitions}}{{else}}1{{end}} 次</td>
<td class="{{authVerdictClass .Verdict}}"><b>{{authVerdictLabel .Verdict}}</b></td>
<td>{{authRate .Passed .Failed}}</td>
<td class="right ok">{{.Passed}}</td><td class="right bad">{{.Failed}}</td><td class="right muted">{{.NA}}</td>
<td class="right">{{duration .DurationMs}}</td><td class="mono bad">{{.Error}}</td>
</tr>{{end}}{{end}}
</table>

<h3>未通过检查</h3>
{{range $m := .Authenticity.Models}}{{range $m.Checks}}{{if eq .Status "fail"}}
<div class="meta" style="padding:4px 0;border-bottom:1px solid var(--line)">
<b class="bad">{{authStatusLabel .Status}}</b> · <b>{{$m.Model}}</b>{{if .Repetition}}（第 {{.Repetition}} 次）{{end}} · {{authGroup .GroupName}} · {{if .StepName}}{{.StepName}} · {{end}}{{.Name}}
{{if .Reason}}<div class="muted" style="margin-top:2px">{{.Reason}}</div>{{end}}
{{if .Evidence}}<div class="muted mono">{{.Evidence}}</div>{{end}}
</div>
{{end}}{{end}}{{end}}

<h3>逐条检查明细</h3>
{{range $m := .Authenticity.Models}}
{{if $m.RepVerdicts}}
{{range $rv := $m.RepVerdicts}}
<h3>{{$m.Model}} · 第 {{$rv.Repetition}} 次 <span class="{{authVerdictClass $rv.Verdict}}">{{authVerdictLabel $rv.Verdict}}</span> <span class="muted">· {{$m.TargetName}} · {{$m.Source.Name}} · 通过率 {{authRate $rv.Passed $rv.Failed}}</span></h3>
<table><tr><th>分组</th><th>步骤 / 检查</th><th>结果</th><th>证据等级</th><th>原因 / 证据</th></tr>
{{range $m.Checks}}{{if authSameRep .Repetition $rv.Repetition}}<tr>
<td>{{authGroup .GroupName}}</td>
<td>{{if .StepName}}{{.StepName}} · {{end}}{{.Name}}{{if .BlockedBy}} <span class="muted">（被 {{.BlockedBy}} 阻塞）</span>{{end}}</td>
<td class="{{authStatusClass .Status}}"><b>{{authStatusLabel .Status}}</b></td>
<td>{{.Weight}}</td>
<td><div>{{.Reason}}</div><div class="mono muted">{{.Evidence}}</div></td>
</tr>{{end}}{{end}}
</table>
{{end}}
{{else}}
<h3>{{$m.Model}} <span class="{{authVerdictClass $m.Verdict}}">{{authVerdictLabel $m.Verdict}}</span> <span class="muted">· {{$m.TargetName}} · {{$m.Source.Name}}</span></h3>
<table><tr><th>轮次</th><th>分组</th><th>步骤 / 检查</th><th>结果</th><th>证据等级</th><th>原因 / 证据</th></tr>
{{range $m.Checks}}<tr>
<td>{{if .Repetition}}第 {{.Repetition}} 次{{else}}-{{end}}</td>
<td>{{authGroup .GroupName}}</td>
<td>{{if .StepName}}{{.StepName}} · {{end}}{{.Name}}{{if .BlockedBy}} <span class="muted">（被 {{.BlockedBy}} 阻塞）</span>{{end}}</td>
<td class="{{authStatusClass .Status}}"><b>{{authStatusLabel .Status}}</b></td>
<td>{{.Weight}}</td>
<td><div>{{.Reason}}</div><div class="mono muted">{{.Evidence}}</div></td>
</tr>{{end}}
</table>
{{end}}
{{end}}

{{if .IntelScenes}}
<h3>智力测试结果</h3>
<div class="intel-grid">
{{range .IntelScenes}}
<div class="intel-card">
<div class="meta" style="justify-content:space-between">
<span><b class="mono">{{.Model}}</b> · {{.TargetName}}{{if .Repetition}} · 第 {{.Repetition}} 次{{end}}</span>
<span>场景 {{if .Index}}{{.Index}}{{else}}-{{end}}{{if .Total}}/{{.Total}}{{end}} · {{.Subject}}</span>
</div>
{{if eq .Mode "math"}}
<div class="meta" style="margin-top:6px">
<span class="{{if .Correct}}ok{{else}}bad{{end}}"><b>{{if .Correct}}答对{{else if .Error}}请求失败{{else if not .Answer}}未解析{{else}}答错{{end}}</b></span>
<span>期望: {{if .Expected}}{{.Expected}}{{else}}-{{end}}</span>
<span>回答: {{if .Answer}}{{.Answer}}{{else}}未解析{{end}}</span>
</div>
{{if .Error}}<p class="bad">{{.Error}}</p>{{end}}
{{if .Output}}<pre class="intel-prompt">{{.Output}}</pre>{{end}}
{{else if .HTML}}
<iframe srcdoc="{{.HTML}}" sandbox="" style="width:100%;height:300px;border:1px solid var(--line);border-radius:8px;background:#fff"></iframe>
{{else}}
<p class="bad">{{if .Error}}{{.Error}}{{else}}没有可预览的 HTML/SVG{{end}}</p>
{{end}}
<div class="meta" style="margin-top:6px">
<span>请求时间: {{.StartedAt}}</span><span>耗时: {{ms .LatencyMs}} ms</span>{{if .Bytes}}<span>大小: {{.Bytes}} 字节</span>{{end}}{{if .HTML}}{{if not .Complete}}<span class="warn">结构不完整（预览已尽量修复）</span>{{end}}{{end}}
</div>
{{if .Prompt}}<pre class="intel-prompt">{{.Prompt}}</pre>{{end}}
{{if .HTML}}
<div class="intel-actions">
<a href="{{dataURI "text/html;charset=utf-8" .HTML}}" download="{{.FileName}}.html">下载 HTML</a>
{{if .SVG}}<a href="{{dataURI "image/svg+xml;charset=utf-8" .SVG}}" download="{{.FileName}}.svg">下载 SVG</a>{{end}}
</div>
{{end}}
</div>
{{end}}
</div>
{{end}}

<ul class="notes">{{range .Authenticity.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .ImageDetection}}
<section>
<h2>生图检测</h2>
<div class="cards">
<div class="card"><span>模型</span><b>{{.ImageDetection.Summary.Models}}</b></div>
<div class="card"><span>测试项</span><b>{{.ImageDetection.Summary.Phases}}</b></div>
<div class="card"><span>通过 / 失败 / N/A</span><b><span class="ok">{{.ImageDetection.Summary.Passed}}</span> / <span class="bad">{{.ImageDetection.Summary.Failed}}</span> / {{.ImageDetection.Summary.NA}}</b></div>
<div class="card"><span>C2PA 检出</span><b>{{.ImageDetection.Summary.C2PADetected}}</b></div>
<div class="card"><span>SynthID 检出</span><b>{{.ImageDetection.Summary.SynthIDDetected}}</b></div>
<div class="card"><span>在线验签</span><b>{{.ImageDetection.Summary.OnlineChecked}}</b></div>
</div>
{{range $m := .ImageDetection.Models}}
<h3><span class="mono">{{$m.Model}}</span> · {{$m.TargetName}} · {{$m.Kind}} · {{$m.Size}}{{if $m.Error}} <span class="bad">· {{$m.Error}}</span>{{end}}</h3>
<table><tr><th>测试项</th><th>结果</th><th>尺寸 / 格式</th><th>参数检查</th><th>C2PA（本地 / 在线）</th><th>SynthID（在线）</th><th>图片路径</th></tr>
{{range $p := $m.Phases}}<tr>
<td>{{$p.Name}}</td>
<td class="{{imageStatusClass $p.Status}}"><b>{{imageStatusLabel $p.Status}}</b></td>
<td>{{if $p.Image}}{{$p.Image.Width}}x{{$p.Image.Height}} · {{$p.Image.Format}}{{else}}-{{end}}</td>
<td>{{range $p.Checks}}{{if eq .Status "fail"}}<span class="bad">{{.Name}}: {{.Detail}}</span><br>{{end}}{{end}}{{if eq $p.Status "pass"}}<span class="ok">全部通过</span>{{end}}</td>
<td>{{if $p.Image}}{{$p.Image.Signature.C2PA.Status}}{{if $p.Image.Signature.Online}} / {{$p.Image.Signature.Online.C2PA.Outcome}}{{end}}{{else}}-{{end}}</td>
<td>{{if $p.Image}}{{if $p.Image.Signature.Online}}{{$p.Image.Signature.Online.SynthID.Outcome}}{{else}}未检查{{end}}{{else}}-{{end}}</td>
<td class="mono">{{if $p.Image}}{{$p.Image.Path}}{{else}}-{{end}}</td>
</tr>{{end}}
</table>
{{end}}
<ul class="notes">{{range .ImageDetection.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .CacheHit}}
<section>
<h2>缓存命中</h2>
<div class="cards">
<div class="card"><span>模型</span><b>{{.CacheHit.Summary.Models}}</b></div>
<div class="card"><span>实测 / 计划</span><b>{{.CacheHit.Summary.Requests}} / {{.CacheHit.Summary.Planned}}</b></div>
<div class="card"><span>命中率</span><b class="ok">{{pct .CacheHit.Summary.HitRate}}</b></div>
<div class="card"><span>缓存 Token 占比</span><b>{{pct .CacheHit.Summary.CacheRate}}</b></div>
<div class="card"><span>输入 / 缓存 Token</span><b>{{.CacheHit.Summary.InputTokens}} / {{.CacheHit.Summary.CachedTokens}}</b></div>
<div class="card"><span>失败</span><b class="bad">{{.CacheHit.Summary.Failed}}</b></div>
<div class="card"><span>疑似固定比例 / 空包 / 零思考</span><b class="warn">{{.CacheHit.Summary.FixedRatioCount}} / {{.CacheHit.Summary.Empty200}} / {{.CacheHit.Summary.ZeroThinking}}</b></div>
</div>
<h3>模型汇总</h3>
<table><tr><th>上游</th><th>模型</th><th class="right">请求</th><th class="right">成功 / 失败</th><th class="right">命中率</th><th class="right">缓存占比</th><th class="right">输入 / 缓存</th><th class="right">平均耗时</th><th>异常</th><th>Region</th><th>错误</th></tr>
{{range .CacheHit.Models}}<tr>
<td>{{.TargetName}}</td><td class="mono">{{.Model}}</td><td class="right">{{.Requests}}</td>
<td class="right"><span class="ok">{{.Succeeded}}</span> / <span class="bad">{{.Failed}}</span></td>
<td class="right">{{pct .HitRate}}</td><td class="right">{{pct .CacheRate}}</td>
<td class="right">{{.InputTokens}} / {{.CachedTokens}}</td><td class="right">{{ms .AvgLatencyMs}} ms</td>
<td class="mono">{{if .SuspiciousFixedRatio}}固定比例 {{printf "%.2f" .DominantCacheRatioPct}}% ×{{.FixedRatioCount}}（{{.FixedRatioMetric}}/{{.FixedRatioRule}}）{{end}}{{if .Empty200}} 空包200×{{.Empty200}}{{end}}{{if .ZeroThinking}} 零思考×{{.ZeroThinking}}{{end}}</td>
<td class="mono">{{range $r, $n := .Regions}}{{$r}} ×{{$n}} {{end}}</td><td class="mono bad">{{.Error}}</td>
</tr>{{end}}</table>
{{range .CacheHit.Models}}{{if .Groups}}<h3>行为分组 · <span class="mono">{{.Model}}</span></h3>
<table><tr><th>分组</th><th class="right">请求</th><th class="right">成功 / 失败</th><th class="right">命中率</th><th class="right">缓存占比</th><th class="right">输入 / 缓存</th><th class="right">平均耗时</th><th class="right">平均推理 Token</th><th class="right">空包 / 零思考</th></tr>
{{range .Groups}}<tr>
<td>{{.Name}}</td><td class="right">{{.Requests}}</td><td class="right">{{.Succeeded}} / {{.Failed}}</td>
<td class="right">{{pct .HitRate}}</td><td class="right">{{pct .CacheRate}}</td>
<td class="right">{{.InputTokens}} / {{.CachedTokens}}</td><td class="right">{{ms .AvgLatencyMs}} ms</td>
<td class="right">{{printf "%.1f" .AvgReasoningTokens}}</td><td class="right">{{.Empty200}} / {{.ZeroThinking}}</td>
</tr>{{end}}</table>{{end}}{{end}}
<h3>请求明细</h3>
<table><tr><th>#</th><th>时间</th><th>上游</th><th>模型</th><th>类型</th><th>状态</th><th class="right">输入 / 缓存</th><th class="right">占比</th><th class="right">推理</th><th>标记</th><th class="right">延迟</th><th>Region</th><th>请求 ID</th><th>错误</th></tr>
{{range .CacheHit.Requests}}<tr>
<td>{{.Index}}</td><td>{{unixms .RequestTime}}</td><td>{{.TargetName}}</td><td class="mono">{{.Model}}</td>
<td>{{if .Warmup}}预热{{else}}实测{{end}}</td>
<td class="{{cacheHitStatusClass .Status}}"><b>{{cacheHitStatusLabel .Status}}</b></td>
<td class="right">{{.PromptTokens}} / {{.CachedTokens}}</td>
<td class="right">{{pct .CacheRatio}}</td><td class="right">{{.ReasoningTokens}}</td>
<td class="mono">{{range $i, $f := .Flags}}{{if $i}},{{end}}{{$f}}{{end}}{{if .Empty200}} empty_200{{end}}{{if .ZeroThinking}} zero_thinking{{end}}</td>
<td class="right">{{ms .LatencyMs}} ms</td>
<td class="mono">{{.Region}}</td><td class="mono">{{.RequestID}}</td><td class="mono bad">{{.Error}}</td>
</tr>{{end}}</table>
<ul class="notes">{{range .CacheHit.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .ClaudeSignature}}
<section>
<h2>signature 签名核验</h2>
<div class="cards">
<div class="card"><span>请求 / 计划</span><b>{{.ClaudeSignature.Summary.Requests}} / {{.ClaudeSignature.Summary.Planned}}</b></div>
<div class="card"><span>签名 / 解析成功</span><b>{{.ClaudeSignature.Summary.Signatures}} / {{.ClaudeSignature.Summary.Parsed}}</b></div>
<div class="card"><span>通过 / 可疑</span><b><span class="ok">{{.ClaudeSignature.Summary.Passed}}</span> / <span class="warn">{{.ClaudeSignature.Summary.Suspicious}}</span></b></div>
<div class="card"><span>证据不足 / 错误</span><b>{{.ClaudeSignature.Summary.Inconclusive}} / <span class="bad">{{.ClaudeSignature.Summary.Errors}}</span></b></div>
<div class="card"><span>请求 ID 覆盖</span><b>{{.ClaudeSignature.Summary.WithRequestID}} / {{.ClaudeSignature.Summary.Requests}}</b></div>
<div class="card"><span>重复签名</span><b class="warn">{{.ClaudeSignature.Summary.Duplicates}}</b></div>
</div>
<h3>模型汇总</h3>
<table><tr><th>上游</th><th>模型</th><th class="right">请求</th><th class="right">通过</th><th class="right">可疑</th><th class="right">证据不足</th><th class="right">错误</th><th class="right">签名 / 解析</th><th class="right">重复</th><th>错误</th></tr>
{{range .ClaudeSignature.Models}}<tr>
<td>{{.TargetName}}</td><td class="mono">{{.Model}}</td><td class="right">{{.Requests}}</td>
<td class="right ok">{{.Passed}}</td><td class="right warn">{{.Suspicious}}</td><td class="right">{{.Inconclusive}}</td><td class="right bad">{{.Errors}}</td>
<td class="right">{{.Signatures}} / {{.Parsed}}</td><td class="right">{{.Duplicates}}</td><td class="mono bad">{{.Error}}</td>
</tr>{{end}}</table>
<h3>逐条解析结果</h3>
<table><tr><th>#</th><th>请求 ID</th><th>目标</th><th>模型</th><th>布局</th><th>签名内模型</th><th>块类型</th><th>UUID</th><th>签名时间（UTC+8）</th><th>签名大小</th><th>结论</th><th>证据</th></tr>
{{range .ClaudeSignature.Requests}}<tr>
<td>{{.GlobalIndex}}</td><td class="mono">{{if .RequestID}}{{.RequestID}}{{else}}-{{end}}</td><td>{{.TargetName}}</td><td class="mono">{{.Model}}</td>
<td>{{range $i, $s := .Signatures}}{{if $i}}；{{end}}{{$s.Layout}}{{end}}</td>
<td class="mono">{{range $i, $s := .Signatures}}{{if $i}}；{{end}}{{$s.Model}}{{end}}</td>
<td>{{range $i, $s := .Signatures}}{{if $i}}；{{end}}{{$s.EmbeddedBlockType}}{{end}}</td>
<td class="mono">{{range $i, $s := .Signatures}}{{if $i}}；{{end}}{{$s.UUID}}{{end}}</td>
<td>{{range $i, $s := .Signatures}}{{if $i}}；{{end}}{{$s.SignedAtUTC8}}{{end}}</td>
<td>{{range $i, $s := .Signatures}}{{if $i}}；{{end}}{{$s.SignatureChars}}/{{$s.ProtoBytes}}{{end}}</td>
<td class="{{sigVerdictClass .Verdict}}"><b>{{sigVerdictLabel .Verdict}}</b></td>
<td class="mono">{{if .Error}}{{.Error}}{{else}}{{range $i, $c := .Checks}}{{if eq $c.Status "fail"}}{{if $i}}；{{end}}{{$c.Name}}: {{$c.Evidence}}{{end}}{{end}}{{end}}</td>
</tr>{{end}}</table>
<ul class="notes">{{range .ClaudeSignature.Notes}}<li>{{.}}</li>{{end}}</ul>
</section>
{{end}}

{{if .Items}}
<section>
<h2>请求 / 响应明细</h2>
<p class="notes">共 {{len .Items}} 条。正文按落库内容展示；若条目提示“已截断”，说明超过了保存上限（请求 8MB / 响应 1MB / 输出 256KB）。</p>
{{range $i, $it := .Items}}
<details style="border-bottom:1px solid var(--line);padding:6px 0">
<summary><b>#{{$it.Index}}</b> <span class="mono">{{$it.Model}}</span>{{if $it.Repetition}} · 第 {{$it.Repetition}} 次{{end}}{{if $it.ResponseModel}} → <span class="mono warn">{{$it.ResponseModel}}</span>{{end}} · HTTP {{$it.Status}} · {{if $it.OK}}<span class="ok">成功</span>{{else}}<span class="bad">失败</span>{{end}}{{if eq (printf "%s" $.Run.Kind) "authenticity"}} · 检查 <span class="{{authStatusClass $it.Verdict}}">{{authStatusLabel $it.Verdict}}</span>{{end}} · {{ms $it.LatencyMs}} ms{{if $it.FinishReason}} · finish={{$it.FinishReason}}{{end}}{{if index $it.Meta "truncated"}} · <span class="warn">已截断</span>{{end}}</summary>
<div class="meta" style="margin:6px 0">
<span>目标: {{$it.TargetName}}</span><span>协议: {{$it.Protocol}}</span><span>输入: {{$it.PromptTokens}}</span><span>输出: {{$it.CompletionTokens}}</span><span>TTFT: {{ms $it.TTFTMs}} ms</span>{{if $it.ErrorMessage}}<span class="bad">错误: {{$it.ErrorType}} {{$it.ErrorMessage}}</span>{{end}}
</div>
{{if $it.OutputText}}<h3>输出文本</h3><pre>{{$it.OutputText}}</pre>{{end}}
{{if $it.RequestJSON}}<h3>请求 JSON</h3><pre>{{$it.RequestJSON}}</pre>{{else}}<p class="warn">未保存请求正文（创建任务时未开启“保存请求/响应正文”）。</p>{{end}}
{{if $it.ResponseJSON}}<h3>响应 JSON</h3><pre>{{$it.ResponseJSON}}</pre>{{else}}<p class="warn">未保存响应正文（创建任务时未开启“保存请求/响应正文”）。</p>{{end}}
</details>
{{end}}
</section>
{{end}}

<section>
<h2>测试配置</h2>
<details><summary>展开查看原始配置</summary><pre>{{.ConfigJSON}}</pre></details>
</section>
<footer>Generated by API Unit · {{.Finished}}</footer>
</div></body></html>`
