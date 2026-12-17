package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	gateway "ssh-gateway"
	"ssh-gateway/updater"
)

const (
	maxDesktopUpdateBytes      = 512 << 20  // 512 MiB download cap
	maxDesktopUncompressedSize = 1024 << 20 // 1 GiB ZIP extract cap
)

var (
	sha256HexPattern     = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
	packageVersionRegexp = regexp.MustCompile(`(?:^|[_-])v?((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:[-.][0-9A-Za-z]+)*)(?:[_.-]|$)`)
)

type updateState struct {
	mu       sync.Mutex
	client   *updater.Client
	running  bool
	exePath  string
	relaunch func(exePath, oldPath string) error
	quit     func()
}

type DesktopUpdateConfig struct {
	CurrentVersion string `json:"current_version"`
	CurrentSHA256  string `json:"current_sha256,omitempty"`
	DefaultURL     string `json:"default_url"`
	CustomURL      string `json:"custom_url"`
	EffectiveURL   string `json:"effective_url"`
	CanSelfUpdate  bool   `json:"can_self_update"`
	Platform       string `json:"platform"`
}

type DesktopUpdateProbe struct {
	URL           string `json:"url"`
	Filename      string `json:"filename,omitempty"`
	Title         string `json:"title,omitempty"`
	Notes         string `json:"notes,omitempty"`
	PackageType   string `json:"package_type,omitempty"`
	Available     bool   `json:"available"`
	UpToDate      bool   `json:"up_to_date"`
	Size          int64  `json:"size,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	ModifiedAt    string `json:"modified_at,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`
}

type desktopFeedPayload struct {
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

type DesktopUpdateProgress struct {
	Phase      string `json:"phase"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"`
	Message    string `json:"message,omitempty"`
}

func (a *App) CheckUpdate() (updater.Info, error) {
	a.mu.Lock()
	if a.updates.client == nil {
		a.updates.client = updater.New(updater.Repository, updater.Version)
	}
	client := a.updates.client
	a.mu.Unlock()
	return client.Check(a.ctx)
}

func cleanupPreviousExecutable() {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	_ = os.Remove(exe + ".old")
}

func normalizeDownloadURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("请填写更新下载地址")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("更新地址必须以 http:// 或 https:// 开头")
	}
	return u.String(), nil
}

func inferPackageType(targetURL string) string {
	u, err := url.Parse(targetURL)
	path := targetURL
	if err == nil {
		path = u.Path
	}
	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		return "zip"
	}
	return "exe"
}

func parseVersionFromURL(targetURL string) string {
	u, err := url.Parse(targetURL)
	base := targetURL
	if err == nil {
		base = filepath.Base(u.Path)
	}
	match := packageVersionRegexp.FindStringSubmatch(base)
	if len(match) >= 2 {
		return match[1]
	}
	return ""
}

func (a *App) defaultDesktopDownloadURL() string {
	if fixed := strings.TrimSpace(updater.DefaultUpdateURL); fixed != "" {
		return fixed
	}
	a.mu.RLock()
	serverURL := a.serverURL
	recent := append([]gateway.RemoteServerEntry(nil), a.recentServers...)
	a.mu.RUnlock()

	base := strings.TrimSpace(serverURL)
	if base == "" && len(recent) > 0 {
		base = strings.TrimSpace(recent[0].URL)
	}
	if base == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + "/downloads/" + gateway.DefaultDesktopWindowsZip
}

func resolveDesktopFeedURL(targetURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(targetURL))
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

