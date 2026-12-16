package gateway

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"time"
)

func (e *gatewayRemoteExecutor) resolveAuthorizedVNCTarget(ctx context.Context, execTargetID string) (record, string, error) {
	reqTargetID := strings.TrimSpace(execTargetID)
	if reqTargetID == "" {
		reqTargetID = e.targetID
	}
	if !identifier.MatchString(reqTargetID) || !e.web.canAccess(e.req, reqTargetID) {
		return record{}, "", fail(403, "当前账号无权访问该目标服务器")
	}
	var selected record
	var err error
	if reqTargetID != e.targetID {
		selected, err = e.web.store.connectionRecord(ctx, reqTargetID, "")
	} else {
		selected, err = e.web.selectedConnection(e.req.WithContext(ctx))
	}
	if err != nil {
		return record{}, "", err
	}
	addr, addrErr := net.ResolveTCPAddr("tcp", e.req.RemoteAddr)
	if addrErr != nil || !selected.Enabled || !e.web.store.sourceAllowed(ctx, selected.Target, addr) {
		return record{}, "", fail(403, "当前来源不允许访问，或目标已禁用")
	}
	if !selected.VNCEnabled {
		return record{}, "", fail(400, "该目标未启用远程桌面（VNC），请先在目标设置中启用")
	}
	password, err := e.web.store.resolveTargetVNCPassword(ctx, selected.Target)
	if err != nil {
		return record{}, "", err
	}
	return selected, password, nil
}

func (e *gatewayRemoteExecutor) captureDesktopScreenshot(ctx context.Context, execTargetID string) (string, *AIImage, error) {
	selected, password, err := e.resolveAuthorizedVNCTarget(ctx, execTargetID)
	if err != nil {
		return "", nil, err
	}
	opCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	conn, cleanup, err := e.web.store.dialTargetVNC(opCtx, selected)
	if err != nil {
		return "", nil, fmt.Errorf("连接目标远程桌面失败：%w", err)
	}
	defer cleanup()

	shot, err := CaptureVNCScreenshot(opCtx, conn, password, vncDefaultCaptureMaxWidth)
	if err != nil {
		return "", nil, err
	}
	e.web.store.logEvent(selected.ID, sourceIP(e.req), fmt.Sprintf("AI 抓取远程桌面截图（%dx%d）", shot.Width, shot.Height))

	img := &AIImage{
		Name:     fmt.Sprintf("%s-desktop.jpg", selected.ID),
		MimeType: "image/jpeg",
		Data:     base64.StdEncoding.EncodeToString(shot.JPEG),
	}
	summary := fmt.Sprintf("已抓取远程桌面截图（输出 %dx%d，原始分辨率 %dx%d", shot.Width, shot.Height, shot.OrigWidth, shot.OrigHeight)
	if shot.DesktopName != "" {
		summary += "，桌面：" + shot.DesktopName
	}
	summary += fmt.Sprintf("，JPEG %.1f KiB）。如需点击/移动，可将 ref_width=%d, ref_height=%d 与截图坐标一并传入 remote_desktop_action。", float64(len(shot.JPEG))/1024.0, shot.Width, shot.Height)
	return summary, img, nil
}

func (e *gatewayRemoteExecutor) recordDesktopGIF(ctx context.Context, execTargetID string, durationSec, fps int) (string, *AIImage, error) {
	selected, password, err := e.resolveAuthorizedVNCTarget(ctx, execTargetID)
	if err != nil {
		return "", nil, err
	}
	if durationSec <= 0 {
		durationSec = 5
	}
	if durationSec > 15 {
		durationSec = 15
	}
	if fps <= 0 {
		fps = 3
	}
	if fps > 6 {
		fps = 6
	}
	opCtx, cancel := context.WithTimeout(ctx, time.Duration(durationSec+20)*time.Second)
	defer cancel()

	conn, cleanup, err := e.web.store.dialTargetVNC(opCtx, selected)
	if err != nil {
		return "", nil, fmt.Errorf("连接目标远程桌面失败：%w", err)
	}
	defer cleanup()

	rec, err := RecordVNCGIF(opCtx, conn, password, durationSec, fps, vncDefaultGIFMaxWidth)
	if err != nil {
		return "", nil, err
	}
	e.web.store.logEvent(selected.ID, sourceIP(e.req), fmt.Sprintf("AI 录制远程桌面 GIF（%dx%d，%d 帧）", rec.Width, rec.Height, rec.Frames))

	img := &AIImage{
		Name:     fmt.Sprintf("%s-desktop.gif", selected.ID),
		MimeType: "image/gif",
		Data:     base64.StdEncoding.EncodeToString(rec.GIF),
	}
	summary := fmt.Sprintf("已录制远程桌面 GIF（%dx%d，共 %d 帧，耗时 %.1fs，GIF %.1f KiB", rec.Width, rec.Height, rec.Frames, float64(rec.DurationMs)/1000.0, float64(len(rec.GIF))/1024.0)
	if rec.DesktopName != "" {
		summary += "，桌面：" + rec.DesktopName
	}
	summary += "）。"
	return summary, img, nil
}

