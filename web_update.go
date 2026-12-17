package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ssh-gateway/updater"
)

const (
	DefaultDesktopWindowsZip = "ssh-gateway-windows-amd64.zip"
	DefaultDesktopWindowsExe = "ssh-gateway-desktop-windows.exe"
)

type DesktopPackageInfo struct {
	Available     bool   `json:"available"`
	Filename      string `json:"filename"`
	PackageType   string `json:"package_type"`
	DownloadPath  string `json:"download_path"`
	DownloadURL   string `json:"download_url"`
	SourceURL     string `json:"source_url,omitempty"`
	Title         string `json:"title,omitempty"`
	Notes         string `json:"notes,omitempty"`
	Size          int64  `json:"size,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	ModifiedAt    string `json:"modified_at,omitempty"`
	ServerVersion string `json:"server_version"`
}

type remoteUpdateFeed struct {
	Available   bool   `json:"available"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	UpdatedAt   string `json:"updatedAt"`
	URL         string `json:"url"`
}

func (web *Web) desktopDistDir() string {
	if strings.TrimSpace(web.distDir) != "" {
		return web.distDir
	}
	return "dist"
}

func (web *Web) programVersion(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, map[string]string{"version": updater.Version})
}

func (web *Web) programUpdate(w http.ResponseWriter, r *http.Request) {
	info, err := web.updateClient.Check(r.Context())
	if err != nil {
		apiError(w, http.StatusBadGateway, err.Error())
		return
	}
	jsonResponse(w, http.StatusOK, info)
}

func resolveFeedEndpoint(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", false
	}
	lowerPath := strings.ToLower(u.Path)
	if strings.HasSuffix(lowerPath, ".json") {
		return u.String(), true
	}
	if u.Path == "" || strings.HasSuffix(u.Path, "/") {
		u.Path = strings.TrimRight(u.Path, "/") + "/ssh-gateway-latest.json"
		return u.String(), true
	}
	return "", false
}

func fetchRemoteDesktopFeed(ctx context.Context, client *http.Client, sourceURL string) (*DesktopPackageInfo, bool) {
	feedURL, ok := resolveFeedEndpoint(sourceURL)
	if !ok {
		return nil, false
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", "ssh-gateway/"+updater.Version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, false
	}
	var feed remoteUpdateFeed
	if json.Unmarshal(data, &feed) != nil {
		return nil, false
	}
	base, err := url.Parse(feedURL)
	if err != nil {
		return nil, false
	}
	resolvedDownload := ""
	if strings.TrimSpace(feed.URL) != "" {
		if ref, err := url.Parse(feed.URL); err == nil {
			resolvedDownload = base.ResolveReference(ref).String()
		}
	}
	pkgType := "zip"
	if strings.HasSuffix(strings.ToLower(feed.Name), ".exe") {
		pkgType = "exe"
	}
	return &DesktopPackageInfo{
		Available:     feed.Available && resolvedDownload != "",
		Filename:      feed.Name,
		PackageType:   pkgType,
		DownloadPath:  feed.URL,
		DownloadURL:   resolvedDownload,
		SourceURL:     strings.TrimSpace(sourceURL),
		Title:         feed.Title,
		Notes:         feed.Description,
		Size:          feed.Size,
		SHA256:        feed.SHA256,
		ModifiedAt:    feed.UpdatedAt,
		ServerVersion: feed.Version,
	}, true
}

func (web *Web) desktopPackageInfo(w http.ResponseWriter, r *http.Request) {
	if defaultSource := strings.TrimSpace(updater.DefaultUpdateURL); defaultSource != "" && strings.TrimSpace(web.distDir) == "" {
		if remoteInfo, ok := fetchRemoteDesktopFeed(r.Context(), nil, defaultSource); ok {
			jsonResponse(w, http.StatusOK, remoteInfo)
			return
		}
	}

	distDir := web.desktopDistDir()
	filename := DefaultDesktopWindowsZip
	pkgType := "zip"
	filePath := filepath.Join(distDir, DefaultDesktopWindowsZip)
	stat, err := os.Stat(filePath)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 {
		exePath := filepath.Join(distDir, DefaultDesktopWindowsExe)
		if exeStat, exeErr := os.Stat(exePath); exeErr == nil && exeStat.Mode().IsRegular() && exeStat.Size() > 0 {
			filename = DefaultDesktopWindowsExe
			pkgType = "exe"
			filePath = exePath
			stat = exeStat
			err = nil
		}
	}

	downloadPath := "/downloads/" + filename
	downloadURL := downloadPath
	if web.publicOrigin != nil {
		downloadURL = strings.TrimRight(web.publicOrigin.String(), "/") + downloadPath
	} else if r.Host != "" {
		scheme := "http"
		if web.secureRequest(r) {
			scheme = "https"
		}
		downloadURL = scheme + "://" + r.Host + downloadPath
	}
	result := DesktopPackageInfo{
		Filename:      filename,
		PackageType:   pkgType,
		DownloadPath:  downloadPath,
		DownloadURL:   downloadURL,
		SourceURL:     strings.TrimSpace(updater.DefaultUpdateURL),
		ServerVersion: updater.Version,
	}
	if err == nil && stat.Mode().IsRegular() && stat.Size() > 0 {
		result.Available = true
		result.Size = stat.Size()
		result.ModifiedAt = stat.ModTime().UTC().Format(time.RFC3339)
		if sum, hashErr := web.cachedPackageSHA256(filePath, stat.Size(), stat.ModTime()); hashErr == nil {
			result.SHA256 = sum
		}
	}
	jsonResponse(w, http.StatusOK, result)
}

func (web *Web) cachedPackageSHA256(path string, size int64, modTime time.Time) (string, error) {
	web.pkgHashMu.Lock()
	if web.pkgHashPath == path && web.pkgHashSize == size && web.pkgHashModTime.Equal(modTime) && web.pkgHashValue != "" {
		sum := web.pkgHashValue
		web.pkgHashMu.Unlock()
		return sum, nil
	}
	web.pkgHashMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))

	web.pkgHashMu.Lock()
	web.pkgHashPath = path
	web.pkgHashSize = size
	web.pkgHashModTime = modTime
	web.pkgHashValue = sum
	web.pkgHashMu.Unlock()
	return sum, nil
}