func (a *App) probeFeed(ctx context.Context, feedURL, currentHash string) (DesktopUpdateProbe, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return DesktopUpdateProbe{}, err
	}
	req.Header.Set("User-Agent", "ssh-gateway/"+updater.Version)
	client := a.updateHTTPClient(feedURL)
	client.Timeout = 20 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return DesktopUpdateProbe{}, fmt.Errorf("检查更新目录失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return DesktopUpdateProbe{URL: feedURL, Available: false}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return DesktopUpdateProbe{}, fmt.Errorf("更新目录返回 HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return DesktopUpdateProbe{}, fmt.Errorf("读取更新元数据失败：%w", err)
	}
	var feed desktopFeedPayload
	if err := json.Unmarshal(data, &feed); err != nil {
		return DesktopUpdateProbe{}, fmt.Errorf("解析更新元数据失败：%w", err)
	}
	base, err := url.Parse(feedURL)
	if err != nil {
		return DesktopUpdateProbe{}, err
	}
	downloadURL := ""
	if strings.TrimSpace(feed.URL) != "" {
		if ref, refErr := url.Parse(feed.URL); refErr == nil {
			downloadURL = base.ResolveReference(ref).String()
		}
	}
	pkgType := "zip"
	if strings.HasSuffix(strings.ToLower(feed.Name), ".exe") {
		pkgType = "exe"
	}
	avail := feed.Available && downloadURL != ""
	return DesktopUpdateProbe{
		URL:           downloadURL,
		Filename:      feed.Name,
		Title:         feed.Title,
		Notes:         feed.Description,
		PackageType:   pkgType,
		Available:     avail,
		UpToDate:      avail && a.isPackageUpToDate(feed.SHA256, currentHash),
		Size:          feed.Size,
		SHA256:        feed.SHA256,
		ModifiedAt:    feed.UpdatedAt,
		ServerVersion: feed.Version,
	}, nil
}

func (a *App) resolveExecutablePath() (string, error) {
	a.updates.mu.Lock()
	override := a.updates.exePath
	a.updates.mu.Unlock()
	if override != "" {
		return override, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("获取当前程序路径失败：%w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved, nil
	}
	return exe, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) GetUpdateConfig() DesktopUpdateConfig {
	a.mu.RLock()
	customURL := strings.TrimSpace(a.updateURL)
	a.mu.RUnlock()

	defaultURL := a.defaultDesktopDownloadURL()
	effective := customURL
	if effective == "" {
		effective = defaultURL
	}
	currentHash := ""
	if exe, err := a.resolveExecutablePath(); err == nil {
		currentHash, _ = fileSHA256(exe)
	}
	return DesktopUpdateConfig{
		CurrentVersion: updater.Version,
		CurrentSHA256:  currentHash,
		DefaultURL:     defaultURL,
		CustomURL:      customURL,
		EffectiveURL:   effective,
		CanSelfUpdate:  true,
		Platform:       runtime.GOOS,
	}
}

func (a *App) SaveUpdateURL(rawURL string) (DesktopUpdateConfig, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed != "" {
		norm, err := normalizeDownloadURL(trimmed)
		if err != nil {
			return DesktopUpdateConfig{}, err
		}
		trimmed = norm
	}
	a.mu.Lock()
	a.updateURL = trimmed
	a.persistServerPreferenceLocked()
	a.mu.Unlock()
	return a.GetUpdateConfig(), nil
}

func (a *App) updateHTTPClient(targetURL string) *http.Client {
	insecure := false
	a.mu.RLock()
	serverURL := a.serverURL
	serverInsecure := a.insecureTLS
	a.mu.RUnlock()

	if serverInsecure && serverURL != "" {
		su, err1 := url.Parse(serverURL)
		tu, err2 := url.Parse(targetURL)
		if err1 == nil && err2 == nil && strings.EqualFold(su.Host, tu.Host) {
			insecure = true
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   15 * time.Minute,
	}
}

func (a *App) probeServerPackageMeta(targetURL string) (*gateway.DesktopPackageInfo, bool) {
	a.mu.RLock()
	mode := a.mode
	remote := a.remote
	serverURL := a.serverURL
	a.mu.RUnlock()

	if mode != "remote" || remote == nil || serverURL == "" {
		return nil, false
	}
	base := strings.TrimRight(serverURL, "/")
	expectedZip := base + "/downloads/" + gateway.DefaultDesktopWindowsZip
	expectedExe := base + "/downloads/" + gateway.DefaultDesktopWindowsExe
	trimmed := strings.TrimSpace(targetURL)
	if !strings.EqualFold(trimmed, expectedZip) && !strings.EqualFold(trimmed, expectedExe) {
		return nil, false
	}
	reply, err := remote.Call("GET", "/update/package", "")
	if err != nil || reply.Status != http.StatusOK {
		return nil, false
	}
	var pkg gateway.DesktopPackageInfo
	if json.Unmarshal(reply.Data, &pkg) != nil {
		return nil, false
	}
	// Only reuse server metadata if it describes the same package filename.
	if !strings.HasSuffix(strings.ToLower(trimmed), "/"+strings.ToLower(pkg.Filename)) {
		return nil, false
	}
	return &pkg, true
}

func (a *App) fetchSidecarSHA256(ctx context.Context, targetURL string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL+".sha256", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "ssh-gateway/"+updater.Version)
	client := a.updateHTTPClient(targetURL)
	client.Timeout = 10 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(data))
	if len(fields) > 0 && sha256HexPattern.MatchString(fields[0]) {
		return strings.ToLower(fields[0])
	}
	return ""
}

