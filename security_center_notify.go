package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	securityNotifySettingsKey      = "security_notify_settings_v1"
	defaultSecurityMailSubjectPref = "[SSH Gateway Security]"
)

type SecurityNotifyTriggers struct {
	OnNewCriticalHigh bool   `json:"on_new_critical_high"`
	OnAnyNewRisk      bool   `json:"on_any_new_risk"`
	OnInspectFailed   bool   `json:"on_inspect_failed"`
	OnRemediationDone bool   `json:"on_remediation_done"`
	DedupMode         string `json:"dedup_mode"` // "state_change" | "every_run"
}

type SecurityWebhookConfigView struct {
	Enabled   bool   `json:"enabled"`
	Provider  string `json:"provider"` // "wecom" | "feishu" | "dingtalk" | "slack" | "custom"
	URL       string `json:"url"`
	HasSecret bool   `json:"has_secret"`
}

type SecurityWebhookConfigInput struct {
	Enabled     bool   `json:"enabled"`
	Provider    string `json:"provider"`
	URL         string `json:"url"`
	Secret      string `json:"secret,omitempty"`
	ClearSecret bool   `json:"clear_secret,omitempty"`
}

type SecuritySMTPConfigView struct {
	Enabled            bool     `json:"enabled"`
	Host               string   `json:"host"`
	Port               int      `json:"port"`
	TLSMode            string   `json:"tls_mode"` // "implicit_tls" | "starttls" | "none"
	InsecureSkipVerify bool     `json:"insecure_skip_verify"`
	Username           string   `json:"username"`
	HasPassword        bool     `json:"has_password"`
	From               string   `json:"from"`
	To                 []string `json:"to"`
	SubjectPrefix      string   `json:"subject_prefix"`
}

type SecuritySMTPConfigInput struct {
	Enabled            bool     `json:"enabled"`
	Host               string   `json:"host"`
	Port               int      `json:"port"`
	TLSMode            string   `json:"tls_mode"`
	InsecureSkipVerify bool     `json:"insecure_skip_verify"`
	Username           string   `json:"username"`
	Password           string   `json:"password,omitempty"`
	ClearPassword      bool     `json:"clear_password,omitempty"`
	From               string   `json:"from"`
	To                 []string `json:"to"`
	SubjectPrefix      string   `json:"subject_prefix"`
}

type SecurityNotificationSettingsView struct {
	Triggers SecurityNotifyTriggers    `json:"triggers"`
	Webhook  SecurityWebhookConfigView `json:"webhook"`
	SMTP     SecuritySMTPConfigView    `json:"smtp"`
}

type SecurityNotificationSettingsInput struct {
	Triggers SecurityNotifyTriggers     `json:"triggers"`
	Webhook  SecurityWebhookConfigInput `json:"webhook"`
	SMTP     SecuritySMTPConfigInput    `json:"smtp"`
}

type SecurityNotificationRecord struct {
	ID        string `json:"id"`
	EventType string `json:"event_type"` // "risk_alert" | "inspect_failed" | "remediation_done" | "test"
	Channel   string `json:"channel"`    // "webhook" | "smtp"
	Status    string `json:"status"`     // "sent" | "failed"
	Title     string `json:"title"`
	Summary   string `json:"summary,omitempty"`
	Error     string `json:"error,omitempty"`
	CreatedAt string `json:"created_at"`
}

type storedSecurityWebhook struct {
	Enabled   bool   `json:"enabled"`
	Provider  string `json:"provider"`
	URLEnc    string `json:"url_enc,omitempty"`
	SecretEnc string `json:"secret_enc,omitempty"`
}

type storedSecuritySMTP struct {
	Enabled            bool     `json:"enabled"`
	Host               string   `json:"host"`
	Port               int      `json:"port"`
	TLSMode            string   `json:"tls_mode"`
	InsecureSkipVerify bool     `json:"insecure_skip_verify"`
	Username           string   `json:"username"`
	PasswordEnc        string   `json:"password_enc,omitempty"`
	From               string   `json:"from"`
	To                 []string `json:"to"`
	SubjectPrefix      string   `json:"subject_prefix"`
}

type storedSecurityNotifySettings struct {
	Triggers SecurityNotifyTriggers `json:"triggers"`
	Webhook  storedSecurityWebhook  `json:"webhook"`
	SMTP     storedSecuritySMTP     `json:"smtp"`
}

type resolvedSecurityWebhook struct {
	Enabled  bool
	Provider string
	URL      string
	Secret   string
}

type resolvedSecuritySMTP struct {
	Enabled            bool
	Host               string
	Port               int
	TLSMode            string
	InsecureSkipVerify bool
	Username           string
	Password           string
	From               string
	To                 []string
	SubjectPrefix      string
}

type resolvedSecurityNotifySettings struct {
	Triggers SecurityNotifyTriggers
	Webhook  resolvedSecurityWebhook
	SMTP     resolvedSecuritySMTP
}

type securityAlertPayload struct {
	EventType    string            `json:"event"`
	Title        string            `json:"title"`
	Summary      string            `json:"summary"`
	PlainBody    string            `json:"-"`
	MarkdownBody string            `json:"-"`
	TriggerType  string            `json:"trigger_type,omitempty"`
	PolicyName   string            `json:"policy_name,omitempty"`
	Timestamp    string            `json:"timestamp"`
	Counts       map[string]int    `json:"counts,omitempty"`
	Findings     []SecurityFinding `json:"findings,omitempty"`
	FailedAssets []string          `json:"failed_assets,omitempty"`
}

func defaultSecurityNotifyStored() storedSecurityNotifySettings {
	return storedSecurityNotifySettings{
		Triggers: SecurityNotifyTriggers{
			OnNewCriticalHigh: true,
			OnAnyNewRisk:      false,
			OnInspectFailed:   true,
			OnRemediationDone: false,
			DedupMode:         "state_change",
		},
		Webhook: storedSecurityWebhook{
			Enabled:  false,
			Provider: "wecom",
		},
		SMTP: storedSecuritySMTP{
			Enabled:       false,
			Port:          465,
			TLSMode:       "implicit_tls",
			To:            []string{},
			SubjectPrefix: defaultSecurityMailSubjectPref,
		},
	}
}

func normalizeNotifyDedupMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "state_change":
		return "state_change", nil
	case "every_run":
		return "every_run", nil
	default:
		return "", fail(400, "通知去重策略无效")
	}
}

