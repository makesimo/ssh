package gateway

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

// 每台机器可以保存多个登录账号，中转凭证通过 LoginID 明确绑定目标账号。
type TargetLogin struct {
	ID                 string `json:"id"`
	User               string `json:"user"`
	AuthType           string `json:"auth_type"`
	CredentialTargetID string `json:"credential_target_id,omitempty"`
	CredentialLoginID  string `json:"credential_login_id,omitempty"`
}
type TargetRelay struct {
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	ID        string     `json:"id"`
	Username  string     `json:"username"`
	LoginID   string     `json:"login_id"`
	Enabled   bool       `json:"enabled"`
}
type TargetLoginInput struct {
	TargetLogin
	TargetPassword      string `json:"target_password,omitempty"`
	TargetPrivateKey    string `json:"target_private_key,omitempty"`
	TargetKeyPassphrase string `json:"target_key_passphrase,omitempty"`
}
type TargetRelayInput struct {
	TargetRelay
	Password string `json:"password,omitempty"`
}
type RelayCredential struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	LoginID  string `json:"login_id"`
	Password string `json:"password"`
}
type PutResult struct {
	Target        *Target           `json:"target,omitempty"`
	ID            string            `json:"id"`
	RelayUser     string            `json:"relay_user"`
	RelayPassword string            `json:"relay_password"`
	Credentials   []RelayCredential `json:"credentials,omitempty"`
}
type loginSecret struct {
	AuthType   string `json:"auth_type"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}
type targetSecrets struct {
	Logins       map[string]loginSecret `json:"logins"`
	Relays       map[string][]byte      `json:"relays"`
	RootPassword string                 `json:"root_password,omitempty"`
}

func newTargetID() string { return "ssh-" + uuid.NewString() }
func relayLabel(value, fallback string, limit int) string {
	var label strings.Builder
	for _, ch := range value {
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-' || ch == '.' {
			label.WriteRune(ch)
		} else {
			label.WriteByte('-')
		}
		if label.Len() >= limit {
			break
		}
	}
	result := strings.Trim(label.String(), "._-")
	if result == "" {
		return fallback
	}
	return result
}
func newRelayUser(target Target, user string) string {
	machine := target.Slug
	if machine == "" {
		machine = target.Host
	}
	// Keep the machine, bound account and random suffix within the 64-character identifier limit.
	return "relay-" + relayLabel(strings.ToLower(machine), "machine", 24) + "-" + relayLabel(user, "user", 16) + "-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
}
func generateRelayPassword() (string, error) {
	secret := make([]byte, 24)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}
func targetRelayNames(t Target) []string {
	if len(t.Relays) == 0 {
		return []string{t.RelayUser}
	}
	names := make([]string, 0, len(t.Relays))
	for _, relay := range t.Relays {
		names = append(names, relay.Username)
	}
	return names
}

// 旧配置仅在首次编辑多账号时转换，保留原凭证、账号和中转口令。
func (s *Store) savedSecrets(old record) (targetSecrets, error) {
	result := targetSecrets{Logins: map[string]loginSecret{}, Relays: map[string][]byte{}}
	if len(old.password) == 0 {
		return result, nil
	}
	plain, err := s.decrypt(old)
	if err != nil {
		return result, fmt.Errorf("无法读取已保存的目标凭证")
	}
	if len(old.Logins) > 0 {
		if err = json.Unmarshal([]byte(plain), &result); err != nil || result.Logins == nil || result.Relays == nil {
			return result, fmt.Errorf("目标凭证数据损坏")
		}
		return result, nil
	}
	secret := loginSecret{AuthType: authType(old.AuthType)}
	if secret.AuthType == "password" {
		secret.Password = plain
	} else {
		var key privateKeyCredentials
		if err = json.Unmarshal([]byte(plain), &key); err != nil {
			return result, err
		}
		secret.PrivateKey, secret.Passphrase = key.PrivateKey, key.Passphrase
	}
	result.Logins["default"] = secret
	result.Relays["default"] = old.hash
	return result, nil
}

func (s *Store) prepareLogins(ctx context.Context, in *PutInput, old record, result *PutResult) ([]byte, []byte, error) {
	saved, err := s.savedSecrets(old)
	if err != nil {
		return nil, nil, err
	}
	oldLogins, oldRelays := old.Logins, old.Relays
	if len(oldLogins) == 0 && len(old.password) > 0 {
		oldLogins = []TargetLogin{{ID: "default", User: old.User, AuthType: authType(old.AuthType)}}
		oldRelays = []TargetRelay{{ID: "default", Username: old.RelayUser, LoginID: "default", Enabled: true, ExpiresAt: old.RelayExpiresAt}}
	}
	if in.LoginInputs == nil {
		for _, login := range oldLogins {
			in.LoginInputs = append(in.LoginInputs, TargetLoginInput{TargetLogin: login})
		}
		for i := range in.LoginInputs {
			login := &in.LoginInputs[i]
			if login.ID == old.DefaultLoginID || old.DefaultLoginID == "" && i == 0 {
				if in.User != "" {
					login.User = in.User
				}
				if in.AuthType != "" {
					login.AuthType = in.AuthType
				}
				login.TargetPassword, login.TargetPrivateKey, login.TargetKeyPassphrase = in.TargetPassword, in.TargetPrivateKey, in.TargetKeyPassphrase
			}
		}
	}
	if in.RelayInputs == nil {
		for _, relay := range oldRelays {
			in.RelayInputs = append(in.RelayInputs, TargetRelayInput{TargetRelay: relay})
		}
		if len(in.RelayInputs) > 0 {
			if in.RelayUser != "" {
				in.RelayInputs[0].Username = in.RelayUser
			}
			in.RelayInputs[0].Password = in.RelayPassword
		}
	}
	if len(in.LoginInputs) < 1 || len(in.LoginInputs) > 16 {
		return nil, nil, fmt.Errorf("请配置 1～16 个目标账号")
	}
	if len(in.RelayInputs) < 1 || len(in.RelayInputs) > 32 {
		return nil, nil, fmt.Errorf("请配置 1～32 组中转凭证")
	}
	next := targetSecrets{Logins: map[string]loginSecret{}, Relays: map[string][]byte{}}
	in.Logins = []TargetLogin{}
	users := map[string]bool{}
	for _, input := range in.LoginInputs {
		if input.ID == "" {
			input.ID = uuid.NewString()
		}
		input.User = strings.TrimSpace(input.User)
		if !identifier.MatchString(input.ID) || input.User == "" || len(input.User) > 128 || strings.ContainsAny(input.User, "\r\n\x00") {
			return nil, nil, fmt.Errorf("目标账号名称或编号无效")
		}
		if _, ok := next.Logins[input.ID]; ok || users[input.User] {
			return nil, nil, fmt.Errorf("目标账号名称和编号不能重复")
		}
		users[input.User] = true
		input.CredentialTargetID = strings.TrimSpace(input.CredentialTargetID)
		input.CredentialLoginID = strings.TrimSpace(input.CredentialLoginID)
		if input.CredentialTargetID != "" {
			if input.TargetPassword != "" || input.TargetPrivateKey != "" || input.TargetKeyPassphrase != "" {
				return nil, nil, fmt.Errorf("引用其他机器凭证时不能同时填写密码或私钥")
			}
			if input.CredentialTargetID == in.ID {
				return nil, nil, fmt.Errorf("不能引用当前机器自身的登录凭证")
			}
			src, err := s.getRaw(ctx, "id", input.CredentialTargetID)
			if err != nil {
				return nil, nil, fail(400, "所引用的凭证来源机器不存在")
			}
			srcLogin, ok := findTargetLogin(src.Target, input.CredentialLoginID)
			if !ok {
				return nil, nil, fail(400, "所引用的来源机器账号不存在")
			}
			if srcLogin.CredentialTargetID != "" {
				return nil, nil, fail(400, "不能链式引用其他机器的登录凭证，请选择使用独立凭证的机器账号")
			}
			input.CredentialLoginID = srcLogin.ID
			input.AuthType = authType(srcLogin.AuthType)
			in.Logins = append(in.Logins, input.TargetLogin)
			next.Logins[input.ID] = loginSecret{AuthType: input.AuthType}
			continue
		}
		input.CredentialLoginID = ""
		previous, exists := saved.Logins[input.ID]
		if input.AuthType == "" && exists {
			input.AuthType = previous.AuthType
		}
		input.AuthType = authType(input.AuthType)
		secret := loginSecret{AuthType: input.AuthType}
		switch input.AuthType {
		case "password":
			if input.TargetPrivateKey != "" || input.TargetKeyPassphrase != "" {
				return nil, nil, fmt.Errorf("密码认证不能同时填写私钥")
			}
			secret.Password = input.TargetPassword
			if secret.Password == "" && exists && previous.AuthType == input.AuthType {
				secret = previous
			}
			if secret.Password == "" && !isTunnelAgentSSHTarget(in.TunnelID, in.Host) {
				return nil, nil, fmt.Errorf("请填写目标账号 %s 的密码", input.User)
			}
		case "private_key":
			if input.TargetPassword != "" {
				return nil, nil, fmt.Errorf("私钥认证不能同时填写目标密码")
			}
			if input.TargetPrivateKey == "" {
				if !exists || previous.AuthType != input.AuthType || input.TargetKeyPassphrase != "" {
					return nil, nil, fmt.Errorf("请提供目标账号 %s 的私钥；修改私钥密码也需重新提供私钥", input.User)
				}
				secret = previous
			} else {
				if _, err := parseTargetKey(input.TargetPrivateKey, input.TargetKeyPassphrase); err != nil {
					return nil, nil, err
				}
				secret.PrivateKey, secret.Passphrase = input.TargetPrivateKey, input.TargetKeyPassphrase
			}
		default:
			return nil, nil, fmt.Errorf("目标认证方式无效")
		}
		in.Logins = append(in.Logins, input.TargetLogin)
		next.Logins[input.ID] = secret
	}
	if in.DefaultLoginID == "" {
		in.DefaultLoginID = old.DefaultLoginID
	}
	if in.DefaultLoginID == "" {
		in.DefaultLoginID = in.Logins[0].ID
	}
	if _, ok := next.Logins[in.DefaultLoginID]; !ok {
		return nil, nil, fmt.Errorf("请选择有效的默认目标账号")
	}
	for _, login := range in.Logins {
		if login.ID == in.DefaultLoginID {
			in.User, in.AuthType = login.User, login.AuthType
		}
	}
	in.Relays = []TargetRelay{}
	names := map[string]bool{}
	for _, input := range in.RelayInputs {
		if input.ID == "" {
			input.ID = uuid.NewString()
		}
		if input.Username == "" {
			user := ""
			for _, login := range in.Logins {
				if login.ID == input.LoginID {
					user = login.User
					break
				}
			}
			input.Username = newRelayUser(in.Target, user)
		}
		if !identifier.MatchString(input.ID) || !identifier.MatchString(input.Username) {
			return nil, nil, fmt.Errorf("中转账号名称或编号无效")
		}
		if _, ok := next.Relays[input.ID]; ok || names[input.Username] {
			return nil, nil, fmt.Errorf("中转账号名称和编号不能重复")
		}
		names[input.Username] = true
		if _, ok := next.Logins[input.LoginID]; !ok {
			return nil, nil, fmt.Errorf("中转账号必须绑定一个有效的目标账号")
		}
		hash := saved.Relays[input.ID]
		if len(hash) == 0 && input.Password == "" {
			input.Password, err = generateRelayPassword()
			if err != nil {
				return nil, nil, err
			}
		}
		if input.Password != "" {
			if len(input.Password) < 12 || len(input.Password) > 72 {
				return nil, nil, fmt.Errorf("中转密码长度必须在 12～72 字节之间")
			}
			hash, err = bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
			if err != nil {
				return nil, nil, err
			}
			result.Credentials = append(result.Credentials, RelayCredential{input.ID, input.Username, input.LoginID, input.Password})
		}
		next.Relays[input.ID] = hash
		in.Relays = append(in.Relays, input.TargetRelay)
	}
	in.RelayUser = in.Relays[0].Username
	result.RelayUser = in.RelayUser
	for _, credential := range result.Credentials {
		if credential.ID == in.Relays[0].ID {
			result.RelayPassword = credential.Password
		}
	}
	if in.RootPasswordMode == "" {
		if in.RootPassword != "" {
			in.RootPasswordMode = "custom"
		} else if old.RootPasswordMode != "" {
			in.RootPasswordMode = old.RootPasswordMode
		} else {
			in.RootPasswordMode = "same_as_login"
		}
	}
	switch in.RootPasswordMode {
	case "same_as_login":
		next.RootPassword = ""
		in.HasRootPassword = false
	case "custom":
		next.RootPassword = in.RootPassword
		if next.RootPassword == "" {
			next.RootPassword = saved.RootPassword
		}
		if next.RootPassword == "" {
			return nil, nil, fmt.Errorf("请填写独立的 root 密码")
		}
		in.HasRootPassword = true
	default:
		return nil, nil, fmt.Errorf("root 密码模式无效")
	}
	plain, err := json.Marshal(next)
	if err != nil {
		return nil, nil, err
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	encrypted := aead.Seal(nonce, nonce, plain, []byte(in.ID+"\x00logins"))
	return encrypted, next.Relays[in.Relays[0].ID], nil
}

func (s *Store) relayRecord(ctx context.Context, username string) (record, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM targets WHERE relay_user=? OR EXISTS (SELECT 1 FROM json_each(config,'$.relays') WHERE json_extract(value,'$.username')=?)`, username, username).Scan(&id)
	if err != nil {
		return record{}, err
	}
	return s.get(ctx, "id", id)
}

