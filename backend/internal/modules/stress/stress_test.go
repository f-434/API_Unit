package stress

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func stressConfig(load LoadConfig) Config {
	return Config{
		TargetID: "t_1",
		Models:   []ModelSpec{{Model: "gpt-6.3-astra"}},
		Request: RequestConfig{
			Prompt: "ping",
		},
		Load:              load,
		TokenizerStrategy: "auto",
	}
}

func validateStress(t *testing.T, cfg Config) error {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(nil).Validate(raw)
	return err
}

func TestValidateAllowsValuesAboveFormerUpperLimits(t *testing.T) {
	models := make([]ModelSpec, 0, 60)
	for i := 0; i < 60; i++ {
		models = append(models, ModelSpec{Model: "m"})
	}
	promptIDs := make([]string, 0, 250)
	for i := 0; i < 250; i++ {
		promptIDs = append(promptIDs, fmt.Sprintf("p%d", i))
	}
	temp := 3.5
	topP := 2.0
	cfg := Config{
		TargetID:  "t_1",
		Models:    models,
		PromptIDs: promptIDs,
		Request: RequestConfig{
			Prompt:      "ping",
			MaxTokens:   100000,
			Temperature: &temp,
			TopP:        &topP,
		},
		Load: LoadConfig{
			Mode:          "fixed",
			TotalRequests: 500000,
			Concurrency:   2000,
		},
		TimeoutMs:         1200000,
		TokenizerStrategy: "auto",
	}
	if err := validateStress(t, cfg); err != nil {
		t.Fatalf("fixed config should not have upper limits: %v", err)
	}

	cfg.Load = LoadConfig{Mode: "duration", DurationSec: 100000, Concurrency: 5000}
	if err := validateStress(t, cfg); err != nil {
		t.Fatalf("duration config should not have upper limits: %v", err)
	}

	cfg.Load = LoadConfig{Mode: "ramp", RampStart: 1, RampEnd: 5000, RampStep: 1000, RampStepSec: 10000}
	if err := validateStress(t, cfg); err != nil {
		t.Fatalf("ramp config should not have upper limits: %v", err)
	}
}

func TestValidateKeepsLowerBounds(t *testing.T) {
	neg := -0.1
	cases := []struct {
		name string
		cfg  Config
	}{
		{"negative temperature", func() Config { c := stressConfig(LoadConfig{Mode: "fixed"}); c.Request.Temperature = &neg; return c }()},
		{"negative topP", func() Config { c := stressConfig(LoadConfig{Mode: "fixed"}); c.Request.TopP = &neg; return c }()},
		{"timeout too small", func() Config { c := stressConfig(LoadConfig{Mode: "fixed"}); c.TimeoutMs = 500; return c }()},
		{"duration too small", stressConfig(LoadConfig{Mode: "duration", DurationSec: 4})},
		{"ramp end before start", stressConfig(LoadConfig{Mode: "ramp", RampStart: 10, RampEnd: 5, RampStep: 1, RampStepSec: 10})},
		{"ramp step too short", stressConfig(LoadConfig{Mode: "ramp", RampStart: 1, RampEnd: 10, RampStep: 1, RampStepSec: 2})},
		{"negative rps", stressConfig(LoadConfig{Mode: "fixed", RPSLimit: -1})},
	}
	for _, tc := range cases {
		if err := validateStress(t, tc.cfg); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}
}

func TestDurationAndPlannedTotalSaturation(t *testing.T) {
	maxDuration := time.Duration(1<<63 - 1)
	if got := secondsDuration(1 << 62); got != maxDuration {
		t.Fatalf("secondsDuration overflow = %v, want saturated", got)
	}
	if got := millisecondsDuration(1 << 62); got != maxDuration {
		t.Fatalf("millisecondsDuration overflow = %v, want saturated", got)
	}
	if got := secondsDuration(5); got != 5*time.Second {
		t.Fatalf("secondsDuration(5) = %v", got)
	}
	if got := plannedTotal(3, 4); got != 12 {
		t.Fatalf("plannedTotal(3,4) = %d", got)
	}
	maxInt := int(^uint(0) >> 1)
	const maxInt64 = int64(^uint64(0) >> 1)
	if got := plannedTotal(maxInt, 2); got != maxInt64 {
		t.Fatalf("plannedTotal overflow = %d, want saturated", got)
	}
}