func normalizeWebhookProvider(p string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", "wecom":
		return "wecom", nil
	case "feishu":
		return "feishu", nil
	case "dingtalk":
		return "dingtalk", nil
	case "slack":
		return "slack", nil
	case "custom":
		return "custom", nil
	default:
		return "", fail(400, "Webhook 平台类型无效")
	}
}

func normalizeSMTPTLSMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "implicit_tls":
		return "implicit_tls", nil
	case "starttls":
		return "starttls", nil
	case "none":
		return "none", nil
	default:
		return "", fail(400, "SMTP TLS 模式无效")
	}
}

func defaultSMTPPortForMode(mode string) int {
	switch mode {
	case "starttls":
		return 587
	case "none":
		return 25
	default:
		return 465
	}
}

func validateWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 1024 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\r\n") {
		return "", fail(400, "Webhook URL 长度或编码无效")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return "", fail(400, "Webhook URL 必须为不含基础认证账号的 HTTP 或 HTTPS 地址")
	}
	return u.String(), nil
}

func validateEmailAddress(raw string, label string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 320 || !utf8.ValidString(trimmed) || strings.ContainsAny(trimmed, "\r\n") {
		return "", fail(400, label+"格式无效")
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil || parsed.Address == "" || strings.ContainsAny(parsed.Address, "\r\n ") {
		return "", fail(400, label+"格式无效："+trimmed)
	}
	return trimmed, nil
}

func (s *Store) encryptSecurityNotifySecret(slot, plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plain), []byte("security_notify:"+slot))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Store) decryptSecurityNotifySecret(slot, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("安全通知密钥数据损坏")
	}
	n := aead.NonceSize()
	if len(raw) < n {
		return "", fmt.Errorf("安全通知密钥数据损坏")
	}
	plain, err := aead.Open(nil, raw[:n], raw[n:], []byte("security_notify:"+slot))
	if err != nil {
		return "", fmt.Errorf("无法解密安全通知密钥")
	}
	defer clear(plain)
	return string(plain), nil
}

