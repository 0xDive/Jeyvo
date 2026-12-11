//go:build windows

package platform

import (
	"context"
	"testing"
)

func TestBackgroundCommandHidesConsole(t *testing.T) {
	cmd := CommandContext(context.Background(), "ffmpeg.exe", "-encoders")
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.HideWindow || cmd.SysProcAttr.CreationFlags&CreateNoWindow == 0 {
		t.Fatal("background command must not create a Windows console")
	}
}
