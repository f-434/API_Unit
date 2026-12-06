package claudesignature

import (
	"strings"
	"testing"
)

func TestPromptMakerCustomRotation(t *testing.T) {
	maker := newPromptMaker([]string{" alpha ", "", "beta"})
	if len(maker.custom) != 2 {
		t.Fatalf("custom = %+v", maker.custom)
	}
	for i := 1; i <= 4; i++ {
		prompt := maker.next(i)
		want := "alpha"
		if i%2 == 0 {
			want = "beta"
		}
		if !strings.Contains(prompt, want) {
			t.Fatalf("request %d prompt = %q, want %q", i, prompt, want)
		}
		if !strings.Contains(prompt, "request") {
			t.Fatalf("request %d prompt missing marker: %q", i, prompt)
		}
	}
}