func (s *Store) loadStoredSecurityNotifySettings(ctx context.Context) (storedSecurityNotifySettings, error) {
	out := defaultSecurityNotifyStored()
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name=?`, securityNotifySettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("安全通知配置损坏")
	}
	if out.Triggers.DedupMode == "" {
		out.Triggers.DedupMode = "state_change"
	}
	if out.Webhook.Provider == "" {
		out.Webhook.Provider = "wecom"
	}
	if out.SMTP.TLSMode == "" {
		out.SMTP.TLSMode = "implicit_tls"
	}
	if out.SMTP.Port <= 0 {
		out.SMTP.Port = defaultSMTPPortForMode(out.SMTP.TLSMode)
	}
	if out.SMTP.To == nil {
		out.SMTP.To = []string{}
	}
	if strings.TrimSpace(out.SMTP.SubjectPrefix) == "" {
		out.SMTP.SubjectPrefix = defaultSecurityMailSubjectPref
	}
	return out, nil
}

func (s *Store) countEnabledSecurityNotifyChannels(ctx context.Context) int {
	stored, err := s.loadStoredSecurityNotifySettings(ctx)
	if err != nil {
		return 0
	}
	cnt := 0
	if stored.Webhook.Enabled {
		cnt++
	}
	if stored.SMTP.Enabled {
		cnt++
	}
	return cnt
}

func (s *Store) resolveSecurityNotifyFromStored(stored storedSecurityNotifySettings) (resolvedSecurityNotifySettings, error) {
	webhookURL, err := s.decryptSecurityNotifySecret("webhook_url", stored.Webhook.URLEnc)
	if err != nil {
		return resolvedSecurityNotifySettings{}, err
	}
	webhookSecret, err := s.decryptSecurityNotifySecret("webhook_secret", stored.Webhook.SecretEnc)
	if err != nil {
		return resolvedSecurityNotifySettings{}, err
	}
	smtpPass, err := s.decryptSecurityNotifySecret("smtp_password", stored.SMTP.PasswordEnc)
	if err != nil {
		return resolvedSecurityNotifySettings{}, err
	}
	return resolvedSecurityNotifySettings{
		Triggers: stored.Triggers,
		Webhook: resolvedSecurityWebhook{
			Enabled:  stored.Webhook.Enabled,
			Provider: stored.Webhook.Provider,
			URL:      webhookURL,
			Secret:   webhookSecret,
		},
		SMTP: resolvedSecuritySMTP{
			Enabled:            stored.SMTP.Enabled,
			Host:               stored.SMTP.Host,
			Port:               stored.SMTP.Port,
			TLSMode:            stored.SMTP.TLSMode,
			InsecureSkipVerify: stored.SMTP.InsecureSkipVerify,
			Username:           stored.SMTP.Username,
			Password:           smtpPass,
			From:               stored.SMTP.From,
			To:                 append([]string(nil), stored.SMTP.To...),
			SubjectPrefix:      stored.SMTP.SubjectPrefix,
		},
	}, nil
}

func (s *Store) loadResolvedSecurityNotifySettings(ctx context.Context) (resolvedSecurityNotifySettings, error) {
	stored, err := s.loadStoredSecurityNotifySettings(ctx)
	if err != nil {
		return resolvedSecurityNotifySettings{}, err
	}
	return s.resolveSecurityNotifyFromStored(stored)
}

func (s *Store) GetSecurityNotificationSettings(ctx context.Context) (SecurityNotificationSettingsView, error) {
	if s.MasterPasswordStatus().Locked {
		return SecurityNotificationSettingsView{}, ErrMasterLocked
	}
	stored, err := s.loadStoredSecurityNotifySettings(ctx)
	if err != nil {
		return SecurityNotificationSettingsView{}, err
	}
	webhookURL, err := s.decryptSecurityNotifySecret("webhook_url", stored.Webhook.URLEnc)
	if err != nil {
		return SecurityNotificationSettingsView{}, err
	}
	return SecurityNotificationSettingsView{
		Triggers: stored.Triggers,
		Webhook: SecurityWebhookConfigView{
			Enabled:   stored.Webhook.Enabled,
			Provider:  stored.Webhook.Provider,
			URL:       webhookURL,
			HasSecret: stored.Webhook.SecretEnc != "",
		},
		SMTP: SecuritySMTPConfigView{
			Enabled:            stored.SMTP.Enabled,
			Host:               stored.SMTP.Host,
			Port:               stored.SMTP.Port,
			TLSMode:            stored.SMTP.TLSMode,
			InsecureSkipVerify: stored.SMTP.InsecureSkipVerify,
			Username:           stored.SMTP.Username,
			HasPassword:        stored.SMTP.PasswordEnc != "",
			From:               stored.SMTP.From,
			To:                 append([]string(nil), stored.SMTP.To...),
			SubjectPrefix:      stored.SMTP.SubjectPrefix,
		},
	}, nil
}

func (s *Store) buildValidatedSecurityNotifySettings(ctx context.Context, in SecurityNotificationSettingsInput) (storedSecurityNotifySettings, resolvedSecurityNotifySettings, error) {
	if s.MasterPasswordStatus().Locked {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, ErrMasterLocked
	}
	current, err := s.loadStoredSecurityNotifySettings(ctx)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}

	dedupMode, err := normalizeNotifyDedupMode(in.Triggers.DedupMode)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}
	triggers := SecurityNotifyTriggers{
		OnNewCriticalHigh: in.Triggers.OnNewCriticalHigh,
		OnAnyNewRisk:      in.Triggers.OnAnyNewRisk,
		OnInspectFailed:   in.Triggers.OnInspectFailed,
		OnRemediationDone: in.Triggers.OnRemediationDone,
		DedupMode:         dedupMode,
	}

	// Webhook validation & encryption
	provider, err := normalizeWebhookProvider(in.Webhook.Provider)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}
	cleanURL, err := validateWebhookURL(in.Webhook.URL)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}
	if in.Webhook.Enabled && cleanURL == "" {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "启用 Webhook 通知时必须填写有效的 Webhook URL")
	}
	urlEnc, err := s.encryptSecurityNotifySecret("webhook_url", cleanURL)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}

	secretEnc := current.Webhook.SecretEnc
	if in.Webhook.ClearSecret {
		secretEnc = ""
	} else if sec := strings.TrimSpace(in.Webhook.Secret); sec != "" {
		if len(sec) > 512 || !utf8.ValidString(sec) || strings.ContainsAny(sec, "\r\n") {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "Webhook 签名密钥格式无效")
		}
		secretEnc, err = s.encryptSecurityNotifySecret("webhook_secret", sec)
		if err != nil {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
		}
	}

	// SMTP validation & encryption
	tlsMode, err := normalizeSMTPTLSMode(in.SMTP.TLSMode)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}
	port := in.SMTP.Port
	if port == 0 {
		port = defaultSMTPPortForMode(tlsMode)
	}
	if port < 1 || port > 65535 {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "SMTP 端口必须在 1～65535 之间")
	}
	smtpHost := strings.TrimSpace(in.SMTP.Host)
	if len(smtpHost) > 255 || !utf8.ValidString(smtpHost) || strings.ContainsAny(smtpHost, " \t\r\n/\\") {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "SMTP 服务器地址无效")
	}
	smtpUser := strings.TrimSpace(in.SMTP.Username)
	if len(smtpUser) > 320 || !utf8.ValidString(smtpUser) || strings.ContainsAny(smtpUser, "\r\n") {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "SMTP 用户名无效")
	}
	fromAddr, err := validateEmailAddress(in.SMTP.From, "发件人邮箱")
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}
	rawRecipients := cleanStringList(in.SMTP.To)
	if len(rawRecipients) > 32 {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "收件人邮箱最多支持 32 个")
	}
	recipients := make([]string, 0, len(rawRecipients))
	for _, rcpt := range rawRecipients {
		validRcpt, rcptErr := validateEmailAddress(rcpt, "收件人邮箱")
		if rcptErr != nil {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, rcptErr
		}
		if validRcpt != "" {
			recipients = append(recipients, validRcpt)
		}
	}
	subjPrefix := strings.TrimSpace(in.SMTP.SubjectPrefix)
	if subjPrefix == "" {
		subjPrefix = defaultSecurityMailSubjectPref
	}
	if len(subjPrefix) > 96 || !utf8.ValidString(subjPrefix) || strings.ContainsAny(subjPrefix, "\r\n") {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "邮件主题前缀长度不能超过 96 字节且不能包含换行")
	}

	if in.SMTP.Enabled {
		if smtpHost == "" {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "启用 SMTP 邮件通知时必须填写 SMTP 服务器地址")
		}
		if fromAddr == "" {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "启用 SMTP 邮件通知时必须填写发件人邮箱")
		}
		if len(recipients) == 0 {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "启用 SMTP 邮件通知时请至少填写一个收件人邮箱")
		}
	}

	passEnc := current.SMTP.PasswordEnc
	if in.SMTP.ClearPassword {
		passEnc = ""
	} else if pwd := in.SMTP.Password; pwd != "" {
		if len(pwd) > 512 || !utf8.ValidString(pwd) || strings.ContainsAny(pwd, "\r\n") {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, fail(400, "SMTP 密码格式无效")
		}
		passEnc, err = s.encryptSecurityNotifySecret("smtp_password", pwd)
		if err != nil {
			return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
		}
	}

	next := storedSecurityNotifySettings{
		Triggers: triggers,
		Webhook: storedSecurityWebhook{
			Enabled:   in.Webhook.Enabled,
			Provider:  provider,
			URLEnc:    urlEnc,
			SecretEnc: secretEnc,
		},
		SMTP: storedSecuritySMTP{
			Enabled:            in.SMTP.Enabled,
			Host:               smtpHost,
			Port:               port,
			TLSMode:            tlsMode,
			InsecureSkipVerify: in.SMTP.InsecureSkipVerify,
			Username:           smtpUser,
			PasswordEnc:        passEnc,
			From:               fromAddr,
			To:                 recipients,
			SubjectPrefix:      subjPrefix,
		},
	}
	resolved, err := s.resolveSecurityNotifyFromStored(next)
	if err != nil {
		return storedSecurityNotifySettings{}, resolvedSecurityNotifySettings{}, err
	}
	return next, resolved, nil
}

func (s *Store) SaveSecurityNotificationSettings(ctx context.Context, in SecurityNotificationSettingsInput) (SecurityNotificationSettingsView, error) {
	next, _, err := s.buildValidatedSecurityNotifySettings(ctx, in)
	if err != nil {
		return SecurityNotificationSettingsView{}, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return SecurityNotificationSettingsView{}, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings(name, value) VALUES(?, ?)
ON CONFLICT(name) DO UPDATE SET value=excluded.value`, securityNotifySettingsKey, raw)
	if err != nil {
		return SecurityNotificationSettingsView{}, err
	}
	return s.GetSecurityNotificationSettings(ctx)
}

