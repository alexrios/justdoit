package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxJobOutputBytes = 256 * 1024
	maxRecentJobs     = 20
)

type jobStatus int

const (
	jobRunning jobStatus = iota
	jobDone
	jobFailed
	jobCanceled
)

func (s jobStatus) label() string {
	switch s {
	case jobRunning:
		return "Running"
	case jobDone:
		return "Done"
	case jobFailed:
		return "Failed"
	case jobCanceled:
		return "Canceled"
	default:
		return ""
	}
}

type jobSnapshot struct {
	ID         int
	Command    string
	Status     jobStatus
	ExitCode   int
	StartedAt  time.Time
	FinishedAt time.Time
	Output     string
	LastLine   string
	LogPath    string
	Truncated  bool
}

func (j jobSnapshot) elapsed(now time.Time) time.Duration {
	if j.Status == jobRunning || j.FinishedAt.IsZero() {
		return max(0, now.Sub(j.StartedAt))
	}
	return max(0, j.FinishedAt.Sub(j.StartedAt))
}

func (j jobSnapshot) detail(now time.Time) string {
	d := j.elapsed(now).Truncate(100 * time.Millisecond)
	status := j.Status.label()
	if j.Status == jobFailed {
		status = fmt.Sprintf("Exit %d", j.ExitCode)
	}
	if j.LastLine != "" {
		return fmt.Sprintf("%s · %s · %s", status, d, j.LastLine)
	}
	return fmt.Sprintf("%s · %s", status, d)
}

