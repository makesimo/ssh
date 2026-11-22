//go:build windows

package main

import (
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
	gateway "ssh-gateway"
)

var (
	windowIconsOnce  sync.Once
	largeWindowIcon  w32.HICON
	smallWindowIcon  w32.HICON
	user32DLL        = windows.NewLazySystemDLL("user32.dll")
	procLoadImageW   = user32DLL.NewProc("LoadImageW")
	procGetSysMetric = user32DLL.NewProc("GetSystemMetrics")
)

const (
	imageIcon    = 1
	lrShared     = 0x00008000
	smCXIcon     = 11
	smCYIcon     = 12
	smCXSmallIco = 49
	smCYSmallIco = 50
)

func loadResourceIcon(instance w32.HINSTANCE, resID uint16, cxMetric, cyMetric int) w32.HICON {
	cx, _, _ := procGetSysMetric.Call(uintptr(cxMetric))
	cy, _, _ := procGetSysMetric.Call(uintptr(cyMetric))
	handle, _, _ := procLoadImageW.Call(uintptr(instance), uintptr(resID), imageIcon, cx, cy, lrShared)
	return w32.HICON(handle)
}

func resolveWindowIcons() (w32.HICON, w32.HICON) {
	windowIconsOnce.Do(func() {
		instance := w32.GetModuleHandle("")
		largeWindowIcon = loadResourceIcon(instance, w32.RT_ICON, smCXIcon, smCYIcon)
		smallWindowIcon = loadResourceIcon(instance, w32.RT_ICON, smCXSmallIco, smCYSmallIco)
		if largeWindowIcon == 0 {
			largeWindowIcon, _ = w32.CreateLargeHIconFromImage(gateway.DesktopIcon())
		}
		if smallWindowIcon == 0 {
			smallWindowIcon, _ = w32.CreateSmallHIconFromImage(gateway.DesktopIcon())
		}
	})
	return largeWindowIcon, smallWindowIcon
}

func applyWindowIcon(window application.Window) {
	native := window.NativeWindow()
	if native == nil {
		return
	}
	hwnd := w32.HWND(native)
	large, small := resolveWindowIcons()
	if large != 0 {
		w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_BIG, large)
	}
	if small != 0 {
		w32.SendMessage(hwnd, w32.WM_SETICON, w32.ICON_SMALL, small)
	}
}

func attachWindowIcon(window application.Window) {
	window.OnWindowEvent(events.Windows.WindowShow, func(*application.WindowEvent) {
		applyWindowIcon(window)
	})
}
