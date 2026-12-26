//go:build !linux && !darwin

package main

import "fmt"

func uinputWritable() bool {
	return false
}

func sendUinputCtrlV() error {
	return fmt.Errorf("embedded uinput is only supported on linux")
}

func sendOsascriptPastePath(string) error {
	return fmt.Errorf("osascript paste is only supported on darwin")
}

func warmUinput() {}

func closeUinput() {}
