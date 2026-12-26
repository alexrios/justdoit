//go:build linux

package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	uinputPath = "/dev/uinput"

	// Standard Linux <linux/uinput.h> ioctl numbers.
	uiSetEvBit   = 0x40045564 // _IOW('U', 100, int)
	uiSetKeyBit  = 0x40045565 // _IOW('U', 101, int)
	uiDevSetup   = 0x405c5503 // _IOW('U', 3, struct uinput_setup [92 bytes])
	uiDevCreate  = 0x5501     // _IO('U', 1)
	uiDevDestroy = 0x5502     // _IO('U', 2)

	evSyn     = 0x00
	evKey     = 0x01
	synReport = 0

	keyLeftCtrl = 29
	keyV        = 47
	busUSB      = 0x03

	uinputAttachDelay  = 200 * time.Millisecond
	uinputKeyHoldDelay = 15 * time.Millisecond
)

func uinputWritable() bool {
	return unix.Access(uinputPath, unix.W_OK) == nil
}

type uinputDevice struct {
	mu      sync.Mutex
	f       *os.File
	created bool
	warming bool
}

var embeddedUinput uinputDevice

func (d *uinputDevice) ensureOpen() error {
	if d.f != nil && d.created {
		return nil
	}
	f, err := os.OpenFile(uinputPath, os.O_WRONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", uinputPath, err)
	}
	cleanup := func() {
		if d.created {
			_, _, _ = unix.Syscall(unix.SYS_IOCTL, f.Fd(), uiDevDestroy, 0)
			d.created = false
		}
		_ = f.Close()
	}

	if err := unix.IoctlSetInt(int(f.Fd()), uiSetEvBit, evKey); err != nil {
		cleanup()
		return fmt.Errorf("UI_SET_EVBIT(EV_KEY): %w", err)
	}
	if err := unix.IoctlSetInt(int(f.Fd()), uiSetKeyBit, keyLeftCtrl); err != nil {
		cleanup()
		return fmt.Errorf("UI_SET_KEYBIT(KEY_LEFTCTRL): %w", err)
	}
	if err := unix.IoctlSetInt(int(f.Fd()), uiSetKeyBit, keyV); err != nil {
		cleanup()
		return fmt.Errorf("UI_SET_KEYBIT(KEY_V): %w", err)
	}

	var setup [92]byte
	binary.LittleEndian.PutUint16(setup[0:2], busUSB) // id.bustype
	binary.LittleEndian.PutUint16(setup[2:4], 0x1234) // id.vendor
	binary.LittleEndian.PutUint16(setup[4:6], 0x5678) // id.product
	binary.LittleEndian.PutUint16(setup[6:8], 1)      // id.version
	copy(setup[8:88], "jdi virtual keyboard")

	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uiDevSetup, uintptr(unsafe.Pointer(&setup[0]))); errno != 0 {
		cleanup()
		return fmt.Errorf("UI_DEV_SETUP: %w", errno)
	}
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), uiDevCreate, 0); errno != 0 {
		cleanup()
		return fmt.Errorf("UI_DEV_CREATE: %w", errno)
	}

	d.f = f
	d.created = true
	// Give the compositor/libinput a moment to attach the newly created virtual keyboard.
	time.Sleep(uinputAttachDelay)
	return nil
}

func (d *uinputDevice) emit(evType, code uint16, value int32) error {
	var buf [24]byte
	// Leave timeval zeroed (kernel stamps it).
	binary.LittleEndian.PutUint16(buf[16:18], evType)
	binary.LittleEndian.PutUint16(buf[18:20], code)
	binary.LittleEndian.PutUint32(buf[20:24], uint32(value))
	n, err := d.f.Write(buf[:])
	if err != nil {
		return err
	}
	if n != len(buf) {
		return fmt.Errorf("short uinput write: %d/%d bytes", n, len(buf))
	}
	return nil
}

func (d *uinputDevice) resetLocked() {
	if d.f == nil {
		return
	}
	if d.created {
		_, _, _ = unix.Syscall(unix.SYS_IOCTL, d.f.Fd(), uiDevDestroy, 0)
		d.created = false
	}
	_ = d.f.Close()
	d.f = nil
}

func (d *uinputDevice) syn() error {
	return d.emit(evSyn, synReport, 0)
}

func (d *uinputDevice) sendCtrlV() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	if err := d.ensureOpen(); err != nil {
		return err
	}

	seq := []struct {
		code  uint16
		value int32
	}{
		{keyLeftCtrl, 1},
		{keyV, 1},
		{keyV, 0},
		{keyLeftCtrl, 0},
	}
	for _, ev := range seq {
		if err := d.emit(evKey, ev.code, ev.value); err != nil {
			d.resetLocked()
			return err
		}
		if err := d.syn(); err != nil {
			d.resetLocked()
			return err
		}
		time.Sleep(uinputKeyHoldDelay)
	}
	return nil
}

func (d *uinputDevice) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.resetLocked()
}

func warmUinput() {
	if !uinputWritable() {
		return
	}
	embeddedUinput.mu.Lock()
	if embeddedUinput.created || embeddedUinput.warming {
		embeddedUinput.mu.Unlock()
		return
	}
	embeddedUinput.warming = true
	embeddedUinput.mu.Unlock()
	go func() {
		embeddedUinput.mu.Lock()
		defer func() {
			embeddedUinput.warming = false
			embeddedUinput.mu.Unlock()
		}()
		_ = embeddedUinput.ensureOpen()
	}()
}

func sendUinputCtrlV() error {
	return embeddedUinput.sendCtrlV()
}

func sendOsascriptPastePath(string) error {
	return fmt.Errorf("osascript paste is only supported on darwin")
}

func closeUinput() {
	embeddedUinput.close()
}
