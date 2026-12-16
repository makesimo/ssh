package gateway

import (
	"bytes"
	"context"
	"crypto/des"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"io"
	"math/bits"
	"net"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	rfbSecInvalid = 0
	rfbSecNone    = 1
	rfbSecVNCAuth = 2

	rfbMsgSetPixelFormat           = 0
	rfbMsgSetEncodings             = 2
	rfbMsgFramebufferUpdateRequest = 3
	rfbMsgKeyEvent                 = 4
	rfbMsgPointerEvent             = 5

	rfbSrvFramebufferUpdate    = 0
	rfbSrvSetColourMapEntries  = 1
	rfbSrvBell                 = 2
	rfbSrvServerCutText        = 3
	vncDefaultCaptureMaxWidth  = 1280
	vncDefaultGIFMaxWidth      = 800
	vncMaxFramebufferDimension = 8192
)

type VNCScreenshotResult struct {
	JPEG        []byte
	Width       int
	Height      int
	OrigWidth   int
	OrigHeight  int
	DesktopName string
}

type VNCGIFResult struct {
	GIF         []byte
	Width       int
	Height      int
	OrigWidth   int
	OrigHeight  int
	Frames      int
	DurationMs  int64
	DesktopName string
}

type VNCAction struct {
	Action    string   `json:"action"`               // click | move | scroll | type | key
	X         int      `json:"x,omitempty"`          // pixel X (in screenshot or framebuffer coords)
	Y         int      `json:"y,omitempty"`          // pixel Y
	Button    string   `json:"button,omitempty"`     // left | right | middle
	Double    bool     `json:"double,omitempty"`     // double click
	Delta     int      `json:"delta,omitempty"`      // scroll ticks (+up, -down)
	Text      string   `json:"text,omitempty"`       // text to type
	Keys      []string `json:"keys,omitempty"`       // key combo e.g. ["ctrl","c"]
	RefWidth  int      `json:"ref_width,omitempty"`  // optional screenshot width for scaling
	RefHeight int      `json:"ref_height,omitempty"` // optional screenshot height for scaling
}

type rfbClient struct {
	conn        net.Conn
	fbWidth     int
	fbHeight    int
	desktopName string
}

func vncEncryptChallenge(challenge []byte, password string) ([]byte, error) {
	var key [8]byte
	copy(key[:], []byte(password))
	for i := range key {
		key[i] = bits.Reverse8(key[i])
	}
	block, err := des.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	out := make([]byte, 16)
	block.Encrypt(out[0:8], challenge[0:8])
	block.Encrypt(out[8:16], challenge[8:16])
	return out, nil
}

