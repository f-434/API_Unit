package config

import (
	"os"
	"path/filepath"
	"strings"
)

// loadDotEnv 为本地直接运行（go run ./cmd/server 或 ./apiunit）补充 .env 配置。
// 只有未在进程环境变量中出现的键才会从文件读取，因此 Docker/systemd 注入的
// 环境变量始终优先；容器内不包含 .env，部署行为不受影响。
// 返回实际加载的文件路径，未加载时为空。
func loadDotEnv() string {
	if path := strings.TrimSpace(os.Getenv("APIUNIT_ENV_FILE")); path != "" {
		if loadEnvFile(path) {
			return path
		}
		return ""
	}
	// 依次查找当前目录与上级目录，兼容在项目根目录或 backend/ 下启动。
	candidates := []string{
		".env",
		filepath.Join("..", ".env"),
		filepath.Join("..", "..", ".env"),
	}
	for _, candidate := range candidates {
		if loadEnvFile(candidate) {
			return candidate
		}
	}
	return ""
}

// loadEnvFile 解析 KEY=VALUE 文件；注释、空行与 export 前缀会被忽略。
// 已存在的环境变量不覆盖，空值视为未设置。
func loadEnvFile(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		// 逐行处理时去掉可能存在的 UTF-8 BOM 与 Windows 回车符。
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if len(value) >= 2 {
			if (value[0] == '"' && value[len(value)-1] == '"') || (value[0] == '\'' && value[len(value)-1] == '\'') {
				value = value[1 : len(value)-1]
			}
		}
		if key == "" || value == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		_ = os.Setenv(key, value)
	}
	return true
}
