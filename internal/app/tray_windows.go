//go:build windows

package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/0xDive/jeyvo/internal/webui"
)

var windowsTrayIcon = webui.TrayICO()

const (
	wmClose         = 0x0010
	wmDestroy       = 0x0002
	wmUserTray      = 0x8000 + 38
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	nimAdd          = 0
	nimDelete       = 2
	nifMessage      = 0x0001
	nifIcon         = 0x0002
	nifTip          = 0x0004
	mfString        = 0
	mfSeparator     = 0x0800
	tpmReturnCmd    = 0x0100
	tpmRightButton  = 0x0002
)

type winPoint struct{ X, Y int32 }
type winMessage struct {
	HWnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       winPoint
	LPrivate uint32
}
type winClass struct {
	Size        uint32
	Style       uint32
	WndProc     uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    uintptr
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   uintptr
}
type winNotify struct {
	Size            uint32
	Window          uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUID            [16]byte
	BalloonIcon     uintptr
}

var (
	trayUser32             = syscall.NewLazyDLL("user32.dll")
	trayShell32            = syscall.NewLazyDLL("shell32.dll")
	trayKernel32           = syscall.NewLazyDLL("kernel32.dll")
	trayRegisterClass      = trayUser32.NewProc("RegisterClassExW")
	trayCreateWindow       = trayUser32.NewProc("CreateWindowExW")
	trayDestroyWindow      = trayUser32.NewProc("DestroyWindow")
	trayDefProc            = trayUser32.NewProc("DefWindowProcW")
	trayGetMessage         = trayUser32.NewProc("GetMessageW")
	trayTranslateMessage   = trayUser32.NewProc("TranslateMessage")
	trayDispatchMessage    = trayUser32.NewProc("DispatchMessageW")
	trayPostQuit           = trayUser32.NewProc("PostQuitMessage")
	trayLoadImage          = trayUser32.NewProc("LoadImageW")
	trayLoadIcon           = trayUser32.NewProc("LoadIconW")
	trayDestroyIcon        = trayUser32.NewProc("DestroyIcon")
	trayPopup              = trayUser32.NewProc("CreatePopupMenu")
	trayAppend             = trayUser32.NewProc("AppendMenuW")
	trayTrack              = trayUser32.NewProc("TrackPopupMenu")
	trayDestroyMenu        = trayUser32.NewProc("DestroyMenu")
	trayForeground         = trayUser32.NewProc("SetForegroundWindow")
	trayCursor             = trayUser32.NewProc("GetCursorPos")
	trayNotify             = trayShell32.NewProc("Shell_NotifyIconW")
	trayGetModule          = trayKernel32.NewProc("GetModuleHandleW")
	trayOnExit             context.CancelFunc
	trayAddress, trayFiles string
	trayHandle, trayIcon   uintptr
	trayData               winNotify
)

func winOpenPanel() {
	// Argument-based process execution, no shell injection from web requests.
	_ = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", trayAddress).Start()
}
func winOpenFolder() { _ = exec.Command("explorer.exe", trayFiles).Start() }

func trayWindowProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case wmUserTray:
		switch uint32(lp) {
		case wmLButtonUp, wmLButtonDblClk:
			winOpenPanel()
		case wmRButtonUp:
			x := winPoint{}
			trayCursor.Call(uintptr(unsafe.Pointer(&x)))
			menu, _, _ := trayPopup.Call()
			if menu != 0 {
				titles := []string{"Открыть панель", "Открыть папку записей", "Остановить Jeyvo и выйти"}
				for i, label := range titles {
					if i == 2 {
						trayAppend.Call(menu, mfSeparator, 0, 0)
					}
					w := syscall.StringToUTF16Ptr(label)
					trayAppend.Call(menu, mfString, uintptr(i+1), uintptr(unsafe.Pointer(w)))
					runtime.KeepAlive(w)
				}
				trayForeground.Call(hwnd)
				id, _, _ := trayTrack.Call(menu, tpmReturnCmd|tpmRightButton, uintptr(int64(x.X)), uintptr(int64(x.Y)), 0, hwnd, 0)
				trayDestroyMenu.Call(menu)
				switch id {
				case 1:
					winOpenPanel()
				case 2:
					winOpenFolder()
				case 3:
					trayOnExit()
					trayDestroyWindow.Call(hwnd)
				}
			}
		}
		return 0
	case wmClose:
		trayOnExit()
		trayDestroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		trayNotify.Call(nimDelete, uintptr(unsafe.Pointer(&trayData)))
		if trayIcon != 0 {
			trayDestroyIcon.Call(trayIcon)
		}
		trayPostQuit.Call(0)
		return 0
	}
	r, _, _ := trayDefProc.Call(hwnd, uintptr(msg), wp, lp)
	return r
}

func runTray(stop context.CancelFunc, panelURL, recordingsDir string) error {
	// Windows message loop and callbacks must live on one OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	trayOnExit, trayAddress, trayFiles = stop, panelURL, recordingsDir
	module, _, _ := trayGetModule.Call(0)
	className := syscall.StringToUTF16Ptr("JeyvoBackgroundWin32")
	wc := winClass{Size: uint32(unsafe.Sizeof(winClass{})), Instance: module, ClassName: className, WndProc: syscall.NewCallback(trayWindowProc)}
	registered, _, e := trayRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
	if registered == 0 {
		return fmt.Errorf("RegisterClassExW: %v", e)
	}
	name := syscall.StringToUTF16Ptr("Jeyvo")
	hwnd, _, e := trayCreateWindow.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, module, 0)
	runtime.KeepAlive(name)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %v", e)
	}
	trayHandle = hwnd
	trayData = winNotify{Size: uint32(unsafe.Sizeof(winNotify{})), Window: hwnd, ID: 1, Flags: nifIcon | nifMessage | nifTip, CallbackMessage: wmUserTray}
	tip, _ := syscall.UTF16FromString("Jeyvo — запись трансляций в фоне")
	copy(trayData.Tip[:], tip)
	tmp, err := os.CreateTemp("", "jeyvo-icon-*.ico")
	if err == nil {
		_, _ = tmp.Write(windowsTrayIcon)
		_ = tmp.Close()
		defer os.Remove(tmp.Name())
		fileName := syscall.StringToUTF16Ptr(tmp.Name())
		trayIcon, _, _ = trayLoadImage.Call(0, uintptr(unsafe.Pointer(fileName)), 1, 0, 0, 0x10)
		runtime.KeepAlive(fileName)
	}
	if trayIcon == 0 {
		trayIcon, _, _ = trayLoadIcon.Call(0, 32512)
	}
	trayData.Icon = trayIcon
	ok, _, e := trayNotify.Call(nimAdd, uintptr(unsafe.Pointer(&trayData)))
	if ok == 0 {
		trayDestroyWindow.Call(hwnd)
		return fmt.Errorf("Shell_NotifyIconW: %v", e)
	}
	var message winMessage
	for {
		status, _, err := trayGetMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(status) == -1 {
			return fmt.Errorf("GetMessageW: %v", err)
		}
		if status == 0 {
			return nil
		}
		trayTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		trayDispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
	}
}