func (s *Store) getNotifyState(ctx context.Context, key string) string {
	var val string
	_ = s.db.QueryRowContext(ctx, `SELECT state_value FROM security_notify_states WHERE state_key=?`, key).Scan(&val)
	return val
}

func (s *Store) setNotifyState(ctx context.Context, key, val string) {
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.ExecContext(ctx, `INSERT INTO security_notify_states(state_key, state_value, updated_at)
VALUES(?, ?, ?) ON CONFLICT(state_key) DO UPDATE SET state_value=excluded.state_value, updated_at=excluded.updated_at`, key, val, now)
}

func (s *Store) deleteNotifyState(ctx context.Context, key string) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM security_notify_states WHERE state_key=?`, key)
}

func (s *Store) recordSecurityNotification(ctx context.Context, eventType, channel, status, title, summary, errMsg string) SecurityNotificationRecord {
	rec := SecurityNotificationRecord{
		ID:        "ntf-" + uuid.NewString()[:12],
		EventType: eventType,
		Channel:   channel,
		Status:    status,
		Title:     truncateString(strings.TrimSpace(title), 240),
		Summary:   truncateString(strings.TrimSpace(summary), 500),
		Error:     truncateString(strings.TrimSpace(errMsg), 500),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	_, _ = s.db.ExecContext(ctx, `INSERT INTO security_notifications(id, event_type, channel, status, title, summary, error, created_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?)`, rec.ID, rec.EventType, rec.Channel, rec.Status, rec.Title, rec.Summary, rec.Error, rec.CreatedAt)
	// Keep history bounded to latest 200 entries.
	_, _ = s.db.ExecContext(ctx, `DELETE FROM security_notifications WHERE id NOT IN (SELECT id FROM security_notifications ORDER BY created_at DESC LIMIT 200)`)
	return rec
}

func (s *Store) ListSecurityNotifications(ctx context.Context, limit int) ([]SecurityNotificationRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, event_type, channel, status, title, summary, error, created_at
FROM security_notifications ORDER BY created_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecurityNotificationRecord{}
	for rows.Next() {
		var item SecurityNotificationRecord
		if err := rows.Scan(&item.ID, &item.EventType, &item.Channel, &item.Status, &item.Title, &item.Summary, &item.Error, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func redactNotifyError(err error, cfg resolvedSecurityNotifySettings) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, secret := range []string{cfg.Webhook.Secret, cfg.SMTP.Password} {
		if len(secret) >= 3 {
			msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
		}
	}
	if cfg.Webhook.URL != "" {
		if u, parseErr := url.Parse(cfg.Webhook.URL); parseErr == nil {
			if u.RawQuery != "" {
				msg = strings.ReplaceAll(msg, u.RawQuery, "token=[REDACTED]")
			}
			msg = strings.ReplaceAll(msg, cfg.Webhook.URL, u.Scheme+"://"+u.Host+"/[REDACTED]")
		}
	}
	clean, _ := redactSensitiveText(msg)
	return clean
}

// Webhook Delivery Engine

func sendSecurityWebhook(ctx context.Context, cfg resolvedSecurityWebhook, payload securityAlertPayload) error {
	if strings.TrimSpace(cfg.URL) == "" {
		return fail(400, "Webhook URL 不能为空")
	}
	targetURL := cfg.URL
	var bodyBytes []byte
	headers := map[string]string{
		"Content-Type":        "application/json; charset=utf-8",
		"User-Agent":          "SSH-Gateway-SecurityCenter/1.0",
		"X-SSH-Gateway-Event": payload.EventType,
	}

	switch cfg.Provider {
	case "wecom":
		bodyBytes, _ = json.Marshal(map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"content": payload.MarkdownBody,
			},
		})
	case "feishu":
		reqMap := map[string]any{
			"msg_type": "text",
			"content": map[string]string{
				"text": payload.Title + "\n\n" + payload.PlainBody,
			},
		}
		if cfg.Secret != "" {
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			stringToSign := ts + "\n" + cfg.Secret
			mac := hmac.New(sha256.New, []byte(stringToSign))
			reqMap["timestamp"] = ts
			reqMap["sign"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
		}
		bodyBytes, _ = json.Marshal(reqMap)
	case "dingtalk":
		if cfg.Secret != "" {
			ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
			stringToSign := ts + "\n" + cfg.Secret
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			_, _ = mac.Write([]byte(stringToSign))
			sign := url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
			sep := "?"
			if strings.Contains(targetURL, "?") {
				sep = "&"
			}
			targetURL = targetURL + sep + "timestamp=" + ts + "&sign=" + sign
		}
		bodyBytes, _ = json.Marshal(map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"title": payload.Title,
				"text":  payload.MarkdownBody,
			},
		})
	case "slack":
		bodyBytes, _ = json.Marshal(map[string]any{
			"text": "*" + payload.Title + "*\n\n" + payload.PlainBody,
		})
	default: // "custom"
		bodyBytes, _ = json.Marshal(payload)
		if cfg.Secret != "" {
			mac := hmac.New(sha256.New, []byte(cfg.Secret))
			_, _ = mac.Write(bodyBytes)
			headers["X-SSH-Gateway-Signature"] = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("请求 Webhook 失败：%w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Webhook 返回 HTTP %d：%s", resp.StatusCode, truncateString(strings.TrimSpace(string(respBody)), 200))
	}

	// Detect application-level error payloads from WeCom / DingTalk / Feishu (which often return HTTP 200 with errcode/code != 0).
	if cfg.Provider == "wecom" || cfg.Provider == "dingtalk" || cfg.Provider == "feishu" {
		var botResp struct {
			ErrCode *int   `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
			Code    *int   `json:"code"`
			Msg     string `json:"msg"`
		}
		if json.Unmarshal(respBody, &botResp) == nil {
			if botResp.ErrCode != nil && *botResp.ErrCode != 0 {
				return fmt.Errorf("Webhook 平台返回错误（errcode=%d）：%s", *botResp.ErrCode, botResp.ErrMsg)
			}
			if botResp.Code != nil && *botResp.Code != 0 {
				return fmt.Errorf("Webhook 平台返回错误（code=%d）：%s", *botResp.Code, botResp.Msg)
			}
		}
	}
	return nil
}