// authenticateRFBConnection completes the RFB version and security handshake
// (up to right before ClientInit) against a remote VNC server.
func authenticateRFBConnection(ctx context.Context, conn net.Conn, password string) error {
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	var verBuf [12]byte
	if _, err := io.ReadFull(conn, verBuf[:]); err != nil {
		return fmt.Errorf("读取 VNC 协议版本失败：%w", err)
	}
	verStr := string(verBuf[:])
	if !strings.HasPrefix(verStr, "RFB ") {
		return fmt.Errorf("目标不是有效的 VNC 服务")
	}

	minor := 8
	if strings.HasPrefix(verStr, "RFB 003.003") {
		minor = 3
		if _, err := io.WriteString(conn, "RFB 003.003\n"); err != nil {
			return err
		}
	} else if strings.HasPrefix(verStr, "RFB 003.007") {
		minor = 7
		if _, err := io.WriteString(conn, "RFB 003.007\n"); err != nil {
			return err
		}
	} else {
		if _, err := io.WriteString(conn, "RFB 003.008\n"); err != nil {
			return err
		}
	}

	var chosenSec byte
	if minor == 3 {
		var secType uint32
		if err := binary.Read(conn, binary.BigEndian, &secType); err != nil {
			return fmt.Errorf("读取 VNC 安全类型失败：%w", err)
		}
		if secType == rfbSecInvalid {
			return fmt.Errorf("VNC 服务端拒绝连接：%s", readRFBReason(conn))
		}
		chosenSec = byte(secType)
	} else {
		var countBuf [1]byte
		if _, err := io.ReadFull(conn, countBuf[:]); err != nil {
			return fmt.Errorf("读取 VNC 安全类型列表失败：%w", err)
		}
		if countBuf[0] == 0 {
			return fmt.Errorf("VNC 服务端拒绝连接：%s", readRFBReason(conn))
		}
		types := make([]byte, countBuf[0])
		if _, err := io.ReadFull(conn, types); err != nil {
			return err
		}
		hasNone, hasVNCAuth := false, false
		for _, t := range types {
			if t == rfbSecNone {
				hasNone = true
			}
			if t == rfbSecVNCAuth {
				hasVNCAuth = true
			}
		}
		switch {
		case hasNone && password == "":
			chosenSec = rfbSecNone
		case hasVNCAuth:
			chosenSec = rfbSecVNCAuth
		case hasNone:
			chosenSec = rfbSecNone
		default:
			return fmt.Errorf("VNC 服务端不支持无密码或标准 VNC 密码认证（仅提供安全类型 %v）", types)
		}
		if _, err := conn.Write([]byte{chosenSec}); err != nil {
			return err
		}
	}

	switch chosenSec {
	case rfbSecNone:
		if minor >= 8 {
			if err := readRFBSecurityResult(conn); err != nil {
				return err
			}
		}
	case rfbSecVNCAuth:
		if password == "" {
			return fmt.Errorf("目标 VNC 需要密码认证，请在目标设置中填写 VNC 密码")
		}
		var challenge [16]byte
		if _, err := io.ReadFull(conn, challenge[:]); err != nil {
			return fmt.Errorf("读取 VNC 认证质询失败：%w", err)
		}
		resp, err := vncEncryptChallenge(challenge[:], password)
		if err != nil {
			return err
		}
		if _, err := conn.Write(resp); err != nil {
			return err
		}
		if err := readRFBSecurityResult(conn); err != nil {
			return err
		}
	default:
		return fmt.Errorf("不支持的 VNC 安全类型：%d", chosenSec)
	}
	return nil
}

