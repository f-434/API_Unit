package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLoadPasswordFileErrors 验证 AUTH_PASSWORD_FILE 读取失败或为空时返回错误，
// 避免静默关闭鉴权。
func TestLoadPasswordFileErrors(t *testing.T) {
	t.Setenv("AUTH_PASSWORD", "")
	t.Setenv("AUTH_PASSWORD_FILE", filepath.Join(t.TempDir(), "missing"))
	if _, err := loadPassword(); err == nil {
		t.Fatal("文件不存在时应返回错误")
	}

	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_PASSWORD_FILE", empty)
	if _, err := loadPassword(); err == nil {
		t.Fatal("文件内容为空时应返回错误")
	}

	valid := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(valid, []byte("s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AUTH_PASSWORD_FILE", valid)
	got, err := loadPassword()
	if err != nil || got != "s3cret" {
		t.Fatalf("loadPassword() = %q, %v", got, err)
	}
}