func (a *App) isPackageUpToDate(remoteSHA256, currentExeHash string) bool {
	if remoteSHA256 == "" {
		return false
	}
	if currentExeHash != "" && strings.EqualFold(remoteSHA256, currentExeHash) {
		return true
	}
	a.mu.RLock()
	lastHash := strings.TrimSpace(a.lastUpdateSHA256)
	a.mu.RUnlock()
	return lastHash != "" && strings.EqualFold(remoteSHA256, lastHash)
}

func (a *App) ProbeUpdate(rawURL string) (DesktopUpdateProbe, error) {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		target = a.GetUpdateConfig().EffectiveURL
	}
	target, err := normalizeDownloadURL(target)
	if err != nil {
		return DesktopUpdateProbe{}, err
	}

	currentHash := ""
	if exe, exeErr := a.resolveExecutablePath(); exeErr == nil {
		currentHash, _ = fileSHA256(exe)
	}

	if pkg, ok := a.probeServerPackageMeta(target); ok {
		return DesktopUpdateProbe{
			URL:           target,
			PackageType:   pkg.PackageType,
			Available:     pkg.Available,
			UpToDate:      pkg.Available && a.isPackageUpToDate(pkg.SHA256, currentHash),
			Size:          pkg.Size,
			SHA256:        pkg.SHA256,
			ModifiedAt:    pkg.ModifiedAt,
			ServerVersion: pkg.ServerVersion,
		}, nil
	}

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	if feedURL, isFeed := resolveDesktopFeedURL(target); isFeed {
		return a.probeFeed(ctx, feedURL, currentHash)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, target, nil)
	if err != nil {
		return DesktopUpdateProbe{}, err
	}
	req.Header.Set("User-Agent", "ssh-gateway/"+updater.Version)
	client := a.updateHTTPClient(target)
	client.Timeout = 20 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		return DesktopUpdateProbe{}, fmt.Errorf("检查更新地址失败：%w", err)
	}
	resp.Body.Close()

	pkgType := inferPackageType(target)
	if resp.StatusCode == http.StatusNotFound {
		return DesktopUpdateProbe{URL: target, PackageType: pkgType, Available: false}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return DesktopUpdateProbe{}, fmt.Errorf("更新地址返回 HTTP %d", resp.StatusCode)
	}
	probe := DesktopUpdateProbe{
		URL:           target,
		PackageType:   pkgType,
		Available:     true,
		ServerVersion: strings.TrimSpace(resp.Header.Get("X-App-Version")),
	}
	if probe.ServerVersion == "" {
		probe.ServerVersion = parseVersionFromURL(target)
	}
	if resp.ContentLength > 0 {
		probe.Size = resp.ContentLength
	}
	if lm := strings.TrimSpace(resp.Header.Get("Last-Modified")); lm != "" {
		if parsed, parseErr := http.ParseTime(lm); parseErr == nil {
			probe.ModifiedAt = parsed.UTC().Format(time.RFC3339)
		}
	}
	if sidecar := a.fetchSidecarSHA256(ctx, target); sidecar != "" {
		probe.SHA256 = sidecar
		probe.UpToDate = a.isPackageUpToDate(sidecar, currentHash)
	}
	return probe, nil
}

func (a *App) emitUpdateProgress(p DesktopUpdateProgress) {
	if a.application != nil {
		a.application.Event.Emit("desktop:update-progress", p)
	}
}