// SMTP Delivery Engine (465 Implicit TLS, 587 STARTTLS, or Plain Relay, with PLAIN & LOGIN Auth)

type smtpLoginAuth struct {
	username string
	password string
	host     string
}

func (a *smtpLoginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLocalSMTPHost(a.host) {
		return "", nil, errors.New("拒绝在未加密连接上发送 SMTP 认证凭据")
	}
	return "LOGIN", nil, nil
}

func (a *smtpLoginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.Contains(prompt, "user"):
		return []byte(a.username), nil
	case strings.Contains(prompt, "pass"):
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("未知的 SMTP LOGIN 挑战：%s", prompt)
	}
}

func isLocalSMTPHost(h string) bool {
	h = strings.TrimSpace(strings.ToLower(h))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func sanitizeMailHeader(v string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(strings.TrimSpace(v))
}

func sendSecuritySMTP(ctx context.Context, cfg resolvedSecuritySMTP, payload securityAlertPayload) error {
	if strings.TrimSpace(cfg.Host) == "" {
		return fail(400, "SMTP 服务器地址不能为空")
	}
	fromParsed, err := mail.ParseAddress(strings.TrimSpace(cfg.From))
	if err != nil || fromParsed.Address == "" {
		return fail(400, "发件人邮箱地址无效")
	}
	if len(cfg.To) == 0 {
		return fail(400, "请至少配置一个收件人邮箱")
	}
	rcptEnvelopes := make([]string, 0, len(cfg.To))
	rcptHeaders := make([]string, 0, len(cfg.To))
	for _, rawTo := range cfg.To {
		parsed, parseErr := mail.ParseAddress(strings.TrimSpace(rawTo))
		if parseErr != nil || parsed.Address == "" {
			return fail(400, "收件人邮箱地址无效："+rawTo)
		}
		rcptEnvelopes = append(rcptEnvelopes, parsed.Address)
		rcptHeaders = append(rcptHeaders, parsed.String())
	}

	port := cfg.Port
	if port <= 0 {
		port = defaultSMTPPortForMode(cfg.TLSMode)
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))

	sendCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	deadline, _ := sendCtx.Deadline()

	dialer := &net.Dialer{Timeout: 12 * time.Second}
	tlsCfg := &tls.Config{
		ServerName:         cfg.Host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: cfg.InsecureSkipVerify,
	}

	var conn net.Conn
	if cfg.TLSMode == "implicit_tls" {
		rawConn, dialErr := dialer.DialContext(sendCtx, "tcp", addr)
		if dialErr != nil {
			return fmt.Errorf("连接 SMTP 服务器失败：%w", dialErr)
		}
		_ = rawConn.SetDeadline(deadline)
		tlsConn := tls.Client(rawConn, tlsCfg)
		if hsErr := tlsConn.HandshakeContext(sendCtx); hsErr != nil {
			rawConn.Close()
			return fmt.Errorf("SMTP SSL/TLS 握手失败：%w", hsErr)
		}
		conn = tlsConn
	} else {
		rawConn, dialErr := dialer.DialContext(sendCtx, "tcp", addr)
		if dialErr != nil {
			return fmt.Errorf("连接 SMTP 服务器失败：%w", dialErr)
		}
		_ = rawConn.SetDeadline(deadline)
		conn = rawConn
	}
	defer conn.Close()

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return fmt.Errorf("初始化 SMTP 会话失败：%w", err)
	}
	defer client.Close()

	if cfg.TLSMode == "starttls" {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return fmt.Errorf("SMTP 服务器未开启 STARTTLS 支持，已中止发送")
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("SMTP STARTTLS 升级失败：%w", err)
		}
	}

	if cfg.Username != "" || cfg.Password != "" {
		if ok, authMechs := client.Extension("AUTH"); ok {
			upperMechs := strings.ToUpper(authMechs)
			var auth smtp.Auth
			if strings.Contains(upperMechs, "LOGIN") && !strings.Contains(upperMechs, "PLAIN") {
				auth = &smtpLoginAuth{username: cfg.Username, password: cfg.Password, host: cfg.Host}
			} else {
				if cfg.TLSMode == "none" && !isLocalSMTPHost(cfg.Host) {
					return fmt.Errorf("非本地明文 SMTP 连接禁止传输密码，请启用 465 SSL 或 587 STARTTLS")
				}
				auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
			}
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("SMTP 身份认证失败：%w", err)
			}
		}
	}

	if err := client.Mail(fromParsed.Address); err != nil {
		return fmt.Errorf("SMTP MAIL FROM 失败：%w", err)
	}
	for _, rcpt := range rcptEnvelopes {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("SMTP RCPT TO (%s) 失败：%w", rcpt, err)
		}
	}

	wc, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP DATA 失败：%w", err)
	}

	prefix := strings.TrimSpace(cfg.SubjectPrefix)
	if prefix == "" {
		prefix = defaultSecurityMailSubjectPref
	}
	fullSubject := sanitizeMailHeader(prefix + " " + payload.Title)
	encodedSubject := mime.QEncoding.Encode("utf-8", fullSubject)
	msgID := fmt.Sprintf("<%s.%d@ssh-gateway.local>", uuid.NewString()[:12], time.Now().Unix())

	var msg bytes.Buffer
	msg.WriteString("From: " + sanitizeMailHeader(fromParsed.String()) + "\r\n")
	msg.WriteString("To: " + sanitizeMailHeader(strings.Join(rcptHeaders, ", ")) + "\r\n")
	msg.WriteString("Subject: " + encodedSubject + "\r\n")
	msg.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	msg.WriteString("Message-ID: " + msgID + "\r\n")
	msg.WriteString("MIME-Version: 1.0\r\n")
	msg.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	msg.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	msg.WriteString("\r\n")
	msg.WriteString(strings.ReplaceAll(strings.ReplaceAll(payload.PlainBody, "\r\n", "\n"), "\n", "\r\n"))
	msg.WriteString("\r\n")

	if _, err := wc.Write(msg.Bytes()); err != nil {
		_ = wc.Close()
		return fmt.Errorf("写入邮件正文失败：%w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("提交邮件正文失败：%w", err)
	}
	_ = client.Quit()
	return nil
}