func (r TargetRelay) Active() bool {
	return r.Enabled && (r.ExpiresAt == nil || time.Now().Before(*r.ExpiresAt))
}

func targetLoginsList(t Target) []TargetLogin {
	if len(t.Logins) > 0 {
		return t.Logins
	}
	return []TargetLogin{{ID: "default", User: t.User, AuthType: authType(t.AuthType)}}
}

func findTargetLogin(t Target, loginID string) (TargetLogin, bool) {
	logins := targetLoginsList(t)
	if loginID == "" {
		loginID = t.DefaultLoginID
	}
	if loginID == "" {
		loginID = logins[0].ID
	}
	for _, login := range logins {
		if login.ID == loginID {
			return login, true
		}
	}
	return TargetLogin{}, false
}

func (s *Store) resolveReferencedSecret(ctx context.Context, targetID, loginID string) (loginSecret, error) {
	src, err := s.getRaw(ctx, "id", strings.TrimSpace(targetID))
	if err != nil {
		return loginSecret{}, fmt.Errorf("所引用的凭证来源机器不存在")
	}
	srcLogin, ok := findTargetLogin(src.Target, strings.TrimSpace(loginID))
	if !ok {
		return loginSecret{}, fmt.Errorf("所引用的来源机器账号不存在")
	}
	if srcLogin.CredentialTargetID != "" {
		return loginSecret{}, fmt.Errorf("不能链式引用其他机器的登录凭证")
	}
	secrets, err := s.savedSecrets(src)
	if err != nil {
		return loginSecret{}, err
	}
	secret, ok := secrets.Logins[srcLogin.ID]
	if !ok {
		return loginSecret{}, fmt.Errorf("所引用的来源机器凭证无效")
	}
	return secret, nil
}