// acceptRFBNoneClient completes an RFB 3.8 SecurityType=None handshake with a
// browser noVNC client after the gateway has already authenticated upstream.
func acceptRFBNoneClient(ctx context.Context, clientConn net.Conn) error {
	if deadline, ok := ctx.Deadline(); ok {
		_ = clientConn.SetDeadline(deadline)
	} else {
		_ = clientConn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	defer func() { _ = clientConn.SetDeadline(time.Time{}) }()

	if _, err := io.WriteString(clientConn, "RFB 003.008\n"); err != nil {
		return err
	}
	var clientVer [12]byte
	if _, err := io.ReadFull(clientConn, clientVer[:]); err != nil {
		return err
	}
	if !strings.HasPrefix(string(clientVer[:]), "RFB ") {
		return fmt.Errorf("无效的浏览器 VNC 协议版本")
	}
	if _, err := clientConn.Write([]byte{1, rfbSecNone}); err != nil {
		return err
	}
	var chosen [1]byte
	if _, err := io.ReadFull(clientConn, chosen[:]); err != nil {
		return err
	}
	if chosen[0] != rfbSecNone {
		return fmt.Errorf("浏览器选择了不支持的 VNC 安全类型：%d", chosen[0])
	}
	if _, err := clientConn.Write([]byte{0, 0, 0, 0}); err != nil {
		return err
	}
	return nil
}

func handshakeRFB(ctx context.Context, conn net.Conn, password string) (*rfbClient, error) {
	if err := authenticateRFBConnection(ctx, conn, password); err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	// ClientInit: shared-flag = 1（不踢掉其他 VNC 观看者）
	if _, err := conn.Write([]byte{1}); err != nil {
		return nil, err
	}

	// ServerInit: 2B width + 2B height + 16B pixelFormat + 4B nameLen + name
	var initHdr [24]byte
	if _, err := io.ReadFull(conn, initHdr[:]); err != nil {
		return nil, fmt.Errorf("读取 VNC ServerInit 失败：%w", err)
	}
	fbW := int(binary.BigEndian.Uint16(initHdr[0:2]))
	fbH := int(binary.BigEndian.Uint16(initHdr[2:4]))
	nameLen := binary.BigEndian.Uint32(initHdr[20:24])
	if fbW <= 0 || fbH <= 0 || fbW > vncMaxFramebufferDimension || fbH > vncMaxFramebufferDimension {
		return nil, fmt.Errorf("无效的 VNC 桌面分辨率：%dx%d", fbW, fbH)
	}
	desktopName := ""
	if nameLen > 0 && nameLen <= 4096 {
		nameBuf := make([]byte, nameLen)
		if _, err := io.ReadFull(conn, nameBuf); err != nil {
			return nil, err
		}
		desktopName = strings.TrimSpace(string(nameBuf))
	} else if nameLen > 4096 {
		if _, err := io.CopyN(io.Discard, conn, int64(nameLen)); err != nil {
			return nil, err
		}
	}

	return &rfbClient{
		conn:        conn,
		fbWidth:     fbW,
		fbHeight:    fbH,
		desktopName: desktopName,
	}, nil
}

func readRFBReason(conn net.Conn) string {
	var n uint32
	if err := binary.Read(conn, binary.BigEndian, &n); err != nil || n == 0 || n > 1024 {
		return "unknown"
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(buf))
}

func readRFBSecurityResult(conn net.Conn) error {
	var status uint32
	if err := binary.Read(conn, binary.BigEndian, &status); err != nil {
		return fmt.Errorf("读取 VNC 认证结果失败：%w", err)
	}
	if status != 0 {
		return fmt.Errorf("VNC 认证失败（%s）", readRFBReason(conn))
	}
	return nil
}

func (c *rfbClient) setRGBXPixelFormatAndRawEncoding() error {
	// SetPixelFormat (20 bytes): 32bpp, depth 24, little-endian, true-color, R=0, G=8, B=16
	var pf [20]byte
	pf[0] = rfbMsgSetPixelFormat
	pf[4] = 32  // bits-per-pixel
	pf[5] = 24  // depth
	pf[6] = 0   // big-endian-flag = 0 (little-endian)
	pf[7] = 1   // true-color-flag = 1
	binary.BigEndian.PutUint16(pf[8:10], 255)
	binary.BigEndian.PutUint16(pf[10:12], 255)
	binary.BigEndian.PutUint16(pf[12:14], 255)
	pf[14] = 0  // red-shift
	pf[15] = 8  // green-shift
	pf[16] = 16 // blue-shift
	if _, err := c.conn.Write(pf[:]); err != nil {
		return err
	}

	// SetEncodings: 1 encoding = Raw (0)
	var enc [8]byte
	enc[0] = rfbMsgSetEncodings
	binary.BigEndian.PutUint16(enc[2:4], 1)
	binary.BigEndian.PutUint32(enc[4:8], 0)
	_, err := c.conn.Write(enc[:])
	return err
}

func CaptureVNCScreenshot(ctx context.Context, conn net.Conn, password string, maxWidth int) (*VNCScreenshotResult, error) {
	if maxWidth <= 0 {
		maxWidth = vncDefaultCaptureMaxWidth
	}
	client, err := handshakeRFB(ctx, conn, password)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	if err := client.setRGBXPixelFormatAndRawEncoding(); err != nil {
		return nil, fmt.Errorf("设置 VNC 像素格式失败：%w", err)
	}

	// FramebufferUpdateRequest (10 bytes): incremental=0, full screen
	var req [10]byte
	req[0] = rfbMsgFramebufferUpdateRequest
	req[1] = 0
	binary.BigEndian.PutUint16(req[2:4], 0)
	binary.BigEndian.PutUint16(req[4:6], 0)
	binary.BigEndian.PutUint16(req[6:8], uint16(client.fbWidth))
	binary.BigEndian.PutUint16(req[8:10], uint16(client.fbHeight))
	if _, err := conn.Write(req[:]); err != nil {
		return nil, fmt.Errorf("请求 VNC 桌面帧失败：%w", err)
	}

	img := image.NewRGBA(image.Rect(0, 0, client.fbWidth, client.fbHeight))
	gotFrame := false
	for !gotFrame {
		var msgType [1]byte
		if _, err := io.ReadFull(conn, msgType[:]); err != nil {
			return nil, fmt.Errorf("读取 VNC 帧消息失败：%w", err)
		}
		switch msgType[0] {
		case rfbSrvFramebufferUpdate:
			var hdr [3]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return nil, err
			}
			numRects := int(binary.BigEndian.Uint16(hdr[1:3]))
			for i := 0; i < numRects; i++ {
				var rh [12]byte
				if _, err := io.ReadFull(conn, rh[:]); err != nil {
					return nil, err
				}
				rx := int(binary.BigEndian.Uint16(rh[0:2]))
				ry := int(binary.BigEndian.Uint16(rh[2:4]))
				rw := int(binary.BigEndian.Uint16(rh[4:6]))
				rhgt := int(binary.BigEndian.Uint16(rh[6:8]))
				enc := int32(binary.BigEndian.Uint32(rh[8:12]))
				if enc != 0 {
					return nil, fmt.Errorf("不支持的 VNC 帧编码：%d", enc)
				}
				if rw == 0 || rhgt == 0 {
					continue
				}
				rowBytes := rw * 4
				rowBuf := make([]byte, rowBytes)
				for y := 0; y < rhgt; y++ {
					if _, err := io.ReadFull(conn, rowBuf); err != nil {
						return nil, err
					}
					py := ry + y
					if py < 0 || py >= client.fbHeight {
						continue
					}
					for x := 0; x < rw; x++ {
						px := rx + x
						if px < 0 || px >= client.fbWidth {
							continue
						}
						off := x * 4
						img.SetRGBA(px, py, color.RGBA{
							R: rowBuf[off],
							G: rowBuf[off+1],
							B: rowBuf[off+2],
							A: 255,
						})
					}
				}
			}
			gotFrame = true

		case rfbSrvSetColourMapEntries:
			var hdr [5]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return nil, err
			}
			count := int64(binary.BigEndian.Uint16(hdr[3:5]))
			if _, err := io.CopyN(io.Discard, conn, count*6); err != nil {
				return nil, err
			}

		case rfbSrvBell:
			// 1-byte message, nothing else to read.

		case rfbSrvServerCutText:
			var hdr [7]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return nil, err
			}
			n := int64(binary.BigEndian.Uint32(hdr[3:7]))
			if _, err := io.CopyN(io.Discard, conn, n); err != nil {
				return nil, err
			}

		default:
			return nil, fmt.Errorf("收到未知 VNC 消息类型：%d", msgType[0])
		}
	}

	outImg := downscaleRGBA(img, maxWidth)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, outImg, &jpeg.Options{Quality: 80}); err != nil {
		return nil, fmt.Errorf("编码桌面截图失败：%w", err)
	}
	b := outImg.Bounds()
	return &VNCScreenshotResult{
		JPEG:        buf.Bytes(),
		Width:       b.Dx(),
		Height:      b.Dy(),
		OrigWidth:   client.fbWidth,
		OrigHeight:  client.fbHeight,
		DesktopName: client.desktopName,
	}, nil
}

