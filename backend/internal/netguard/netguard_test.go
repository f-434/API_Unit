package netguard

import (
	"net/http"
	"net/url"
	"testing"
)

func TestCheckURL(t *testing.T) {
	Configure(false)
	defer Configure(false)
	cases := []struct {
		url     string
		wantErr bool
	}{
		{"https://api.openai.com/v1/chat/completions", false},
		{"http://api.openai.com/v1/chat/completions", true},
		{"http://127.0.0.1:8080/v1/chat/completions", false},
		{"http://localhost:8788/v1/models", false},
		{"http://192.168.1.10:8080/v1", false},
		{"http://10.0.0.5/v1", false},
		{"ftp://example.com/file", true},
	}
	for _, c := range cases {
		if err := CheckURL(c.url); (err != nil) != c.wantErr {
			t.Fatalf("CheckURL(%q) err=%v, wantErr=%v", c.url, err, c.wantErr)
		}
	}
}

func TestCheckURLAllowed(t *testing.T) {
	Configure(true)
	defer Configure(false)
	if err := CheckURL("http://api.example.com/v1"); err != nil {
		t.Fatalf("显式放行后仍被拒绝: %v", err)
	}
}

func TestCheckFetchURL(t *testing.T) {
	if err := CheckFetchURL("http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatal("应拒绝云元数据地址")
	}
	if err := CheckFetchURL("https://example.com/a.png"); err != nil {
		t.Fatalf("正常图片地址被拒绝: %v", err)
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestSameHostDefaultPorts(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://api.example.com/x", "https://api.example.com:443/y", true},
		{"http://api.example.com/x", "http://api.example.com:80/y", true},
		{"https://api.example.com:80/x", "https://api.example.com/y", false},
		{"https://api.example.com/x", "https://other.example.com/y", false},
	}
	for _, c := range cases {
		if got := SameHost(mustURL(t, c.a), mustURL(t, c.b)); got != c.want {
			t.Errorf("SameHost(%q,%q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestGuardRedirectRejectsDowngrade(t *testing.T) {
	guard := GuardRedirect(func(string) error { return nil }, false)
	via := []*http.Request{{URL: mustURL(t, "https://api.example.com/v1/chat")}}
	req := &http.Request{URL: mustURL(t, "http://api.example.com/v1/chat")}
	if err := guard(req, via); err == nil {
		t.Fatal("HTTPS 降级到 HTTP 应被拒绝")
	}
}

func TestGuardRedirectBlocksCrossHost(t *testing.T) {
	guard := GuardRedirect(func(string) error { return nil }, false)
	via := []*http.Request{{URL: mustURL(t, "https://api.example.com/v1/chat")}}
	req := &http.Request{URL: mustURL(t, "https://evil.example.com/v1/chat")}
	if err := guard(req, via); err != http.ErrUseLastResponse {
		t.Fatalf("跨主机重定向应返回 ErrUseLastResponse，得到 %v", err)
	}
}