// Notification Dispatch, Formatting & Deduplication

func (web *Web) dispatchSecurityNotification(ctx context.Context, cfg resolvedSecurityNotifySettings, payload securityAlertPayload, forceChannel string) ([]SecurityNotificationRecord, error) {
	var records []SecurityNotificationRecord
	var errs []string
	sentAny := false

	tryWebhook := (forceChannel == "" && cfg.Webhook.Enabled) || forceChannel == "webhook" || (forceChannel == "all" && cfg.Webhook.Enabled)
	trySMTP := (forceChannel == "" && cfg.SMTP.Enabled) || forceChannel == "smtp" || (forceChannel == "all" && cfg.SMTP.Enabled)

	if forceChannel == "all" && !tryWebhook && !trySMTP {
		return nil, fail(400, "请先启用并配置至少一个通知渠道（Webhook 或 SMTP 邮件）")
	}

	if tryWebhook {
		err := sendSecurityWebhook(ctx, cfg.Webhook, payload)
		if err != nil {
			redacted := redactNotifyError(err, cfg)
			rec := web.store.recordSecurityNotification(ctx, payload.EventType, "webhook", "failed", payload.Title, payload.Summary, redacted)
			records = append(records, rec)
			errs = append(errs, "Webhook: "+redacted)
		} else {
			sentAny = true
			rec := web.store.recordSecurityNotification(ctx, payload.EventType, "webhook", "sent", payload.Title, payload.Summary, "")
			records = append(records, rec)
		}
	}

	if trySMTP {
		err := sendSecuritySMTP(ctx, cfg.SMTP, payload)
		if err != nil {
			redacted := redactNotifyError(err, cfg)
			rec := web.store.recordSecurityNotification(ctx, payload.EventType, "smtp", "failed", payload.Title, payload.Summary, redacted)
			records = append(records, rec)
			errs = append(errs, "SMTP: "+redacted)
		} else {
			sentAny = true
			rec := web.store.recordSecurityNotification(ctx, payload.EventType, "smtp", "sent", payload.Title, payload.Summary, "")
			records = append(records, rec)
		}
	}

	if len(errs) > 0 && !sentAny {
		return records, errors.New(strings.Join(errs, "；"))
	}
	return records, nil
}

func formatFindingAlertPayload(run SecurityRun, policy SecurityPolicy, alertFindings []SecurityFinding, ov SecurityOverview, isIncremental bool) securityAlertPayload {
	critCnt, highCnt, kevCnt := 0, 0, 0
	for _, f := range alertFindings {
		if f.IsKEV {
			kevCnt++
		}
		switch normalizeSecuritySeverity(f.Severity) {
		case "critical":
			critCnt++
		case "high":
			highCnt++
		}
	}

	modePrefix := "发现待处置安全风险"
	if isIncremental {
		modePrefix = "发现新增/升级安全风险"
	}
	title := fmt.Sprintf("%s %d 项（严重 %d / 高危 %d / KEV %d）", modePrefix, len(alertFindings), critCnt, highCnt, kevCnt)
	summary := fmt.Sprintf("策略：%s · 本次提醒 %d 项，当前待处置总计 %d 项", defaultIfEmpty(policy.Name, "安全巡检"), len(alertFindings), ov.OpenTotal)

	var plainLines []string
	var mdLines []string
	mdLines = append(mdLines, fmt.Sprintf("### %s", title))
	plainLines = append(plainLines, "SSH Gateway 安全中心巡检告警")
	plainLines = append(plainLines, "----------------------------------------")
	plainLines = append(plainLines, fmt.Sprintf("巡检策略：%s（触发方式：%s）", defaultIfEmpty(policy.Name, "安全巡检"), run.TriggerType))
	plainLines = append(plainLines, fmt.Sprintf("巡检时间：%s", defaultIfEmpty(run.FinishedAt, time.Now().UTC().Format(time.RFC3339))))
	plainLines = append(plainLines, fmt.Sprintf("全局概况：当前共 %d 项待处置（严重 %d / 高危 %d / CISA KEV %d）", ov.OpenTotal, ov.CriticalOpen, ov.HighOpen, ov.KEVOpen))
	plainLines = append(plainLines, "")
	plainLines = append(plainLines, "重点风险清单（需管理员登录安全中心确认后执行修复）：")

	mdLines = append(mdLines, fmt.Sprintf("- **巡检策略**：%s（`%s`）", defaultIfEmpty(policy.Name, "安全巡检"), run.TriggerType))
	mdLines = append(mdLines, fmt.Sprintf("- **全局待处置**：共 **%d** 项（严重 %d / 高危 %d / KEV %d）", ov.OpenTotal, ov.CriticalOpen, ov.HighOpen, ov.KEVOpen))
	mdLines = append(mdLines, "")

	limit := len(alertFindings)
	if limit > 10 {
		limit = 10
	}
	sanitizedFindings := make([]SecurityFinding, 0, limit)
	for i := 0; i < limit; i++ {
		f := alertFindings[i]
		kevTag := ""
		if f.IsKEV {
			kevTag = " [CISA-KEV]"
		}
		sevUpper := strings.ToUpper(normalizeSecuritySeverity(f.Severity))
		pkgInfo := ""
		if f.PackageName != "" {
			pkgInfo = fmt.Sprintf("（%s %s", f.PackageName, f.InstalledVersion)
			if f.FixedVersion != "" {
				pkgInfo += " -> " + f.FixedVersion
			}
			pkgInfo += "）"
		}
		plainLines = append(plainLines, fmt.Sprintf("%d. [%s]%s %s | %s (%s)%s",
			i+1, sevUpper, kevTag, f.AssetName, f.Title, f.VulnID, pkgInfo))
		mdLines = append(mdLines, fmt.Sprintf("%d. **[%s]%s** `%s` — %s (`%s`)%s",
			i+1, sevUpper, kevTag, f.AssetName, f.Title, f.VulnID, pkgInfo))

		// Strip verbose execution output before embedding into custom webhook JSON.
		fCopy := f
		fCopy.LastExecOutput = ""
		sanitizedFindings = append(sanitizedFindings, fCopy)
	}
	if len(alertFindings) > limit {
		more := fmt.Sprintf("... 其余 %d 项请登录 SSH Gateway 安全中心查看。", len(alertFindings)-limit)
		plainLines = append(plainLines, more)
		mdLines = append(mdLines, "> "+more)
	}
	plainLines = append(plainLines, "")
	plainLines = append(plainLines, "请登录 SSH Gateway 控制台 ->「安全中心」核对修复命令并确认自动修复。")
	mdLines = append(mdLines, "")
	mdLines = append(mdLines, "> 请登录 **SSH Gateway -> 安全中心** 核对修复方案并人工确认执行。")

	return securityAlertPayload{
		EventType:    "risk_alert",
		Title:        title,
		Summary:      summary,
		PlainBody:    strings.Join(plainLines, "\n"),
		MarkdownBody: strings.Join(mdLines, "\n"),
		TriggerType:  run.TriggerType,
		PolicyName:   policy.Name,
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		Counts: map[string]int{
			"alerted":    len(alertFindings),
			"critical":   critCnt,
			"high":       highCnt,
			"kev":        kevCnt,
			"open_total": ov.OpenTotal,
		},
		Findings: sanitizedFindings,
	}
}

