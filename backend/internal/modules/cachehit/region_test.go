package cachehit

import (
	"net/http"
	"testing"
)

func TestRegionExtractorDefault(t *testing.T) {
	ex, err := NewRegionExtractor("", "")
	if err != nil {
		t.Fatalf("extractor: %v", err)
	}
	cases := []struct {
		name       string
		headers    http.Header
		wantRegion string
		wantSource string
	}{
		{"region header", http.Header{"X-Region": {"us-east-1"}}, "us-east-1", "X-Region"},
		{"value scan", http.Header{"X-Served-By": {"ap-southeast-2a"}}, "ap-southeast-2a", "X-Served-By"},
		{"cf-ray", http.Header{"Cf-Ray": {"8a1b2c3d4e5f-HKG"}}, "HKG", "Cf-Ray"},
		{"readable", http.Header{"X-Location": {"East US 2"}}, "East US 2", "X-Location"},
		{"short code", http.Header{"X-Zone": {"SIN"}}, "SIN", "X-Zone"},
		{"bogus zone", http.Header{"X-Zone": {"HIT"}}, "-", ""},
		{"content location", http.Header{"Content-Location": {"/assets/app.js"}}, "-", ""},
		{
			"deterministic tie",
			http.Header{"Cf-Ray": {"8a1b2c3d4e5f-HKG"}, "X-Served-By": {"ap-southeast-2a"}},
			"HKG", "Cf-Ray",
		},
		{"none", http.Header{"X-Foo": {"bar"}}, "-", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			region, source := ex.Extract(tc.headers)
			if region != tc.wantRegion || source != tc.wantSource {
				t.Fatalf("got (%q, %q), want (%q, %q)", region, source, tc.wantRegion, tc.wantSource)
			}
		})
	}
}

func TestRegionExtractorCustom(t *testing.T) {
	ex, err := NewRegionExtractor(`^X-Colo$`, `^([a-z]{3})\d$`)
	if err != nil {
		t.Fatalf("extractor: %v", err)
	}
	region, source := ex.Extract(http.Header{"X-Colo": {"sin1"}})
	if region != "sin" || source != "X-Colo" {
		t.Fatalf("got (%q, %q)", region, source)
	}
	lower, err := NewRegionExtractor(`^x-region$`, "")
	if err != nil {
		t.Fatalf("lowercase header regex: %v", err)
	}
	region, source = lower.Extract(http.Header{"X-Region": {"us-east-1"}})
	if region != "us-east-1" || source != "X-Region" {
		t.Fatalf("lowercase regex got (%q, %q)", region, source)
	}
	if _, err := NewRegionExtractor(`(`, ""); err == nil {
		t.Fatal("expected invalid header regex error")
	}
	if _, err := NewRegionExtractor("", `(`); err == nil {
		t.Fatal("expected invalid value regex error")
	}
}
