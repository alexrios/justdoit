//go:build darwin

package main

import (
	"fmt"
	"os/exec"
	"strings"
)

func uinputWritable() bool {
	return false
}

func sendUinputCtrlV() error {
	return sendOsascriptPaste()
}

func sendOsascriptPaste() error {
	return sendOsascriptPastePath("")
}

func sendOsascriptPastePath(osascript string) error {
	if osascript == "" {
		var err error
		osascript, err = exec.LookPath("osascript")
		if err != nil {
			return fmt.Errorf("osascript not found: %w", err)
		}
	}
	cmd := exec.Command(osascript, "-e", `tell application "System Events" to keystroke "v" using command down`)
	if out, err := cmd.CombinedOutput(); err != nil {
		detail := strings.TrimSpace(string(out))
		if detail != "" {
			return fmt.Errorf("osascript paste failed (grant Accessibility permission in System Settings > Privacy & Security > Accessibility): %s: %w", detail, err)
		}
		return fmt.Errorf("osascript paste failed (grant Accessibility permission in System Settings > Privacy & Security > Accessibility): %w", err)
	}
	return nil
}

func warmUinput() {}

func closeUinput() {}
