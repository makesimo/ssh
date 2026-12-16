package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zalando/go-keyring"
)

const loginKeyringService = "SSH Gateway Desktop Login"

type RememberedLogin struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func loginKeyringAccount(dir string) string {
	path, _ := filepath.Abs(dir)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return hex.EncodeToString(sum[:])
}

func remoteLoginKeyringAccount(serverURL string) string {
	sum := sha256.Sum256([]byte("remote:" + strings.TrimSpace(serverURL)))
	return hex.EncodeToString(sum[:])
}

func readRememberedLoginKey(account string) (RememberedLogin, error) {
	var login RememberedLogin
	data, err := keyring.Get(loginKeyringService, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return login, nil
	}
	if err != nil {
		return login, fmt.Errorf("System credential storage is unavailable")
	}
	if json.Unmarshal([]byte(data), &login) != nil {
		return RememberedLogin{}, fmt.Errorf("Saved login is invalid")
	}
	return login, nil
}
func writeRememberedLoginKey(account, username, password string) error {
	if username == "" || password == "" || len(password) > 72 {
		return fmt.Errorf("Invalid saved login")
	}
	data, _ := json.Marshal(RememberedLogin{username, password})
	if err := keyring.Set(loginKeyringService, account, string(data)); err != nil {
		return fmt.Errorf("Unable to save login in system credential storage")
	}
	return nil
}
func forgetRememberedLoginKey(account string) error {
	err := keyring.Delete(loginKeyringService, account)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("Unable to remove saved login from system credential storage")
	}
	return nil
}

func readRememberedLogin(dir string) (RememberedLogin, error) {
	return readRememberedLoginKey(loginKeyringAccount(dir))
}
func writeRememberedLogin(dir, username, password string) error {
	return writeRememberedLoginKey(loginKeyringAccount(dir), username, password)
}
func forgetRememberedLogin(dir string) error {
	return forgetRememberedLoginKey(loginKeyringAccount(dir))
}

func (a *App) currentLoginKeyringAccount() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.mode == "remote" && a.serverURL != "" {
		return remoteLoginKeyringAccount(a.serverURL)
	}
	return loginKeyringAccount(a.dir)
}

func (a *App) RememberedLogin() (RememberedLogin, error) {
	return readRememberedLoginKey(a.currentLoginKeyringAccount())
}
func (a *App) SaveRememberedLogin(username, password string) error {
	backend, err := a.activeBackend()
	if err != nil {
		return fmt.Errorf("Sign in before saving a password")
	}
	// Authenticate through the active desktop login path before saving.
	data, _ := json.Marshal(map[string]string{"username": username, "password": password})
	reply, err := backend.Call("POST", "/login", string(data))
	if err != nil || reply.Status != 200 {
		return fmt.Errorf("Sign in before saving a password")
	}
	return writeRememberedLoginKey(a.currentLoginKeyringAccount(), username, password)
}
func (a *App) ForgetRememberedLogin() error {
	return forgetRememberedLoginKey(a.currentLoginKeyringAccount())
}