func isValidZipHeader(header []byte) bool {
	return len(header) >= 4 && header[0] == 'P' && header[1] == 'K' && header[2] == 0x03 && header[3] == 0x04
}

func isMainDesktopExeEntry(relPath, targetExeName string) bool {
	clean := filepath.ToSlash(filepath.Clean(relPath))
	if strings.Contains(clean, "/") {
		return false
	}
	lower := strings.ToLower(clean)
	return lower == strings.ToLower(targetExeName) || lower == strings.ToLower(gateway.DefaultDesktopWindowsExe)
}

func extractZipAndStageExe(zipPath, exePath string, expectWindowsPE bool) (string, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", fmt.Errorf("更新压缩包格式无效：%w", err)
	}
	defer zr.Close()

	installDir := filepath.Dir(exePath)
	targetExeName := filepath.Base(exePath)

	// Locate main executable entry (prefer exact/default name at root, fallback to sole root .exe).
	var mainEntry *zip.File
	var rootExes []*zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean := filepath.ToSlash(filepath.Clean(f.Name))
		if clean == "." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			return "", fmt.Errorf("更新压缩包包含非法路径：%s", f.Name)
		}
		if isMainDesktopExeEntry(clean, targetExeName) {
			mainEntry = f
		}
		if !strings.Contains(clean, "/") && strings.HasSuffix(strings.ToLower(clean), ".exe") {
			rootExes = append(rootExes, f)
		}
	}
	if mainEntry == nil && len(rootExes) == 1 {
		mainEntry = rootExes[0]
	}
	if mainEntry == nil {
		return "", fmt.Errorf("更新压缩包中未找到主程序（%s）", gateway.DefaultDesktopWindowsExe)
	}

	var totalExtracted int64
	copyLimited := func(dst io.Writer, src io.Reader) (int64, error) {
		remaining := maxDesktopUncompressedSize - totalExtracted
		if remaining <= 0 {
			return 0, fmt.Errorf("更新压缩包解压体积超过限制")
		}
		n, err := io.Copy(dst, io.LimitReader(src, remaining+1))
		totalExtracted += n
		if totalExtracted > maxDesktopUncompressedSize {
			return n, fmt.Errorf("更新压缩包解压体积超过限制")
		}
		return n, err
	}

	// 1. Stage main executable first and validate PE header before touching companion files.
	stagedExeFile, err := os.CreateTemp(installDir, ".ssh-gateway-exe-*")
	if err != nil {
		return "", fmt.Errorf("创建临时主程序文件失败：%w", err)
	}
	stagedExePath := stagedExeFile.Name()
	cleanupStaged := true
	defer func() {
		if cleanupStaged {
			_ = os.Remove(stagedExePath)
		}
	}()

	rc, err := mainEntry.Open()
	if err != nil {
		stagedExeFile.Close()
		return "", fmt.Errorf("读取压缩包主程序失败：%w", err)
	}
	written, err := copyLimited(stagedExeFile, rc)
	rc.Close()
	if err != nil {
		stagedExeFile.Close()
		return "", fmt.Errorf("解压主程序失败：%w", err)
	}
	if err := stagedExeFile.Close(); err != nil {
		return "", fmt.Errorf("保存主程序失败：%w", err)
	}
	if written == 0 {
		return "", fmt.Errorf("压缩包中的主程序为空")
	}
	if expectWindowsPE {
		f, err := os.Open(stagedExePath)
		if err != nil {
			return "", err
		}
		var sig [2]byte
		n, _ := io.ReadFull(f, sig[:])
		f.Close()
		if n < 2 || sig[0] != 'M' || sig[1] != 'Z' {
			return "", fmt.Errorf("压缩包中的主程序不是有效的 Windows 可执行文件")
		}
	}

	// 2. Extract companion files (agents/*, PORTABLE.txt, etc.) atomically.
	for _, f := range zr.File {
		if f == mainEntry || f.FileInfo().IsDir() {
			continue
		}
		rel := filepath.FromSlash(filepath.Clean(f.Name))
		if rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return "", fmt.Errorf("更新压缩包包含非法路径：%s", f.Name)
		}
		destPath := filepath.Join(installDir, rel)
		if !strings.HasPrefix(filepath.Clean(destPath), filepath.Clean(installDir)+string(os.PathSeparator)) {
			return "", fmt.Errorf("更新压缩包路径越界：%s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
			return "", fmt.Errorf("创建更新目录失败：%w", err)
		}
		tmpCompanion, err := os.CreateTemp(filepath.Dir(destPath), ".ssh-gateway-part-*")
		if err != nil {
			return "", fmt.Errorf("创建临时附属文件失败：%w", err)
		}
		tmpCompanionPath := tmpCompanion.Name()
		entryReader, err := f.Open()
		if err != nil {
			tmpCompanion.Close()
			_ = os.Remove(tmpCompanionPath)
			return "", fmt.Errorf("读取压缩包文件 %s 失败：%w", f.Name, err)
		}
		_, copyErr := copyLimited(tmpCompanion, entryReader)
		entryReader.Close()
		closeErr := tmpCompanion.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(tmpCompanionPath)
			if copyErr != nil {
				return "", fmt.Errorf("解压文件 %s 失败：%w", f.Name, copyErr)
			}
			return "", fmt.Errorf("保存文件 %s 失败：%w", f.Name, closeErr)
		}
		if runtime.GOOS != "windows" && f.Mode().Perm()&0111 != 0 {
			_ = os.Chmod(tmpCompanionPath, 0755)
		}
		if err := os.Rename(tmpCompanionPath, destPath); err != nil {
			_ = os.Remove(tmpCompanionPath)
			return "", fmt.Errorf("更新附属文件 %s 失败：%w", rel, err)
		}
	}

	cleanupStaged = false
	return stagedExePath, nil
}