func formatInspectFailedPayload(run SecurityRun, policy SecurityPolicy, failedAssets []string) securityAlertPayload {
	cleanFailures := make([]string, 0, len(failedAssets))
	for _, item := range failedAssets {
		redacted, _ := redactSensitiveText(strings.TrimSpace(item))
		if redacted != "" {
			cleanFailures = append(cleanFailures, redacted)
		}
	}
	if len(cleanFailures) == 0 && run.Summary != "" {
		redacted, _ := redactSensitiveText(run.Summary)
		cleanFailures = append(cleanFailures, redacted)
	}

	title := fmt.Sprintf("安全巡检异常（%s）：%d 项资产巡检未完成", defaultIfEmpty(policy.Name, "安全巡检"), max(1, len(cleanFailures)))
	summary := truncateString(strings.Join(cleanFailures, "；"), 240)

	var plainLines, mdLines []string
	plainLines = append(plainLines, "SSH Gateway 安全中心巡检异常提醒")
	plainLines = append(plainLines, "----------------------------------------")
	plainLines = append(plainLines, fmt.Sprintf("巡检策略：%s（触发方式：%s，状态：%s）", defaultIfEmpty(policy.Name, "安全巡检"), run.TriggerType, run.Status))
	plainLines = append(plainLines, fmt.Sprintf("时间：%s", defaultIfEmpty(run.FinishedAt, time.Now().UTC().Format(time.RFC3339))))
	plainLines = append(plainLines, "")
	plainLines = append(plainLines, "异常与不可达明细：")

	mdLines = append(mdLines, "### "+title)
	mdLines = append(mdLines, fmt.Sprintf("- **巡检策略**：%s（`%s`，状态 `%s`）", defaultIfEmpty(policy.Name, "安全巡检"), run.TriggerType, run.Status))
	mdLines = append(mdLines, "")

	limit := len(cleanFailures)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		plainLines = append(plainLines, fmt.Sprintf("- %s", cleanFailures[i]))
		mdLines = append(mdLines, fmt.Sprintf("- %s", cleanFailures[i]))
	}
	if len(cleanFailures) > limit {
		more := fmt.Sprintf("... 其余 %d 项请在安全中心巡检记录中查看。", len(cleanFailures)-limit)
		plainLines = append(plainLines, more)
		mdLines = append(mdLines, "> "+more)
	}

	return securityAlertPayload{
		EventType:    "inspect_failed",
		Title:        title,
		Summary:      summary,
		PlainBody:    strings.Join(plainLines, "\n"),
		MarkdownBody: strings.Join(mdLines, "\n"),
		TriggerType:  run.TriggerType,
		PolicyName:   policy.Name,
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		FailedAssets: cleanFailures,
	}
}

func (web *Web) evaluateAndSendInspectionNotifications(ctx context.Context, run SecurityRun, policy SecurityPolicy, failedAssets []string) {
	if web.store.MasterPasswordStatus().Locked {
		return
	}
	failStateKey := "inspect_fail:" + defaultIfEmpty(policy.ID, "adhoc")
	if len(failedAssets) == 0 && run.Status == "completed" {
		web.store.deleteNotifyState(ctx, failStateKey)
	}

	cfg, err := web.store.loadResolvedSecurityNotifySettings(ctx)
	if err != nil || (!cfg.Webhook.Enabled && !cfg.SMTP.Enabled) {
		return
	}

	// 1. Risk findings notification
	if cfg.Triggers.OnNewCriticalHigh || cfg.Triggers.OnAnyNewRisk {
		activeFindings, listErr := web.store.ListSecurityFindings(ctx, SecurityFindingFilter{})
		if listErr == nil {
			var alertFindings []SecurityFinding
			pendingSigs := make(map[string]string)

			for _, f := range activeFindings {
				if f.Status != "open" && f.Status != "failed" {
					continue
				}
				sev := normalizeSecuritySeverity(f.Severity)
				matchesThreshold := cfg.Triggers.OnAnyNewRisk ||
					(cfg.Triggers.OnNewCriticalHigh && (f.IsKEV || sev == "critical" || sev == "high"))
				if !matchesThreshold {
					continue
				}
				sig := fmt.Sprintf("open:%s:kev=%d", sev, aiBoolInt(f.IsKEV))
				stateKey := "finding:" + f.Fingerprint
				if cfg.Triggers.DedupMode == "state_change" {
					if web.store.getNotifyState(ctx, stateKey) == sig {
						continue
					}
				}
				alertFindings = append(alertFindings, f)
				pendingSigs[stateKey] = sig
			}

			if len(alertFindings) > 0 {
				ov, _ := web.store.GetSecurityOverview(ctx, false)
				payload := formatFindingAlertPayload(run, policy, alertFindings, ov, cfg.Triggers.DedupMode == "state_change")
				_, sendErr := web.dispatchSecurityNotification(ctx, cfg, payload, "")
				if sendErr == nil {
					for k, sig := range pendingSigs {
						web.store.setNotifyState(ctx, k, sig)
					}
				}
			}
		}
	}

	// 2. Inspection failure / unreachable target notification
	if cfg.Triggers.OnInspectFailed && (run.Status == "failed" || run.Status == "partial" || len(failedAssets) > 0) {
		sortedFail := append([]string(nil), failedAssets...)
		sort.Strings(sortedFail)
		sum := sha256.Sum256([]byte(run.Status + "|" + strings.Join(sortedFail, "\n")))
		failHash := hex.EncodeToString(sum[:16])

		shouldSend := true
		if cfg.Triggers.DedupMode == "state_change" {
			if web.store.getNotifyState(ctx, failStateKey) == failHash {
				shouldSend = false
			}
		}
		if shouldSend {
			payload := formatInspectFailedPayload(run, policy, failedAssets)
			_, sendErr := web.dispatchSecurityNotification(ctx, cfg, payload, "")
			if sendErr == nil {
				web.store.setNotifyState(ctx, failStateKey, failHash)
			}
		}
	}
}

