package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForJobFinish(t *testing.T, m *jobManager, id int, timeout time.Duration) jobSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap, ok := m.get(id)
		if !ok {
			t.Fatalf("job %d disappeared", id)
		}
		if snap.Status != jobRunning {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for job %d to finish", id)
	return jobSnapshot{}
}

func TestJobsConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	journal := &lockedBuffer{}
	m := newJobManagerWithDir(dir, journal)

	// Calling m.list() inside onUpdate proves no manager lock is held during callbacks.
	var updates atomic.Int64
	m.onUpdate = func() {
		updates.Add(1)
		_ = m.list()
	}

	logPath := filepath.Join(dir, "concurrent.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatalf("open log file: %v", err)
	}
	defer logFile.Close()

	j := &job{id: 1, command: "concurrent", status: jobRunning, logPath: logPath}
	m.mu.Lock()
	m.jobs = []*job{j}
	m.mu.Unlock()

	w := &jobWriter{mgr: m, job: j, logFile: logFile, journal: journal}

	const linesPerStream = 200
	var wg sync.WaitGroup
	writeStream := func(prefix string) {
		defer wg.Done()
		for i := range linesPerStream {
			line := fmt.Sprintf("%s-%03d\n", prefix, i)
			if _, err := w.Write([]byte(line)); err != nil {
				t.Errorf("write %s: %v", line, err)
			}
		}
	}
	wg.Add(2)
	go writeStream("OUT")
	go writeStream("ERR")
	wg.Wait()
	w.flushJournal()

	snap, ok := m.get(1)
	if !ok {
		t.Fatal("missing job 1")
	}
	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	jText := journal.String()
	for i := range linesPerStream {
		for _, prefix := range []string{"OUT", "ERR"} {
			needle := fmt.Sprintf("%s-%03d", prefix, i)
			if !strings.Contains(snap.Output, needle) {
				t.Fatalf("snapshot output missing %q", needle)
			}
			if !strings.Contains(string(rawLog), needle) {
				t.Fatalf("log file missing %q", needle)
			}
			if !strings.Contains(jText, needle) {
				t.Fatalf("journal missing %q", needle)
			}
		}
	}
	if updates.Load() == 0 {
		t.Fatal("expected at least one onUpdate callback")
	}
}

func TestJobsBoundedOutputCap(t *testing.T) {
	t.Run("exceeds 256KB keeps tail", func(t *testing.T) {
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		j := &job{id: 1, command: "big", status: jobRunning}
		m.mu.Lock()
		m.jobs = []*job{j}
		m.mu.Unlock()

		w := &jobWriter{mgr: m, job: j}

		head := bytes.Repeat([]byte("A"), maxJobOutputBytes)
		middle := bytes.Repeat([]byte("B"), 1024)
		tail := []byte("\nFINAL-TAIL-LINE\n")

		if _, err := w.Write(head); err != nil {
			t.Fatalf("write head: %v", err)
		}
		// Exact fit must not mark truncated.
		if snap, _ := m.get(1); snap.Truncated {
			t.Fatal("exact 256KB write should not be marked truncated")
		}
		if _, err := w.Write(middle); err != nil {
			t.Fatalf("write middle: %v", err)
		}
		if _, err := w.Write(tail); err != nil {
			t.Fatalf("write tail: %v", err)
		}

		snap, ok := m.get(1)
		if !ok {
			t.Fatal("missing job 1")
		}
		if !snap.Truncated {
			t.Fatal("expected Truncated=true after exceeding 256KB")
		}
		if len(snap.Output) != maxJobOutputBytes {
			t.Fatalf("output len = %d, want %d", len(snap.Output), maxJobOutputBytes)
		}
		expectedA := maxJobOutputBytes - len(middle) - len(tail)
		want := strings.Repeat("A", expectedA) + string(middle) + string(tail)
		if snap.Output != want {
			t.Fatalf("output mismatch: got len=%d prefix=%q suffix=%q, want len=%d",
				len(snap.Output), snap.Output[:16], snap.Output[len(snap.Output)-24:], len(want))
		}
		if snap.LastLine != "FINAL-TAIL-LINE" {
			t.Fatalf("LastLine = %q, want %q", snap.LastLine, "FINAL-TAIL-LINE")
		}
	})

	t.Run("ring wrap and last line", func(t *testing.T) {
		var b boundedOutput
		b.limit = 10
		b.write([]byte("01234567"))
		if b.truncated || b.String() != "01234567" {
			t.Fatalf("initial: truncated=%v got=%q", b.truncated, b.String())
		}
		b.write([]byte("ABCD"))
		if !b.truncated || b.String() != "234567ABCD" {
			t.Fatalf("after wrap 1: truncated=%v got=%q", b.truncated, b.String())
		}
		b.write([]byte("EF\nG"))
		want := "67ABCDEF\nG"
		if b.String() != want {
			t.Fatalf("after wrap 2: got=%q want=%q", b.String(), want)
		}
		if got := b.lastNonEmptyLine(); got != "G" {
			t.Fatalf("lastNonEmptyLine = %q, want %q", got, "G")
		}
		// Line spanning wrap boundary with trailing whitespace.
		var b2 boundedOutput
		b2.limit = 10
		b2.write([]byte("xx\nhello"))
		b2.write([]byte("world\n\n"))
		if b2.String() != "lloworld\n\n" {
			t.Fatalf("b2 got=%q want=%q", b2.String(), "lloworld\n\n")
		}
		if got := b2.lastNonEmptyLine(); got != "lloworld" {
			t.Fatalf("b2 lastNonEmptyLine = %q, want %q", got, "lloworld")
		}
	})
}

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
		statBytes, statErr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", childPID))
		if statErr != nil {
			return
		}
		if idx := strings.LastIndexByte(string(statBytes), ')'); idx >= 0 && idx+2 < len(statBytes) && statBytes[idx+2] == 'Z' {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("child pid %d survived process-group cancel", childPID)
}