func (c *rfbClient) requestAndApplyFrame(img *image.RGBA, incremental bool) error {
	var req [10]byte
	req[0] = rfbMsgFramebufferUpdateRequest
	if incremental {
		req[1] = 1
	}
	binary.BigEndian.PutUint16(req[6:8], uint16(c.fbWidth))
	binary.BigEndian.PutUint16(req[8:10], uint16(c.fbHeight))
	if _, err := c.conn.Write(req[:]); err != nil {
		return fmt.Errorf("请求 VNC 桌面帧失败：%w", err)
	}

	for {
		var msgType [1]byte
		if _, err := io.ReadFull(c.conn, msgType[:]); err != nil {
			return fmt.Errorf("读取 VNC 帧消息失败：%w", err)
		}
		switch msgType[0] {
		case rfbSrvFramebufferUpdate:
			var hdr [3]byte
			if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
				return err
			}
			numRects := int(binary.BigEndian.Uint16(hdr[1:3]))
			for i := 0; i < numRects; i++ {
				var rh [12]byte
				if _, err := io.ReadFull(c.conn, rh[:]); err != nil {
					return err
				}
				rx := int(binary.BigEndian.Uint16(rh[0:2]))
				ry := int(binary.BigEndian.Uint16(rh[2:4]))
				rw := int(binary.BigEndian.Uint16(rh[4:6]))
				rhgt := int(binary.BigEndian.Uint16(rh[6:8]))
				enc := int32(binary.BigEndian.Uint32(rh[8:12]))
				if enc != 0 {
					return fmt.Errorf("不支持的 VNC 帧编码：%d", enc)
				}
				if rw == 0 || rhgt == 0 {
					continue
				}
				rowBuf := make([]byte, rw*4)
				for y := 0; y < rhgt; y++ {
					if _, err := io.ReadFull(c.conn, rowBuf); err != nil {
						return err
					}
					py := ry + y
					if py < 0 || py >= c.fbHeight {
						continue
					}
					for x := 0; x < rw; x++ {
						px := rx + x
						if px < 0 || px >= c.fbWidth {
							continue
						}
						off := x * 4
						img.SetRGBA(px, py, color.RGBA{
							R: rowBuf[off],
							G: rowBuf[off+1],
							B: rowBuf[off+2],
							A: 255,
						})
					}
				}
			}
			return nil
		case rfbSrvSetColourMapEntries:
			var hdr [5]byte
			if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
				return err
			}
			count := int64(binary.BigEndian.Uint16(hdr[3:5]))
			if _, err := io.CopyN(io.Discard, c.conn, count*6); err != nil {
				return err
			}
		case rfbSrvBell:
		case rfbSrvServerCutText:
			var hdr [7]byte
			if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
				return err
			}
			n := int64(binary.BigEndian.Uint32(hdr[3:7]))
			if _, err := io.CopyN(io.Discard, c.conn, n); err != nil {
				return err
			}
		default:
			return fmt.Errorf("收到未知 VNC 消息类型：%d", msgType[0])
		}
	}
}

