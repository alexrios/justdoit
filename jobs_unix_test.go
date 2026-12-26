//go:build unix

package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestJobsProcessGroupCancel(t *testing.T) {
	dir := t.TempDir()
	m := newJobManagerWithDir(dir, nil)

	id := m.start(`sleep 30 & child=$!; echo "$child"; wait`)
	if id == 0 {
		t.Fatal("expected non-zero job id")
	}

	// Wait until the child PID is printed.
	var childPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := m.get(id)
		if !ok {
			t.Fatalf("job %d missing", id)
		}
		line := strings.TrimSpace(snap.Output)
		if line != "" {
			fields := strings.Fields(line)
			pid, err := strconv.Atoi(fields[0])
			if err == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	if childPID == 0 {
		m.cancel(id)
		t.Fatal("timed out waiting for child PID")
	}

	// Confirm child is running before cancel.
	if err := syscall.Kill(childPID, 0); err != nil {
		m.cancel(id)
		t.Fatalf("expected child pid %d to be alive before cancel: %v", childPID, err)
	}

	m.cancel(id)
	snap := waitForJobFinish(t, m, id, 5*time.Second)
	if snap.Status != jobCanceled {
		t.Fatalf("status = %s, want Canceled", snap.Status.label())
	}

	// Give the kernel a short moment to reap the killed child.
	reapDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(reapDeadline) {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		// On Linux a zombie still responds to signal 0 until init/subreaper reaps it.
		if runtime.GOOS == "linux" {
			if statBytes, statErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", childPID)); statErr == nil {
				if idx := strings.LastIndexByte(string(statBytes), ')'); idx >= 0 && idx+2 < len(statBytes) && statBytes[idx+2] == 'Z' {
					return
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("child pid %d survived process-group cancel", childPID)
}
