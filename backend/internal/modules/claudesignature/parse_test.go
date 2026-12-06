package claudesignature

import "testing"

func TestParseSignatures(t *testing.T) {
	good := testSignature(t, 7)
	res := ParseSignatures([]ParseInput{
		{Label: "first", Signature: good},
		{Signature: "not-base64!"},
		{Label: "blank", Signature: "   "},
	})
	if res.Summary.Total != 3 || res.Summary.OK != 1 || res.Summary.Failed != 2 {
		t.Fatalf("summary = %+v", res.Summary)
	}
	if res.Items[0].Label != "first" || res.Items[0].Signature == nil {
		t.Fatalf("first item = %+v", res.Items[0])
	}
	if res.Items[0].Signature.Model != "claude-opus-5-5" {
		t.Fatalf("model = %q", res.Items[0].Signature.Model)
	}
	if res.Items[1].Label != "#2" || res.Items[1].Error == "" {
		t.Fatalf("second item = %+v", res.Items[1])
	}
	if res.Items[2].Error == "" {
		t.Fatalf("third item = %+v", res.Items[2])
	}
}
