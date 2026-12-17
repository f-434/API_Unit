package api

import (
	"bytes"
	"strings"
	"testing"

	"apiunit/internal/model"
	"apiunit/internal/modules/authenticity"
	"apiunit/internal/modules/imagedetection"
)

func TestReportTemplateImageDetection(t *testing.T) {
	data := exportData{
		Run:      model.Run{ID: "r_test", Kind: model.KindImageDetection, Status: model.StatusCompleted},
		Headline: model.RunSummary{Total: 1, Success: 1},
		ImageDetection: &imagedetection.Report{
			Summary: imagedetection.Summary{Models: 1, Phases: 1, Passed: 1, C2PADetected: 1},
			Models: []imagedetection.ModelReport{{
				TargetName: "mock", Model: "mock-image", Kind: "images", Size: "8x6",
				Passed: 1, Total: 1,
				Phases: []imagedetection.PhaseReport{{
					ID: "generation_transparent", Name: "文生图 · transparent", Status: "pass",
					Checks: []imagedetection.CheckDetail{{Name: "尺寸", Status: "pass", Detail: "8x6"}},
					Image: &imagedetection.ImageReport{
						Path:   "/api/image-detection/images/r_test/abc.png",
						Format: "png", Width: 8, Height: 6,
						Signature: imagedetection.SignatureReport{
							C2PA:    imagedetection.LocalSignature{Status: "detected"},
							SynthID: imagedetection.LocalSignature{Status: "unknown"},
							Online:  &imagedetection.OnlineSignature{Status: "checked"},
						},
					},
				}},
			}},
			Notes: []string{"测试备注"},
		},
	}
	var buf bytes.Buffer
	if err := reportTemplate.Execute(&buf, data); err != nil {
		t.Fatalf("渲染生图检测报告失败: %v", err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("生图检测")) {
		t.Fatal("HTML 报告缺少生图检测区块")
	}
}

func TestBuildIntelScenes(t *testing.T) {
	html := `<!DOCTYPE html><html><head><style>@keyframes spin{to{transform:rotate(360deg)}}</style></head><body><svg><circle r="5"/></svg></body></html>`
	items := []model.Item{{
		TargetName: "mock", Model: "claude-opus-5-5", Category: "intelligence", OK: true,
		LatencyMs: 1234, StartedAt: 123456789,
		Meta: map[string]any{
			"intelligence":   true,
			"intelSubject":   "一名宇航员",
			"intelPrompt":    "生成一个完整的 HTML 文件",
			"intelIndex":     float64(1),
			"intelTotal":     float64(2),
			"intelStartedAt": float64(123456789),
			"intelBytes":     float64(len(html)),
			"intelComplete":  true,
			"intelHtml":      html,
		},
	}}
	scenes := buildIntelScenes(items)
	if len(scenes) != 1 {
		t.Fatalf("scenes=%d", len(scenes))
	}
	s := scenes[0]
	if s.Subject != "一名宇航员" || s.Index != 1 || s.Total != 2 || s.Prompt == "" || !s.Complete {
		t.Fatalf("scene=%+v", s)
	}
	if !strings.Contains(s.SVG, "@keyframes spin") || !strings.Contains(s.SVG, "<circle") {
		t.Fatalf("svg=%s", s.SVG)
	}
}

func TestBuildIntelScenesMath(t *testing.T) {
	items := []model.Item{{
		TargetName: "mock", Model: "gpt-4o-test", Category: "intelligence", OK: true,
		LatencyMs: 432, StartedAt: 123456789, OutputPreview: "100",
		Meta: map[string]any{
			"intelligence":  true,
			"intelMode":     "math",
			"intelTaskId":   "count_3_5_9",
			"intelSubject":  "3/5 倍数且含 9",
			"intelPrompt":   "How many integers ...",
			"intelIndex":    float64(1),
			"intelTotal":    float64(2),
			"intelExpected": float64(100),
			"intelAnswer":   float64(100),
			"intelCorrect":  true,
		},
	}}
	scenes := buildIntelScenes(items)
	if len(scenes) != 1 || scenes[0].Mode != "math" || scenes[0].Expected != "100" || scenes[0].Answer != "100" || !scenes[0].Correct {
		t.Fatalf("math scene=%+v", scenes)
	}
	data := exportData{
		Run:      model.Run{ID: "r_test", Kind: model.KindAuthenticity, Status: model.StatusCompleted},
		Headline: model.RunSummary{Total: 1, Success: 1},
		Authenticity: &authenticity.Report{
			Models: []authenticity.ModelReport{{
				Model: "gpt-4o-test", TargetName: "mock", Repetitions: 1,
				Checks: []authenticity.CheckReport{{
					ID: "IT2", Group: "intelligence", GroupName: "智力测试",
					Name: "数学逻辑答案正确", Status: "pass", Weight: "capability",
				}},
			}},
			Notes: []string{"测试备注"},
		},
		IntelScenes: scenes,
	}
	var buf bytes.Buffer
	if err := reportTemplate.Execute(&buf, data); err != nil {
		t.Fatalf("渲染数学测试报告失败: %v", err)
	}
	body := buf.String()
	for _, want := range []string{"智力测试结果", "数学逻辑答案正确", "答对", "期望: 100", "回答: 100", "How many integers"} {
		if !strings.Contains(body, want) {
			t.Fatalf("HTML 报告缺少 %q", want)
		}
	}
	if strings.Contains(body, "<iframe") {
		t.Fatal("数学测试卡片不应渲染 iframe")
	}
}

func TestReportTemplateIntelligence(t *testing.T) {
	html := `<!DOCTYPE html><html><head><style>.wheel{animation:spin 1s linear infinite}@keyframes spin{to{transform:rotate(360deg)}}</style></head><body><svg><circle class="wheel" r="5"/><circle class="wheel" r="5"/></svg></body></html>`
	data := exportData{
		Run:      model.Run{ID: "r_test", Kind: model.KindAuthenticity, Status: model.StatusCompleted},
		Headline: model.RunSummary{Total: 1, Success: 1},
		Authenticity: &authenticity.Report{
			Models: []authenticity.ModelReport{{
				Model: "claude-opus-5-5", TargetName: "mock", Repetitions: 1,
				Checks: []authenticity.CheckReport{{
					ID: "IT1", Group: "intelligence", GroupName: "智力测试",
					Name: "生成结果可解析", Status: "pass", Weight: "capability",
				}},
			}},
		},
		IntelScenes: []intelSceneExport{{
			TargetName: "mock", Model: "claude-opus-5-5", Index: 1, Total: 1,
			Subject: "一名宇航员", Prompt: "生成一个完整的 HTML 文件", StartedAt: "2026-12-07 10:00:00",
			LatencyMs: 1234, Bytes: len(html), Complete: true,
			HTML: html, SVG: extractIntelSVG(html), FileName: intelFileName("claude-opus-5-5", 1, "一名宇航员"),
		}},
	}
	var buf bytes.Buffer
	if err := reportTemplate.Execute(&buf, data); err != nil {
		t.Fatalf("渲染智力测试报告失败: %v", err)
	}
	body := buf.String()
	for _, want := range []string{
		"智力测试结果", "一名宇航员", "生成一个完整的 HTML 文件",
		"srcdoc=\"&lt;!DOCTYPE html&gt;", "下载 HTML", "下载 SVG",
		"data:text/html;charset=utf-8;base64,", "data:image/svg",
		"download=\"intel-claude-opus-5-5-s1", "animation:spin",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("HTML 报告缺少 %q", want)
		}
	}
	if strings.Contains(body, "#ZgotmplZ") {
		t.Fatal("data URI 被 html/template 过滤")
	}
	svg := extractIntelSVG(html)
	if !strings.Contains(svg, "animation:spin") || !strings.Contains(svg, "<circle") {
		t.Fatalf("独立 SVG 提取失败: %s", svg)
	}
}