func rgbaToPaletted(src *image.RGBA) *image.Paletted {
	b := src.Bounds()
	dst := image.NewPaletted(b, palette.Plan9)
	draw.FloydSteinberg.Draw(dst, b, src, b.Min)
	return dst
}

func RecordVNCGIF(ctx context.Context, conn net.Conn, password string, durationSec, fps, maxWidth int) (*VNCGIFResult, error) {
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
	if maxWidth <= 0 {
		maxWidth = vncDefaultGIFMaxWidth
	}

	client, err := handshakeRFB(ctx, conn, password)
	if err != nil {
		return nil, err
	}
	if err := client.setRGBXPixelFormatAndRawEncoding(); err != nil {
		return nil, fmt.Errorf("设置 VNC 像素格式失败：%w", err)
	}

	canvas := image.NewRGBA(image.Rect(0, 0, client.fbWidth, client.fbHeight))
	interval := time.Second / time.Duration(fps)
	delayCs := int(interval / (10 * time.Millisecond))
	if delayCs < 10 {
		delayCs = 10
	}
	totalFrames := durationSec * fps
	if totalFrames < 2 {
		totalFrames = 2
	}
	if totalFrames > 60 {
		totalFrames = 60
	}

	anim := &gif.GIF{LoopCount: 0}
	started := time.Now()
	var outW, outH int

	for i := 0; i < totalFrames; i++ {
		if ctx.Err() != nil {
			if len(anim.Image) == 0 {
				return nil, ctx.Err()
			}
			break
		}
		frameStart := time.Now()
		_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
		if err := client.requestAndApplyFrame(canvas, i > 0); err != nil {
			if len(anim.Image) > 0 {
				break
			}
			return nil, err
		}
		scaled := downscaleRGBA(canvas, maxWidth)
		b := scaled.Bounds()
		outW, outH = b.Dx(), b.Dy()
		anim.Image = append(anim.Image, rgbaToPaletted(scaled))
		anim.Delay = append(anim.Delay, delayCs)

		if i+1 < totalFrames {
			if wait := interval - time.Since(frameStart); wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
				case <-timer.C:
				}
			}
		}
	}
	_ = conn.SetDeadline(time.Time{})

	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, anim); err != nil {
		return nil, fmt.Errorf("编码桌面 GIF 失败：%w", err)
	}
	return &VNCGIFResult{
		GIF:         buf.Bytes(),
		Width:       outW,
		Height:      outH,
		OrigWidth:   client.fbWidth,
		OrigHeight:  client.fbHeight,
		Frames:      len(anim.Image),
		DurationMs:  time.Since(started).Milliseconds(),
		DesktopName: client.desktopName,
	}, nil
}