func TestJobsHistoryReloadAndRemove(t *testing.T) {
	dir := t.TempDir()
	m := newJobManagerWithDir(dir, nil)

	id1 := m.start("echo first-job-ok")
	snap1 := waitForJobFinish(t, m, id1, 5*time.Second)
	if snap1.Status != jobDone || snap1.ExitCode != 0 {
		t.Fatalf("job1 unexpected: status=%s exit=%d", snap1.Status.label(), snap1.ExitCode)
	}
	if snap1.LogPath == "" {
		t.Fatal("expected job1 LogPath to be set")
	}
	if _, err := os.Stat(snap1.LogPath); err != nil {
		t.Fatalf("expected job1 log file to exist: %v", err)
	}

	// Inject a stale "running" record into index.json to verify restart recovery.
	idxPath := filepath.Join(dir, "index.json")
	rawIdx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var recs []jobRecord
	if err := json.Unmarshal(rawIdx, &recs); err != nil {
		t.Fatalf("unmarshal index.json: %v", err)
	}
	recs = append([]jobRecord{{
		ID:        5,
		Command:   "stale-cmd",
		Status:    jobRunning,
		StartedAt: time.Now().Add(-time.Minute),
		LastLine:  "still working",
	}}, recs...)
	patched, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		t.Fatalf("marshal patched index.json: %v", err)
	}
	if err := os.WriteFile(idxPath, patched, 0o644); err != nil {
		t.Fatalf("write patched index.json: %v", err)
	}

	// Reload into a fresh manager.
	m2 := newJobManagerWithDir(dir, nil)
	list := m2.list()
	if len(list) != 2 {
		t.Fatalf("reloaded len = %d, want 2", len(list))
	}
	stale, ok := m2.get(5)
	if !ok {
		t.Fatal("missing reloaded stale job 5")
	}
	if stale.Status != jobFailed || stale.ExitCode != -1 {
		t.Fatalf("stale job status=%s exit=%d, want Failed/-1", stale.Status.label(), stale.ExitCode)
	}
	reloaded1, ok := m2.get(id1)
	if !ok {
		t.Fatalf("missing reloaded job %d", id1)
	}
	if !strings.Contains(reloaded1.Output, "first-job-ok") {
		t.Fatalf("reloaded job1 output missing text: %q", reloaded1.Output)
	}

	// Verify nextID advanced past loaded maxID (5).
	idNext := m2.start("echo after-reload")
	if idNext != 6 {
		t.Fatalf("idNext = %d, want 6", idNext)
	}
	waitForJobFinish(t, m2, idNext, 5*time.Second)

	// Remove job1 and verify memory, index.json, and log file are cleaned up.
	m2.remove(id1)
	if _, ok := m2.get(id1); ok {
		t.Fatalf("job %d still present after remove", id1)
	}
	if _, err := os.Stat(snap1.LogPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected log file %s to be deleted, err=%v", snap1.LogPath, err)
	}
	m3 := newJobManagerWithDir(dir, nil)
	if _, ok := m3.get(id1); ok {
		t.Fatalf("job %d resurrected after reload", id1)
	}
	if _, ok := m3.get(idNext); !ok {
		t.Fatalf("job %d missing after reload", idNext)
	}
}

func TestJobsSaveRecordsConcurrent(t *testing.T) {
	dir := t.TempDir()
	m := newJobManagerWithDir(dir, &lockedBuffer{})

	const n = 12
	ids := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		ids[i] = m.start(fmt.Sprintf("echo job-%d", i))
	}
	for _, id := range ids {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			waitForJobFinish(t, m, id, 5*time.Second)
		}(id)
	}
	wg.Wait()

	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatalf("read index.json: %v", err)
	}
	var recs []jobRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		t.Fatalf("invalid index.json: %v", err)
	}
	if len(recs) != n {
		t.Fatalf("index.json len = %d, want %d", len(recs), n)
	}
}

