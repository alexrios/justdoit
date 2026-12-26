package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const defaultPasteFocusDelay = 120 * time.Millisecond

func pasteFocusDelay(lookupEnv func(string) (string, bool)) time.Duration {
	if raw, ok := lookupEnv("JDI_PASTE_DELAY_MS"); ok && raw != "" {
		if ms, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && ms >= 0 && ms <= 5000 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultPasteFocusDelay
}

type pasteBackend struct {
	name     string
	path     string
	embedded bool
}

// detectPasteBackend prefers the embedded pure-Go /dev/uinput backend on Linux
// when writable, osascript on macOS, and falls back to external typing injectors (wtype, dotool, ydotool).
func detectPasteBackend() pasteBackend {
	if uinputWritable() {
		return pasteBackend{name: "uinput", embedded: true}
	}
	if runtime.GOOS == "darwin" {
		if p, err := exec.LookPath("osascript"); err == nil {
			return pasteBackend{name: "osascript", path: p}
		}
		return pasteBackend{}
	}
	for _, name := range []string{"wtype", "dotool", "ydotool"} {
		if p, err := exec.LookPath(name); err == nil {
			return pasteBackend{name: name, path: p}
		}
	}
	return pasteBackend{}
}

func (b pasteBackend) available() bool {
	return b.embedded || b.path != ""
}

func (b pasteBackend) statusLabel() string {
	if b.available() {
		return "auto-paste: " + b.name
	}
	if runtime.GOOS == "darwin" {
		return "auto-paste: off (osascript not found)"
	}
	return "auto-paste: off (no /dev/uinput or wtype)"
}

func (b pasteBackend) sendPaste() error {
	if !b.available() {
		return fmt.Errorf("no paste backend available")
	}
	// Pause lets the Wayland/X11 compositor restore focus to the target text box.
	if delay := pasteFocusDelay(os.LookupEnv); delay > 0 {
		time.Sleep(delay)
	}

	if b.embedded {
		return sendUinputCtrlV()
	}

	var cmd *exec.Cmd
	switch b.name {
	case "osascript":
		return sendOsascriptPastePath(b.path)
	case "wtype":
		cmd = exec.Command(b.path, "-M", "ctrl", "-k", "v", "-m", "ctrl")
	case "dotool":
		cmd = exec.Command(b.path)
		cmd.Stdin = strings.NewReader("key ctrl+v\n")
	case "ydotool":
		// Linux input event codes: KEY_LEFTCTRL=29, KEY_V=47
		cmd = exec.Command(b.path, "key", "29:1", "47:1", "47:0", "29:0")
	default:
		return fmt.Errorf("unsupported paste backend: %s", b.name)
	}
	return cmd.Run()
}