func (a *App) ApplyManualUpdate(rawURL string) error {
	target := strings.TrimSpace(rawURL)
	if target == "" {
		target = a.GetUpdateConfig().EffectiveURL
	}
	target, err := normalizeDownloadURL(target)
	if err != nil {
		return err
	}

	a.updates.mu.Lock()
	if a.updates.running {
		a.updates.mu.Unlock()
		return fmt.Errorf("正在执行更新，请稍候")
	}
	a.updates.running = true
	a.updates.mu.Unlock()
	defer func() {
		a.updates.mu.Lock()
		a.updates.running = false
		a.updates.mu.Unlock()
	}()

	exePath, err := a.resolveExecutablePath()
	if err != nil {
		return err
	}

	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}

	expectedSHA256 := ""
	if feedURL, isFeed := resolveDesktopFeedURL(target); isFeed {
		feedCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		probe, feedErr := a.probeFeed(feedCtx, feedURL, "")
		cancel()
		if feedErr != nil {
			return feedErr
		}
		if !probe.Available || probe.URL == "" {
			return fmt.Errorf("更新目录中未找到可用的安装包")
		}
		target = probe.URL
		expectedSHA256 = probe.SHA256
	} else if pkg, ok := a.probeServerPackageMeta(target); ok && pkg.Available && pkg.SHA256 != "" {
		expectedSHA256 = pkg.SHA256
	} else {
		sidecarCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		expectedSHA256 = a.fetchSidecarSHA256(sidecarCtx, target)
		cancel()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ssh-gateway/"+updater.Version)

	a.emitUpdateProgress(DesktopUpdateProgress{Phase: "downloading", Percent: 0})
	resp, err := a.updateHTTPClient(target).Do(req)
	if err != nil {
		return fmt.Errorf("下载更新失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载更新失败：HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxDesktopUpdateBytes {
		return fmt.Errorf("更新文件超过大小限制")
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(exePath), ".ssh-gateway-update-*")
	if err != nil {
		return fmt.Errorf("创建临时更新文件失败：%w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	var header [4]byte
	headerLen := 0
	lastEmit := time.Time{}

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if downloaded+int64(n) > maxDesktopUpdateBytes {
				tmpFile.Close()
				return fmt.Errorf("更新文件超过大小限制")
			}
			if headerLen < len(header) {
				need := len(header) - headerLen
				if n < need {
					need = n
				}
				copy(header[headerLen:], buf[:need])
				headerLen += need
			}
			if _, werr := tmpFile.Write(buf[:n]); werr != nil {
				tmpFile.Close()
				return fmt.Errorf("写入更新文件失败：%w", werr)
			}
			hasher.Write(buf[:n])
			downloaded += int64(n)
			if lastEmit.IsZero() || time.Since(lastEmit) >= 120*time.Millisecond {
				pct := 0
				if total > 0 {
					pct = int((downloaded * 100) / total)
					if pct > 100 {
						pct = 100
					}
				}
				a.emitUpdateProgress(DesktopUpdateProgress{
					Phase:      "downloading",
					Downloaded: downloaded,
					Total:      total,
					Percent:    pct,
				})
				lastEmit = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			tmpFile.Close()
			return fmt.Errorf("下载更新中断：%w", readErr)
		}
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("保存更新文件失败：%w", err)
	}
	if downloaded == 0 {
		return fmt.Errorf("下载的更新文件为空")
	}

	a.emitUpdateProgress(DesktopUpdateProgress{
		Phase:      "verifying",
		Downloaded: downloaded,
		Total:      total,
		Percent:    100,
	})

	actualSHA256 := hex.EncodeToString(hasher.Sum(nil))
	if expectedSHA256 != "" && !strings.EqualFold(actualSHA256, expectedSHA256) {
		return fmt.Errorf("更新文件校验失败（SHA-256 不匹配）")
	}

	isWindowsExe := runtime.GOOS == "windows" || strings.HasSuffix(strings.ToLower(exePath), ".exe")
	isZip := isValidZipHeader(header[:headerLen]) || inferPackageType(target) == "zip"

	stagedPath := tmpPath
	cleanupStaged := false
	if isZip {
		a.emitUpdateProgress(DesktopUpdateProgress{
			Phase:      "extracting",
			Downloaded: downloaded,
			Total:      total,
			Percent:    100,
		})
		extractedExe, err := extractZipAndStageExe(tmpPath, exePath, isWindowsExe)
		if err != nil {
			return err
		}
		stagedPath = extractedExe
		cleanupStaged = true
		defer func() {
			if cleanupStaged {
				_ = os.Remove(stagedPath)
			}
		}()
	} else if isWindowsExe {
		if headerLen < 2 || header[0] != 'M' || header[1] != 'Z' {
			return fmt.Errorf("下载的文件不是有效的 Windows 可执行程序")
		}
	}

	a.emitUpdateProgress(DesktopUpdateProgress{
		Phase:      "installing",
		Downloaded: downloaded,
		Total:      total,
		Percent:    100,
	})

	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	if runtime.GOOS == "windows" {
		if err := os.Rename(exePath, oldPath); err != nil {
			return fmt.Errorf("替换当前程序失败：%w", err)
		}
		if err := os.Rename(stagedPath, exePath); err != nil {
			_ = os.Rename(oldPath, exePath)
			return fmt.Errorf("写入新版本程序失败：%w", err)
		}
	} else {
		if err := os.Chmod(stagedPath, 0755); err != nil {
			return fmt.Errorf("设置新版本可执行权限失败：%w", err)
		}
		if err := os.Rename(stagedPath, exePath); err != nil {
			return fmt.Errorf("替换当前程序失败：%w", err)
		}
	}
	if isZip {
		cleanupStaged = false
	} else {
		cleanupTmp = false
	}

	a.mu.Lock()
	a.lastUpdateSHA256 = actualSHA256
	a.persistServerPreferenceLocked()
	a.mu.Unlock()

	a.emitUpdateProgress(DesktopUpdateProgress{
		Phase:      "restarting",
		Downloaded: downloaded,
		Total:      total,
		Percent:    100,
	})

	a.updates.mu.Lock()
	relaunchFn := a.updates.relaunch
	quitFn := a.updates.quit
	a.updates.mu.Unlock()
	if relaunchFn == nil {
		relaunchFn = relaunchUpdatedExecutable
	}
	if err := relaunchFn(exePath, oldPath); err != nil {
		return err
	}

	if quitFn != nil {
		quitFn()
	} else if a.application != nil {
		go func() {
			time.Sleep(250 * time.Millisecond)
			a.exit.confirm()
			a.application.Quit()
		}()
	}
	return nil
}
