package scheduler

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"apiunit/internal/store"
)

const emailSettingsKey = "notify.email"

// EmailConfig 是保存在 settings 表（加密）里的邮件服务配置。
type EmailConfig struct {
	Enabled  bool     `json:"enabled"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security string   `json:"security"` // ssl | starttls | none
	Username string   `json:"username"`
	Password string   `json:"password,omitempty"`
	From     string   `json:"from"`
	To       []string `json:"to"`
	// SiteURL 是 API Unit 的外部访问地址，用于生成邮件中的测试报告直达链接。
	SiteURL string `json:"siteUrl,omitempty"`
}

// EmailConfigView 是返回给前端的脱敏配置。
type EmailConfigView struct {
	Enabled     bool     `json:"enabled"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Security    string   `json:"security"`
	Username    string   `json:"username"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	SiteURL     string   `json:"siteUrl"`
	HasPassword bool     `json:"hasPassword"`
}

func DefaultEmailConfig() EmailConfig {
	return EmailConfig{Port: 465, Security: "ssl", To: []string{}}
}

func normalizeEmailConfig(c *EmailConfig) error {
	c.Host = strings.TrimSpace(c.Host)
	if strings.ContainsAny(c.Host, " \t\r\n") {
		return fmt.Errorf("SMTP 主机名无效")
	}
	c.Security = strings.ToLower(strings.TrimSpace(c.Security))
	if c.Security == "" {
		c.Security = "ssl"
	}
	switch c.Security {
	case "ssl", "starttls", "none":
	default:
		return fmt.Errorf("加密方式只能是 ssl、starttls 或 none")
	}
	if c.Port == 0 {
		switch c.Security {
		case "ssl":
			c.Port = 465
		case "starttls":
			c.Port = 587
		default:
			c.Port = 25
		}
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("SMTP 端口无效")
	}
	c.Username = strings.TrimSpace(c.Username)
	c.SiteURL = strings.TrimSpace(c.SiteURL)
	if c.SiteURL != "" {
		u, err := url.Parse(c.SiteURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("站点访问地址必须是 http:// 或 https:// 地址")
		}
		// 报告链接需要拼在站点根路径后，去掉 query 与 fragment 避免生成错误地址。
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		c.SiteURL = strings.TrimRight(u.String(), "/")
	}
	c.From = strings.TrimSpace(c.From)
	if strings.ContainsAny(c.From, "\r\n") {
		return fmt.Errorf("发件人地址无效")
	}
	if c.From != "" {
		addr, err := mail.ParseAddress(c.From)
		if err != nil || strings.ContainsAny(addr.Address, "\r\n") {
			return fmt.Errorf("发件人地址无效: %s", c.From)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(c.To))
	for _, raw := range c.To {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		addr, err := mail.ParseAddress(raw)
		if err != nil || strings.ContainsAny(raw, "\r\n") {
			return fmt.Errorf("收件人地址无效: %s", raw)
		}
		key := strings.ToLower(addr.Address)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, addr.Address)
	}
	if len(out) > 50 {
		return fmt.Errorf("收件人不能超过 50 个")
	}
	c.To = out
	if c.Enabled {
		if err := requireEmailConfig(*c); err != nil {
			return err
		}
	}
	return nil
}

func requireEmailConfig(c EmailConfig) error {
	if strings.TrimSpace(c.Host) == "" {
		return fmt.Errorf("请填写 SMTP 主机")
	}
	if strings.TrimSpace(c.From) == "" {
		return fmt.Errorf("请填写发件人")
	}
	if len(c.To) == 0 {
		return fmt.Errorf("请至少填写一个收件人")
	}
	return nil
}

func LoadEmailConfig(st *store.Store) (EmailConfig, error) {
	cfg := DefaultEmailConfig()
	raw, err := st.GetSecretSetting(emailSettingsKey)
	if err != nil {
		return cfg, err
	}
	if strings.TrimSpace(raw) == "" {
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("解析邮件配置失败: %w", err)
	}
	if cfg.Security == "" {
		cfg.Security = "ssl"
	}
	if cfg.Port == 0 {
		cfg.Port = 465
	}
	if cfg.To == nil {
		cfg.To = []string{}
	}
	return cfg, nil
}

func SaveEmailConfig(st *store.Store, cfg EmailConfig) error {
	if err := normalizeEmailConfig(&cfg); err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return st.SetSecretSetting(emailSettingsKey, string(raw))
}

func MaskEmailConfig(cfg EmailConfig) EmailConfigView {
	return EmailConfigView{
		Enabled: cfg.Enabled, Host: cfg.Host, Port: cfg.Port, Security: cfg.Security,
		Username: cfg.Username, From: cfg.From, To: append([]string{}, cfg.To...),
		SiteURL: cfg.SiteURL, HasPassword: cfg.Password != "",
	}
}

// MergeEmailPassword 在保存时允许密码留空表示保持原值，clearPassword 则显式清空。
func MergeEmailPassword(incoming *EmailConfig, existing EmailConfig, clearPassword bool) {
	if clearPassword {
		incoming.Password = ""
		return
	}
	pwd := strings.TrimSpace(incoming.Password)
	if pwd == "" || pwd == "****" {
		incoming.Password = existing.Password
	}
}

func emailAddress(raw string) string {
	if addr, err := mail.ParseAddress(raw); err == nil {
		return addr.Address
	}
	return strings.TrimSpace(raw)
}

// SendEmail 通过配置好的 SMTP 服务发送 HTML + 纯文本邮件。
func SendEmail(ctx context.Context, cfg EmailConfig, subject, htmlBody, textBody string) error {
	if err := normalizeEmailConfig(&cfg); err != nil {
		return err
	}
	if err := requireEmailConfig(cfg); err != nil {
		return err
	}
	fromAddr := emailAddress(cfg.From)
	message := buildEmailMessage(cfg, fromAddr, subject, htmlBody, textBody)
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	tlsCfg := &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	var err error
	if cfg.Security == "ssl" {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsCfg}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 失败: %w", err)
	}
	defer conn.Close()
	// ctx 取消时主动关闭连接，避免 SSL/SMTP 会话继续阻塞或误发邮件。
	connDone := make(chan struct{})
	defer close(connDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-connDone:
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("SMTP 握手失败: %w", err)
	}
	defer client.Close()
	if cfg.Security == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("SMTP 服务器不支持 STARTTLS")
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("SMTP STARTTLS 失败: %w", err)
		}
	}
	if cfg.Username != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("SMTP 认证失败: %w", err)
		}
	}
	if err := client.Mail(fromAddr); err != nil {
		return fmt.Errorf("SMTP MAIL FROM 失败: %w", err)
	}
	for _, to := range cfg.To {
		if err := client.Rcpt(emailAddress(to)); err != nil {
			return fmt.Errorf("SMTP RCPT TO 失败: %w", err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA 失败: %w", err)
	}
	if _, err := w.Write(message); err != nil {
		_ = w.Close()
		return fmt.Errorf("写入邮件内容失败: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("发送邮件失败: %w", err)
	}
	return client.Quit()
}

func SendTestEmail(ctx context.Context, cfg EmailConfig) error {
	subject := "API Unit 邮件服务测试"
	text := "这是一封来自 API Unit 的测试邮件，说明邮件服务配置可用。"
	html := "<p>这是一封来自 <b>API Unit</b> 的测试邮件，说明邮件服务配置可用。</p>"
	return SendEmail(ctx, cfg, subject, html, text)
}

func buildEmailMessage(cfg EmailConfig, fromAddr, subject, htmlBody, textBody string) []byte {
	subject = strings.NewReplacer("\r", " ", "\n", " ").Replace(subject)
	boundary := fmt.Sprintf("apiunit-%d", time.Now().UnixNano())
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", cfg.From)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(cfg.To, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("UTF-8", subject))
	fmt.Fprintf(&b, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", boundary)
	if strings.TrimSpace(textBody) == "" {
		textBody = strings.TrimSpace(htmlBody)
	}
	writeEmailPart(&b, boundary, "text/plain; charset=UTF-8", textBody)
	writeEmailPart(&b, boundary, "text/html; charset=UTF-8", htmlBody)
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes()
}

func writeEmailPart(b *bytes.Buffer, boundary, contentType, body string) {
	fmt.Fprintf(b, "--%s\r\n", boundary)
	fmt.Fprintf(b, "Content-Type: %s\r\n", contentType)
	b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	for len(encoded) > 76 {
		b.WriteString(encoded[:76])
		b.WriteString("\r\n")
		encoded = encoded[76:]
	}
	if encoded != "" {
		b.WriteString(encoded)
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
}