func (web *Web) NotifySecurityRemediation(ctx context.Context, items []SecurityFinding) {
	if len(items) == 0 || web.store.MasterPasswordStatus().Locked {
		return
	}
	for _, f := range items {
		if f.Status == "fixed" {
			web.store.deleteNotifyState(ctx, "finding:"+f.Fingerprint)
		}
	}
	cfg, err := web.store.loadResolvedSecurityNotifySettings(ctx)
	if err != nil || !cfg.Triggers.OnRemediationDone || (!cfg.Webhook.Enabled && !cfg.SMTP.Enabled) {
		return
	}

	fixedCnt, failedCnt := 0, 0
	var plainLines, mdLines []string
	for _, f := range items {
		if f.Status == "fixed" {
			fixedCnt++
		} else {
			failedCnt++
		}
	}
	title := fmt.Sprintf("安全风险自动修复完成：验证通过 %d 项，未通过 %d 项", fixedCnt, failedCnt)
	summary := fmt.Sprintf("共执行 %d 项风险修复与二次复检", len(items))

	plainLines = append(plainLines, "SSH Gateway 安全中心自动修复与复检报告")
	plainLines = append(plainLines, "----------------------------------------")
	plainLines = append(plainLines, fmt.Sprintf("执行统计：验证通过 %d 项 / 未通过 %d 项", fixedCnt, failedCnt))
	plainLines = append(plainLines, "")
	mdLines = append(mdLines, "### "+title)

	limit := len(items)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		f := items[i]
		stText := "复检通过"
		if f.Status != "fixed" {
			stText = "复检未通过"
		}
		plainLines = append(plainLines, fmt.Sprintf("- [%s] %s | %s (%s)", stText, f.AssetName, f.Title, f.VulnID))
		mdLines = append(mdLines, fmt.Sprintf("- **[%s]** `%s` — %s (`%s`)", stText, f.AssetName, f.Title, f.VulnID))
	}

	payload := securityAlertPayload{
		EventType:    "remediation_done",
		Title:        title,
		Summary:      summary,
		PlainBody:    strings.Join(plainLines, "\n"),
		MarkdownBody: strings.Join(mdLines, "\n"),
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		Counts: map[string]int{
			"total":  len(items),
			"fixed":  fixedCnt,
			"failed": failedCnt,
		},
	}
	_, _ = web.dispatchSecurityNotification(ctx, cfg, payload, "")
}

// HTTP Handlers for Security Center Notifications

func (web *Web) getSecurityNotificationsConfigHandler(w http.ResponseWriter, r *http.Request) {
	settings, err := web.store.GetSecurityNotificationSettings(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	history, err := web.store.ListSecurityNotifications(r.Context(), 30)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{
		"settings": settings,
		"history":  history,
	})
}

func (web *Web) saveSecurityNotificationsConfigHandler(w http.ResponseWriter, r *http.Request) {
	var in SecurityNotificationSettingsInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	settings, err := web.store.SaveSecurityNotificationSettings(r.Context(), in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), fmt.Sprintf("安全中心通知配置已更新（Webhook=%v, SMTP=%v）", settings.Webhook.Enabled, settings.SMTP.Enabled))
	jsonResponse(w, 200, map[string]any{"settings": settings})
}

func (web *Web) testSecurityNotificationHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Channel  string                             `json:"channel"` // "webhook" | "smtp" | "all"
		Settings *SecurityNotificationSettingsInput `json:"settings,omitempty"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	channel := strings.ToLower(strings.TrimSpace(in.Channel))
	if channel == "" {
		channel = "all"
	}
	switch channel {
	case "webhook", "smtp", "all":
	default:
		apiError(w, 400, "测试通知渠道仅支持 webhook、smtp 或 all")
		return
	}

	var cfg resolvedSecurityNotifySettings
	var err error
	if in.Settings != nil {
		draft := *in.Settings
		// Allow testing an individual channel draft before flipping its enabled checkbox.
		if channel == "webhook" {
			draft.Webhook.Enabled = true
		} else if channel == "smtp" {
			draft.SMTP.Enabled = true
		}
		_, cfg, err = web.store.buildValidatedSecurityNotifySettings(r.Context(), draft)
	} else {
		cfg, err = web.store.loadResolvedSecurityNotifySettings(r.Context())
	}
	if err != nil {
		machineFailure(w, err)
		return
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	payload := securityAlertPayload{
		EventType: "test",
		Title:     "安全中心通知通道连通性测试",
		Summary:   "这是一条来自 SSH Gateway 安全中心的测试告警通知。",
		PlainBody: strings.Join([]string{
			"SSH Gateway 安全中心通知测试",
			"----------------------------------------",
			"该消息用于验证安全中心告警推送通道（Webhook / SMTP 邮件）连通性与认证配置正常。",
			"发送时间：" + nowStr,
		}, "\n"),
		MarkdownBody: strings.Join([]string{
			"### SSH Gateway 安全中心通知通道连通性测试",
			"- **状态**：通知通道连通正常",
			"- **时间**：`" + nowStr + "`",
			"> 当定时安全巡检发现新增高危 / CISA KEV 漏洞或巡检异常时，将通过此通道第一时间推送提醒。",
		}, "\n"),
		Timestamp: nowStr,
	}

	records, sendErr := web.dispatchSecurityNotification(r.Context(), cfg, payload, channel)
	if sendErr != nil {
		apiError(w, 502, sendErr.Error())
		return
	}
	web.store.logEvent("security-center", sourceIP(r), "安全中心已发送测试通知："+channel)
	jsonResponse(w, 200, map[string]any{
		"ok":      true,
		"records": records,
	})
}
