package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	gateway "ssh-gateway"
)

const maxRecentServers = 12

type serverPreference struct {
	Mode             string                      `json:"mode"`
	ServerURL        string                      `json:"server_url,omitempty"`
	ServerLabel      string                      `json:"server_label,omitempty"`
	InsecureTLS      bool                        `json:"insecure_tls,omitempty"`
	UpdateURL        string                      `json:"update_url,omitempty"`
	LastUpdateSHA256 string                      `json:"last_update_sha256,omitempty"`
	Recent           []gateway.RemoteServerEntry `json:"recent,omitempty"`
}

func serverPreferencePath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "ssh-gateway-desktop", "servers.json")
}

func readServerPreference(path string) serverPreference {
	pref := serverPreference{Mode: "local"}
	if path == "" {
		return pref
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return pref
	}
	var parsed serverPreference
	if json.Unmarshal(data, &parsed) != nil {
		return pref
	}
	if parsed.Mode != "remote" {
		parsed.Mode = "local"
	}
	if parsed.ServerURL != "" {
		if norm, err := gateway.NormalizeRemoteServerURL(parsed.ServerURL); err == nil {
			parsed.ServerURL = norm
		} else {
			parsed.Mode = "local"
			parsed.ServerURL = ""
			parsed.ServerLabel = ""
			parsed.InsecureTLS = false
		}
	}
	seen := make(map[string]bool)
	cleaned := make([]gateway.RemoteServerEntry, 0, len(parsed.Recent))
	for _, entry := range parsed.Recent {
		norm, err := gateway.NormalizeRemoteServerURL(entry.URL)
		if err != nil || seen[norm] {
			continue
		}
		seen[norm] = true
		cleaned = append(cleaned, gateway.RemoteServerEntry{
			URL:         norm,
			Label:       strings.TrimSpace(entry.Label),
			InsecureTLS: entry.InsecureTLS,
		})
		if len(cleaned) >= maxRecentServers {
			break
		}
	}
	parsed.UpdateURL = strings.TrimSpace(parsed.UpdateURL)
	parsed.LastUpdateSHA256 = strings.TrimSpace(parsed.LastUpdateSHA256)
	parsed.Recent = cleaned
	return parsed
}

func writeServerPreference(path string, pref serverPreference) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(pref, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func upsertRecentServer(list []gateway.RemoteServerEntry, entry gateway.RemoteServerEntry) []gateway.RemoteServerEntry {
	entry.Label = strings.TrimSpace(entry.Label)
	out := make([]gateway.RemoteServerEntry, 0, len(list)+1)
	out = append(out, entry)
	for _, item := range list {
		if item.URL == entry.URL {
			continue
		}
		out = append(out, item)
		if len(out) >= maxRecentServers {
			break
		}
	}
	return out
}

func removeRecentServer(list []gateway.RemoteServerEntry, targetURL string) []gateway.RemoteServerEntry {
	out := make([]gateway.RemoteServerEntry, 0, len(list))
	for _, item := range list {
		if item.URL == targetURL {
			continue
		}
		out = append(out, item)
	}
	return out
}

func (a *App) loadServerPreference() {
	pref := readServerPreference(a.serverPrefFile())
	a.mu.Lock()
	a.mode = pref.Mode
	a.serverURL = pref.ServerURL
	a.serverLabel = pref.ServerLabel
	a.insecureTLS = pref.InsecureTLS
	a.updateURL = pref.UpdateURL
	a.lastUpdateSHA256 = pref.LastUpdateSHA256
	a.recentServers = pref.Recent
	a.mu.Unlock()
	if pref.Mode == "remote" && pref.ServerURL != "" {
		remote, err := gateway.NewRemoteDesktop(a.ctx, pref.ServerURL, pref.InsecureTLS)
		a.mu.Lock()
		if err == nil {
			a.remote = remote
		} else {
			a.mode = "local"
			a.serverURL = ""
			a.serverLabel = ""
			a.insecureTLS = false
		}
		a.mu.Unlock()
	}
}

func (a *App) serverPrefFile() string {
	if a.serverPrefPath != "" {
		return a.serverPrefPath
	}
	return serverPreferencePath()
}

func (a *App) persistServerPreferenceLocked() {
	pref := serverPreference{
		Mode:             a.mode,
		ServerURL:        a.serverURL,
		ServerLabel:      a.serverLabel,
		InsecureTLS:      a.insecureTLS,
		UpdateURL:        a.updateURL,
		LastUpdateSHA256: a.lastUpdateSHA256,
		Recent:           append([]gateway.RemoteServerEntry(nil), a.recentServers...),
	}
	_ = writeServerPreference(a.serverPrefFile(), pref)
}

// UseLocalServer switches the active desktop view back to the local embedded gateway.
func (a *App) UseLocalServer() error {
	a.mu.Lock()
	oldRemote := a.remote
	a.remote = nil
	a.mode = "local"
	a.serverURL = ""
	a.serverLabel = ""
	a.insecureTLS = false
	needOpen := a.core == nil && gateway.IsLocalDataInitialized(a.dir)
	dir := a.dir
	a.persistServerPreferenceLocked()
	a.mu.Unlock()

	if oldRemote != nil {
		oldRemote.Close()
	}
	if needOpen {
		a.open(dir)
	}
	return nil
}

// UseRemoteServer switches the active desktop backend to a remote SSH Gateway URL.
// Any already-running local gateway continues running in the background.
func (a *App) UseRemoteServer(rawURL, label string, insecureTLS bool) error {
	normalized, err := gateway.NormalizeRemoteServerURL(rawURL)
	if err != nil {
		return err
	}
	label = strings.TrimSpace(label)
	if len(label) > 64 {
		label = label[:64]
	}
	remote, err := gateway.NewRemoteDesktop(a.ctx, normalized, insecureTLS)
	if err != nil {
		return err
	}

	a.mu.Lock()
	oldRemote := a.remote
	a.remote = remote
	a.mode = "remote"
	a.serverURL = normalized
	a.serverLabel = label
	a.insecureTLS = insecureTLS
	a.recentServers = upsertRecentServer(a.recentServers, gateway.RemoteServerEntry{
		URL:         normalized,
		Label:       label,
		InsecureTLS: insecureTLS,
	})
	a.persistServerPreferenceLocked()
	a.mu.Unlock()

	if oldRemote != nil {
		oldRemote.Close()
	}
	return nil
}

// RemoveRecentServer removes a saved remote server from history and clears any remembered login for it.
func (a *App) RemoveRecentServer(rawURL string) error {
	normalized, err := gateway.NormalizeRemoteServerURL(rawURL)
	if err != nil {
		return fmt.Errorf("服务端地址格式无效")
	}
	a.mu.Lock()
	a.recentServers = removeRecentServer(a.recentServers, normalized)
	a.persistServerPreferenceLocked()
	a.mu.Unlock()
	_ = forgetRememberedLoginKey(remoteLoginKeyringAccount(normalized))
	return nil
}