type jobRecord struct {
	ID         int       `json:"id"`
	Command    string    `json:"command"`
	Status     jobStatus `json:"status"`
	ExitCode   int       `json:"exit_code"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	LogPath    string    `json:"log_path,omitempty"`
	LastLine   string    `json:"last_line,omitempty"`
}

type job struct {
	id         int
	command    string
	status     jobStatus
	exitCode   int
	startedAt  time.Time
	finishedAt time.Time
	output     string
	lastLine   string
	logPath    string
	truncated  bool
	cancel     context.CancelFunc
}

func lastNonEmptyLine(s string) string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndexByte(trimmed, '\n'); idx >= 0 {
		return strings.TrimSpace(trimmed[idx+1:])
	}
	return trimmed
}

func (j *job) snapshot() jobSnapshot {
	last := j.lastLine
	if l := lastNonEmptyLine(j.output); l != "" {
		last = l
	}
	return jobSnapshot{
		ID:         j.id,
		Command:    j.command,
		Status:     j.status,
		ExitCode:   j.exitCode,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
		Output:     j.output,
		LastLine:   last,
		LogPath:    j.logPath,
		Truncated:  j.truncated,
	}
}

func (j *job) record() jobRecord {
	snap := j.snapshot()
	return jobRecord{
		ID:         snap.ID,
		Command:    snap.Command,
		Status:     snap.Status,
		ExitCode:   snap.ExitCode,
		StartedAt:  snap.StartedAt,
		FinishedAt: snap.FinishedAt,
		LogPath:    snap.LogPath,
		LastLine:   snap.LastLine,
	}
}

func defaultJobsLogDir() string {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(cfgDir, "jdi", "logs", "jobs")
}

type jobManager struct {
	mu       sync.Mutex
	nextID   int
	jobs     []*job // newest first
	logDir   string
	journal  io.Writer // defaults to os.Stderr (captured by systemd-journald)
	onUpdate func()
	onFinish func(jobSnapshot)
}

func newJobManager() *jobManager {
	return &jobManager{nextID: 1}
}

func newJobManagerWithDir(logDir string, journal io.Writer) *jobManager {
	m := &jobManager{
		nextID:  1,
		logDir:  logDir,
		journal: journal,
	}
	m.loadHistory()
	return m
}

func (m *jobManager) indexPath() string {
	if m.logDir == "" {
		return ""
	}
	return filepath.Join(m.logDir, "index.json")
}

func (m *jobManager) loadHistory() {
	idxPath := m.indexPath()
	if idxPath == "" {
		return
	}
	data, err := os.ReadFile(idxPath)
	if err != nil {
		return
	}
	var recs []jobRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	maxID := 0
	dirty := false
	for _, r := range recs {
		if r.ID > maxID {
			maxID = r.ID
		}
		status := r.Status
		finished := r.FinishedAt
		exitCode := r.ExitCode
		if status == jobRunning {
			// Process did not survive previous jdi exit/restart.
			status = jobFailed
			exitCode = -1
			if finished.IsZero() {
				finished = time.Now()
			}
			dirty = true
		}
		out, truncated := readLogTail(r.LogPath, maxJobOutputBytes)
		last := r.LastLine
		if l := lastNonEmptyLine(out); l != "" {
			last = l
		}
		m.jobs = append(m.jobs, &job{
			id:         r.ID,
			command:    r.Command,
			status:     status,
			exitCode:   exitCode,
			startedAt:  r.StartedAt,
			finishedAt: finished,
			output:     out,
			lastLine:   last,
			logPath:    r.LogPath,
			truncated:  truncated,
		})
	}
	m.nextID = maxID + 1
	if dirty {
		m.saveHistoryLocked()
	}
}

func readLogTail(path string, limit int) (string, bool) {
	if path == "" {
		return "", false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", false
	}
	truncated := false
	if info.Size() > int64(limit) {
		truncated = true
		if _, err := f.Seek(info.Size()-int64(limit), io.SeekStart); err != nil {
			return "", false
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)))
	if err != nil {
		return "", false
	}
	return string(b), truncated
}

func (m *jobManager) saveHistoryLocked() {
	idxPath := m.indexPath()
	if idxPath == "" {
		return
	}
	if err := os.MkdirAll(m.logDir, 0o755); err != nil {
		return
	}
	recs := make([]jobRecord, len(m.jobs))
	for i, j := range m.jobs {
		recs[i] = j.record()
	}
	data, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return
	}
	tmp := idxPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, idxPath); err != nil {
		_ = os.Remove(tmp)
	}
}

func (m *jobManager) openLogFile(id int, command string) (*os.File, string) {
	if m.logDir == "" {
		return nil, ""
	}
	if err := os.MkdirAll(m.logDir, 0o755); err != nil {
		return nil, ""
	}
	name := fmt.Sprintf("%03d-%s.log", id, slugify(firstWord(command)))
	fullPath := filepath.Join(m.logDir, name)
	f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, ""
	}
	_, _ = fmt.Fprintf(f, "# jdi job #%d\n# cmd: %s\n# started: %s\n\n", id, command, time.Now().Format(time.RFC3339))
	return f, fullPath
}

func firstWord(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return "cmd"
	}
	return filepath.Base(fields[0])
}

func (m *jobManager) start(command string) int {
	command = strings.TrimSpace(command)
	if command == "" {
		return 0
	}
	ctx, cancel := context.WithCancel(context.Background())

	m.mu.Lock()
	id := m.nextID
	m.nextID++
	logFile, logPath := m.openLogFile(id, command)
	j := &job{
		id:        id,
		command:   command,
		status:    jobRunning,
		startedAt: time.Now(),
		logPath:   logPath,
		cancel:    cancel,
	}
	m.jobs = append([]*job{j}, m.jobs...)
	if len(m.jobs) > maxRecentJobs {
		for i := len(m.jobs) - 1; i >= 0; i-- {
			if m.jobs[i].status != jobRunning {
				if m.jobs[i].logPath != "" {
					_ = os.Remove(m.jobs[i].logPath)
				}
				m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
				break
			}
		}
	}
	m.saveHistoryLocked()
	onUpdate := m.onUpdate
	journal := m.journal
	m.mu.Unlock()

	if journal != nil {
		_, _ = fmt.Fprintf(journal, "[jdi job#%d] started: %s\n", id, command)
	}
	if onUpdate != nil {
		onUpdate()
	}

	go m.run(ctx, j, logFile)
	return id
}

func (m *jobManager) run(ctx context.Context, j *job, logFile *os.File) {
	if logFile != nil {
		defer logFile.Close()
	}

	cmd := exec.CommandContext(ctx, "sh", "-c", j.command)
	w := &jobWriter{mgr: m, job: j, logFile: logFile, journal: m.journal}
	cmd.Stdout = w
	cmd.Stderr = w

	err := cmd.Run()
	w.flushJournal()

	m.mu.Lock()
	j.finishedAt = time.Now()
	j.cancel = nil
	switch {
	case ctx.Err() != nil:
		j.status = jobCanceled
	case err != nil:
		j.status = jobFailed
		if ee, ok := err.(*exec.ExitError); ok {
			j.exitCode = ee.ExitCode()
		} else {
			j.exitCode = -1
			if j.output == "" {
				j.output = err.Error()
			}
		}
	default:
		j.status = jobDone
		j.exitCode = 0
	}
	if logFile != nil {
		_, _ = fmt.Fprintf(logFile, "\n# finished: %s (status=%s exit=%d)\n",
			j.finishedAt.Format(time.RFC3339), j.status.label(), j.exitCode)
	}
	snap := j.snapshot()
	j.lastLine = snap.LastLine
	m.saveHistoryLocked()
	onUpdate := m.onUpdate
	onFinish := m.onFinish
	journal := m.journal
	m.mu.Unlock()

	if journal != nil {
		_, _ = fmt.Fprintf(journal, "[jdi job#%d] finished status=%s exit=%d log=%s\n",
			snap.ID, snap.Status.label(), snap.ExitCode, snap.LogPath)
	}
	if onUpdate != nil {
		onUpdate()
	}
	if onFinish != nil {
		onFinish(snap)
	}
}

type jobWriter struct {
	mgr      *jobManager
	job      *job
	logFile  *os.File
	journal  io.Writer
	lineBuf  string
	lastPush time.Time
}

func (w *jobWriter) Write(p []byte) (int, error) {
	// Persist raw bytes directly to the job's log file.
	if w.logFile != nil {
		_, _ = w.logFile.Write(p)
	}

	// Tee complete lines to journal (os.Stderr -> systemd-journald).
	if w.journal != nil {
		w.lineBuf += string(p)
		for {
			idx := strings.IndexByte(w.lineBuf, '\n')
			if idx < 0 {
				break
			}
			line := w.lineBuf[:idx]
			w.lineBuf = w.lineBuf[idx+1:]
			_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, line)
		}
	}

	w.mgr.mu.Lock()
	combined := w.job.output + string(p)
	if len(combined) > maxJobOutputBytes {
		combined = combined[len(combined)-maxJobOutputBytes:]
		w.job.truncated = true
	}
	w.job.output = combined
	shouldNotify := time.Since(w.lastPush) >= 120*time.Millisecond
	var onUpdate func()
	if shouldNotify {
		w.lastPush = time.Now()
		onUpdate = w.mgr.onUpdate
	}
	w.mgr.mu.Unlock()

	if onUpdate != nil {
		onUpdate()
	}
	return len(p), nil
}

func (w *jobWriter) flushJournal() {
	if w.journal != nil && w.lineBuf != "" {
		_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, w.lineBuf)
		w.lineBuf = ""
	}
}

func (m *jobManager) list() []jobSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]jobSnapshot, len(m.jobs))
	for i, j := range m.jobs {
		out[i] = j.snapshot()
	}
	return out
}

func (m *jobManager) get(id int) (jobSnapshot, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.id == id {
			return j.snapshot(), true
		}
	}
	return jobSnapshot{}, false
}

func (m *jobManager) cancel(id int) {
	m.mu.Lock()
	for _, j := range m.jobs {
		if j.id == id && j.cancel != nil {
			j.cancel()
			break
		}
	}
	m.mu.Unlock()
}

func (m *jobManager) remove(id int) {
	m.mu.Lock()
	var onUpdate func()
	for i, j := range m.jobs {
		if j.id == id {
			if j.cancel != nil {
				j.cancel()
			}
			if j.logPath != "" {
				_ = os.Remove(j.logPath)
			}
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
			m.saveHistoryLocked()
			onUpdate = m.onUpdate
			break
		}
	}
	m.mu.Unlock()
	if onUpdate != nil {
		onUpdate()
	}
}

func (m *jobManager) runningCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.jobs {
		if j.status == jobRunning {
			n++
		}
	}
	return n
}

func (m *jobManager) cancelAll() {
	m.mu.Lock()
	for _, j := range m.jobs {
		if j.cancel != nil {
			j.cancel()
		}
	}
	m.mu.Unlock()
}