func TestJobsPermissionsAndDefaultDir(t *testing.T) {
	wantDir := filepath.Join(defaultConfigDir(), "logs", "jobs")
	if got := defaultJobsLogDir(); got != wantDir {
		t.Fatalf("defaultJobsLogDir() = %q, want %q", got, wantDir)
	}

	dir := filepath.Join(t.TempDir(), "nested", "jobs")
	m := newJobManagerWithDir(dir, nil)
	id := m.start("echo perm-check")
	snap := waitForJobFinish(t, m, id, 5*time.Second)

	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat logDir: %v", err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("logDir perm = %o, want 700", perm)
	}
	idxInfo, err := os.Stat(filepath.Join(dir, "index.json"))
	if err != nil {
		t.Fatalf("stat index.json: %v", err)
	}
	if perm := idxInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("index.json perm = %o, want 600", perm)
	}
	logInfo, err := os.Stat(snap.LogPath)
	if err != nil {
		t.Fatalf("stat log file: %v", err)
	}
	if perm := logInfo.Mode().Perm(); perm != 0o600 {
		t.Fatalf("log file perm = %o, want 600", perm)
	}
}

func TestJobsOnDiskLogCap(t *testing.T) {
	t.Run("exact fit does not truncate", func(t *testing.T) {
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		logPath := filepath.Join(dir, "exact.log")
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		j := &job{id: 1, command: "exact", status: jobRunning, logPath: logPath}
		m.mu.Lock()
		m.jobs = []*job{j}
		m.mu.Unlock()

		w := &jobWriter{mgr: m, job: j, logFile: f}
		if _, err := w.Write(bytes.Repeat([]byte("X"), maxJobLogBytes)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(nil); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != maxJobLogBytes {
			t.Fatalf("log len = %d, want %d", len(data), maxJobLogBytes)
		}
		if bytes.Contains(data, []byte(jobLogTruncatedNotice)) {
			t.Fatal("exact fit log must not contain truncation notice")
		}
	})

	t.Run("exceeds 2 MiB appends single notice", func(t *testing.T) {
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		logPath := filepath.Join(dir, "capped.log")
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		j := &job{id: 1, command: "capped", status: jobRunning, logPath: logPath}
		m.mu.Lock()
		m.jobs = []*job{j}
		m.mu.Unlock()

		w := &jobWriter{mgr: m, job: j, logFile: f}
		chunk := bytes.Repeat([]byte("A"), 64*1024)
		for range (maxJobLogBytes / len(chunk)) + 4 {
			if _, err := w.Write(chunk); err != nil {
				t.Fatal(err)
			}
		}
		sentinel := []byte("SHOULD-NOT-APPEAR-IN-LOG\n")
		if _, err := w.Write(sentinel); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		wantLen := maxJobLogBytes + len(jobLogTruncatedNotice)
		if len(data) != wantLen {
			t.Fatalf("log len = %d, want %d", len(data), wantLen)
		}
		if got := strings.Count(string(data), jobLogTruncatedNotice); got != 1 {
			t.Fatalf("truncation notice count = %d, want 1", got)
		}
		if bytes.Contains(data, sentinel) {
			t.Fatal("log file contains bytes written past cap")
		}
		snap, _ := m.get(1)
		if !strings.Contains(snap.Output, string(sentinel)) {
			t.Fatal("expected in-memory tail buffer to still keep sentinel")
		}
	})
}

func TestJobsReadLogTailContainment(t *testing.T) {
	parent := t.TempDir()
	logDir := filepath.Join(parent, "jobs")
	siblingDir := filepath.Join(parent, "jobs-evil")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(siblingDir, 0o700); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(parent, "secret.log")
	if err := os.WriteFile(outside, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(siblingDir, "secret.log")
	if err := os.WriteFile(sibling, []byte("SIBLING-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(logDir, "001-ok.log")
	if err := os.WriteFile(inside, []byte("ALLOWED-LOG"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"outside abs", outside},
		{"dotdot traversal", filepath.Join(logDir, "..", "secret.log")},
		{"sibling prefix", sibling},
		{"logDir itself", logDir},
	} {
		if data, trunc := readLogTail(logDir, tc.path, 1024); data != nil || trunc {
			t.Fatalf("%s: readLogTail(%q) = (%q, %v), want (nil, false)", tc.name, tc.path, data, trunc)
		}
	}

	got, trunc := readLogTail(logDir, inside, 1024)
	if string(got) != "ALLOWED-LOG" || trunc {
		t.Fatalf("inside readLogTail = (%q, %v), want (ALLOWED-LOG, false)", got, trunc)
	}

	// Verify loadHistory ignores out-of-dir log paths and remove does not delete them.
	recs := []jobRecord{{
		ID:        9,
		Command:   "tampered",
		Status:    jobDone,
		StartedAt: time.Now(),
		LogPath:   outside,
	}}
	raw, err := json.Marshal(recs)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "index.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	m := newJobManagerWithDir(logDir, nil)
	snap, ok := m.get(9)
	if !ok {
		t.Fatal("expected tampered record to load metadata")
	}
	if snap.Output != "" || snap.LogPath != "" {
		t.Fatalf("tampered record leaked outside path: output=%q logPath=%q", snap.Output, snap.LogPath)
	}
	m.remove(9)
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("outside file should not have been deleted: %v", err)
	}
}