func (e *gatewayRemoteExecutor) performDesktopAction(ctx context.Context, execTargetID string, action VNCAction) (string, error) {
	selected, password, err := e.resolveAuthorizedVNCTarget(ctx, execTargetID)
	if err != nil {
		return "", err
	}
	opCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	conn, cleanup, err := e.web.store.dialTargetVNC(opCtx, selected)
	if err != nil {
		return "", fmt.Errorf("连接目标远程桌面失败：%w", err)
	}
	defer cleanup()

	result, err := PerformVNCAction(opCtx, conn, password, action)
	if err != nil {
		return "", err
	}
	e.web.store.logEvent(selected.ID, sourceIP(e.req), "AI 执行远程桌面操作："+truncateAudit(summarizeVNCAction(action)))
	return result, nil
}

func intArg(args map[string]any, key string) int {
	v, ok := args[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	default:
		return 0
	}
}

func boolArg(args map[string]any, key string) bool {
	if v, ok := args[key].(bool); ok {
		return v
	}
	return false
}

func stringSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	switch items := raw.(type) {
	case []string:
		return items
	case []any:
		out := make([]string, 0, len(items))
		for _, item := range items {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}

func parseVNCActionFromArgs(args map[string]any) (VNCAction, error) {
	actionName := ""
	if s, ok := args["action"].(string); ok {
		actionName = strings.ToLower(strings.TrimSpace(s))
	}
	if actionName == "" {
		return VNCAction{}, fmt.Errorf("action is required")
	}
	act := VNCAction{
		Action:    actionName,
		X:         intArg(args, "x"),
		Y:         intArg(args, "y"),
		Double:    boolArg(args, "double"),
		Delta:     intArg(args, "delta"),
		Keys:      stringSliceArg(args, "keys"),
		RefWidth:  intArg(args, "ref_width"),
		RefHeight: intArg(args, "ref_height"),
	}
	if s, ok := args["button"].(string); ok {
		act.Button = strings.ToLower(strings.TrimSpace(s))
	}
	if s, ok := args["text"].(string); ok {
		act.Text = s
	}
	switch act.Action {
	case "click", "move", "scroll":
		if act.X < 0 || act.Y < 0 {
			return VNCAction{}, fmt.Errorf("x 和 y 坐标不能为负数")
		}
	case "type":
		if act.Text == "" {
			return VNCAction{}, fmt.Errorf("text is required for action=type")
		}
	case "key":
		if len(act.Keys) == 0 {
			return VNCAction{}, fmt.Errorf("keys is required for action=key")
		}
	default:
		return VNCAction{}, fmt.Errorf("unsupported action: %s", act.Action)
	}
	return act, nil
}

func summarizeVNCAction(a VNCAction) string {
	switch a.Action {
	case "click":
		btn := a.Button
		if btn == "" {
			btn = "left"
		}
		if a.Double {
			return fmt.Sprintf("双击(%s) (%d, %d)", btn, a.X, a.Y)
		}
		return fmt.Sprintf("单击(%s) (%d, %d)", btn, a.X, a.Y)
	case "move":
		return fmt.Sprintf("移动鼠标到 (%d, %d)", a.X, a.Y)
	case "scroll":
		return fmt.Sprintf("在 (%d, %d) 滚动 %d", a.X, a.Y, a.Delta)
	case "type":
		return fmt.Sprintf("输入文本（%d 字符）", len([]rune(a.Text)))
	case "key":
		return fmt.Sprintf("发送按键 %s", strings.Join(a.Keys, "+"))
	default:
		return a.Action
	}
}
