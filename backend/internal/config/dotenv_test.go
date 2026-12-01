package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvFileParsesAndKeepsExistingEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	body := "\ufeff# 注释行\n\nexport APIUNIT_TEST_DOTENV_EXPORT=\"带引号\"\nAPIUNIT_TEST_DOTENV_PLAIN=value\nAPIUNIT_TEST_DOTENV_EXISTING=file\nAPIUNIT_TEST_DOTENV_EMPTY=\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APIUNIT_TEST_DOTENV_EXISTING", "env")
	t.Cleanup(func() { os.Unsetenv("APIUNIT_TEST_DOTENV_EXPORT"); os.Unsetenv("APIUNIT_TEST_DOTENV_PLAIN") })

	if !loadEnvFile(path) {
		t.Fatal("loadEnvFile 应返回 true")
	}
	if got := os.Getenv("APIUNIT_TEST_DOTENV_PLAIN"); got != "value" {
		t.Errorf("普通值 = %q, 期望 value", got)
	}
	if got := os.Getenv("APIUNIT_TEST_DOTENV_EXPORT"); got != "带引号" {
		t.Errorf("export/引号值 = %q, 期望 带引号", got)
	}
	if got := os.Getenv("APIUNIT_TEST_DOTENV_EXISTING"); got != "env" {
		t.Errorf("已存在的环境变量被覆盖为 %q", got)
	}
	if _, ok := os.LookupEnv("APIUNIT_TEST_DOTENV_EMPTY"); ok {
		t.Error("空值不应写入环境变量")
	}
}

func TestLoadDotEnvSearchesParentDir(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("APIUNIT_TEST_DOTENV_PARENT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "backend")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(child)
	t.Cleanup(func() { os.Unsetenv("APIUNIT_TEST_DOTENV_PARENT") })

	if got := loadDotEnv(); got != filepath.Join("..", ".env") {
		t.Fatalf("loadDotEnv = %q, 期望上级目录的 .env", got)
	}
	if got := os.Getenv("APIUNIT_TEST_DOTENV_PARENT"); got != "1" {
		t.Fatalf("上级 .env 未生效, 得到 %q", got)
	}
}