func (s *Store) resolveLoginSecret(ctx context.Context, r record, loginID string) (loginSecret, error) {
	if len(r.Logins) > 0 {
		login, ok := findTargetLogin(r.Target, loginID)
		if !ok {
			return loginSecret{}, fmt.Errorf("目标账号凭证无效")
		}
		if login.CredentialTargetID != "" {
			return s.resolveReferencedSecret(ctx, login.CredentialTargetID, login.CredentialLoginID)
		}
		secrets, err := s.savedSecrets(r)
		if err != nil {
			return loginSecret{}, err
		}
		secret, ok := secrets.Logins[login.ID]
		if !ok || secret.AuthType != login.AuthType {
			return loginSecret{}, fmt.Errorf("目标账号凭证无效")
		}
		return secret, nil
	}
	secrets, err := s.savedSecrets(r)
	if err != nil {
		return loginSecret{}, err
	}
	secret, ok := secrets.Logins["default"]
	if !ok {
		return loginSecret{}, fmt.Errorf("目标账号凭证无效")
	}
	return secret, nil
}

func (s *Store) resolveRootPassword(ctx context.Context, targetID, loginID string) (string, error) {
	if s.MasterPasswordStatus().Locked {
		return "", fmt.Errorf("请先解锁凭证")
	}
	r, err := s.get(ctx, "id", targetID)
	if err != nil {
		return "", fmt.Errorf("目标不存在")
	}
	if r.RootPasswordMode == "custom" {
		secrets, err := s.savedSecrets(r)
		if err != nil {
			return "", err
		}
		if secrets.RootPassword == "" {
			return "", fmt.Errorf("未配置独立的 root 密码")
		}
		return secrets.RootPassword, nil
	}
	secret, err := s.resolveLoginSecret(ctx, r, loginID)
	if err != nil {
		return "", err
	}
	if secret.AuthType == "password" && secret.Password != "" {
		return secret.Password, nil
	}
	return "", fmt.Errorf("当前登录账号未使用密码认证，请先在机器配置中单独设置 root 密码")
}