func downscaleRGBA(src *image.RGBA, maxWidth int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if maxWidth <= 0 || sw <= maxWidth {
		return src
	}
	dw := maxWidth
	dh := sh * dw / sw
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy := y * sh / dh
		for x := 0; x < dw; x++ {
			sx := x * sw / dw
			dst.SetRGBA(x, y, src.RGBAAt(sx, sy))
		}
	}
	return dst
}

func (c *rfbClient) sendPointer(mask byte, x, y int) error {
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if x >= c.fbWidth {
		x = c.fbWidth - 1
	}
	if y >= c.fbHeight {
		y = c.fbHeight - 1
	}
	var msg [6]byte
	msg[0] = rfbMsgPointerEvent
	msg[1] = mask
	binary.BigEndian.PutUint16(msg[2:4], uint16(x))
	binary.BigEndian.PutUint16(msg[4:6], uint16(y))
	_, err := c.conn.Write(msg[:])
	return err
}

func (c *rfbClient) sendKey(down bool, keysym uint32) error {
	var msg [8]byte
	msg[0] = rfbMsgKeyEvent
	if down {
		msg[1] = 1
	}
	binary.BigEndian.PutUint32(msg[4:8], keysym)
	_, err := c.conn.Write(msg[:])
	return err
}

func lookupVNCKeysym(name string) (uint32, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "enter", "return":
		return 0xFF0D, true
	case "tab":
		return 0xFF09, true
	case "esc", "escape":
		return 0xFF1B, true
	case "backspace", "bs":
		return 0xFF08, true
	case "delete", "del":
		return 0xFFFF, true
	case "space":
		return 0x0020, true
	case "up":
		return 0xFF52, true
	case "down":
		return 0xFF54, true
	case "left":
		return 0xFF51, true
	case "right":
		return 0xFF53, true
	case "home":
		return 0xFF50, true
	case "end":
		return 0xFF57, true
	case "pageup", "pgup":
		return 0xFF55, true
	case "pagedown", "pgdn":
		return 0xFF56, true
	case "ctrl", "control", "lctrl":
		return 0xFFE3, true
	case "shift", "lshift":
		return 0xFFE1, true
	case "alt", "lalt":
		return 0xFFE9, true
	case "win", "meta", "super", "cmd":
		return 0xFFEB, true
	case "f1":
		return 0xFFBE, true
	case "f2":
		return 0xFFBF, true
	case "f3":
		return 0xFFC0, true
	case "f4":
		return 0xFFC1, true
	case "f5":
		return 0xFFC2, true
	case "f6":
		return 0xFFC3, true
	case "f7":
		return 0xFFC4, true
	case "f8":
		return 0xFFC5, true
	case "f9":
		return 0xFFC6, true
	case "f10":
		return 0xFFC7, true
	case "f11":
		return 0xFFC8, true
	case "f12":
		return 0xFFC9, true
	}
	if utf8.RuneCountInString(name) == 1 {
		r, _ := utf8.DecodeRuneInString(name)
		return runeToKeysym(r), true
	}
	return 0, false
}

func runeToKeysym(r rune) uint32 {
	switch r {
	case '\n', '\r':
		return 0xFF0D
	case '\t':
		return 0xFF09
	}
	if r >= 0x20 && r <= 0x7E {
		return uint32(r)
	}
	return 0x01000000 | uint32(r)
}

