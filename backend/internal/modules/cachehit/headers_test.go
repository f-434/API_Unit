package cachehit

import (
	"net/http"
	"testing"
)

func TestRawResponseHeadersPreservesAllFields(t *testing.T) {
	h := http.Header{
		"X-Region":     {"us-east-1"},
		"X-Multi":      {"first", "second"},
		"Content-Type": {"application/json"},
	}
	want := "Content-Type: application/json\r\n" +
		"X-Multi: first\r\n" +
		"X-Multi: second\r\n" +
		"X-Region: us-east-1\r\n"
	if got := rawResponseHeaders(h); got != want {
		t.Fatalf("rawResponseHeaders = %q, want %q", got, want)
	}
	if got := rawResponseHeaders(nil); got != "" {
		t.Fatalf("nil headers = %q, want empty", got)
	}
}