func scaleVNCCoord(val, ref, actual int) int {
	if ref > 0 && actual > 0 && ref != actual {
		return val * actual / ref
	}
	return val
}

func PerformVNCAction(ctx context.Context, conn net.Conn, password string, action VNCAction) (string, error) {
	client, err := handshakeRFB(ctx, conn, password)
	if err != nil {
		return "", err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }()

	x := scaleVNCCoord(action.X, action.RefWidth, client.fbWidth)
	y := scaleVNCCoord(action.Y, action.RefHeight, client.fbHeight)

	switch strings.ToLower(strings.TrimSpace(action.Action)) {
	case "move":
		if err := client.sendPointer(0, x, y); err != nil {
			return "", err
		}
		return fmt.Sprintf("已将鼠标移动到 (%d, %d)", x, y), nil

	case "click":
		var mask byte = 1
		btnLabel := "左键"
		switch strings.ToLower(strings.TrimSpace(action.Button)) {
		case "", "left":
			mask = 1
			btnLabel = "左键"
		case "middle":
			mask = 2
			btnLabel = "中键"
		case "right":
			mask = 4
			btnLabel = "右键"
		default:
			return "", fmt.Errorf("不支持的鼠标按键：%q", action.Button)
		}
		clicks := 1
		if action.Double {
			clicks = 2
		}
		for i := 0; i < clicks; i++ {
			if err := client.sendPointer(0, x, y); err != nil {
				return "", err
			}
			if err := client.sendPointer(mask, x, y); err != nil {
				return "", err
			}
			if err := client.sendPointer(0, x, y); err != nil {
				return "", err
			}
			if i+1 < clicks {
				time.Sleep(40 * time.Millisecond)
			}
		}
		if action.Double {
			return fmt.Sprintf("已在 (%d, %d) 双击%s", x, y, btnLabel), nil
		}
		return fmt.Sprintf("已在 (%d, %d) 单击%s", x, y, btnLabel), nil

	case "scroll":
		delta := action.Delta
		if delta == 0 {
			delta = -3
		}
		var mask byte = 8 // button 4 = scroll up
		dir := "向上"
		ticks := delta
		if delta < 0 {
			mask = 16 // button 5 = scroll down
			dir = "向下"
			ticks = -delta
		}
		if ticks > 20 {
			ticks = 20
		}
		for i := 0; i < ticks; i++ {
			if err := client.sendPointer(mask, x, y); err != nil {
				return "", err
			}
			if err := client.sendPointer(0, x, y); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("已在 (%d, %d) %s滚动 %d 格", x, y, dir, ticks), nil

	case "type":
		if action.Text == "" {
			return "", fmt.Errorf("输入文本不能为空")
		}
		if len(action.Text) > 2048 {
			return "", fmt.Errorf("单次输入文本不能超过 2048 字节")
		}
		for _, r := range action.Text {
			ks := runeToKeysym(r)
			if err := client.sendKey(true, ks); err != nil {
				return "", err
			}
			if err := client.sendKey(false, ks); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("已输入 %d 个字符", utf8.RuneCountInString(action.Text)), nil

	case "key":
		if len(action.Keys) == 0 || len(action.Keys) > 6 {
			return "", fmt.Errorf("keys 必须包含 1～6 个按键名称")
		}
		syms := make([]uint32, 0, len(action.Keys))
		for _, k := range action.Keys {
			sym, ok := lookupVNCKeysym(k)
			if !ok {
				return "", fmt.Errorf("未知按键名称：%q", k)
			}
			syms = append(syms, sym)
		}
		for _, sym := range syms {
			if err := client.sendKey(true, sym); err != nil {
				return "", err
			}
		}
		for i := len(syms) - 1; i >= 0; i-- {
			if err := client.sendKey(false, syms[i]); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("已发送按键：%s", strings.Join(action.Keys, "+")), nil

	default:
		return "", fmt.Errorf("不支持的桌面操作类型：%q", action.Action)
	}
}
