package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	maxJobOutputBytes     = 256 * 1024
	maxJobLogBytes        = 2 * 1024 * 1024
	maxRecentJobs         = 20
	jobLogTruncatedNotice = "\n# ... log truncated at 2 MiB ...\n"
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

type boundedOutput struct {
	buf       []byte
	start     int // index of oldest byte when full
	full      bool
	truncated bool
	limit     int
}

func (b *boundedOutput) maxLen() int {
	if b.limit > 0 {
		return b.limit
	}
	return maxJobOutputBytes
}

func (b *boundedOutput) reset(data []byte, truncated bool) {
	limit := b.maxLen()
	if len(data) > limit {
		data = data[len(data)-limit:]
		truncated = true
	}
	b.buf = data
	b.start = 0
	b.full = len(data) == limit
	b.truncated = truncated
}

func (b *boundedOutput) empty() bool {
	return len(b.buf) == 0
}

func (b *boundedOutput) write(p []byte) {
	if len(p) == 0 {
		return
	}
	limit := b.maxLen()
	if len(p) >= limit {
		b.truncated = b.truncated || len(b.buf) > 0 || len(p) > limit
		if cap(b.buf) < limit {
			b.buf = make([]byte, limit)
		} else {
			b.buf = b.buf[:limit]
		}
		copy(b.buf, p[len(p)-limit:])
		b.start = 0
		b.full = true
		return
	}
	if !b.full && len(b.buf)+len(p) <= limit {
		b.buf = append(b.buf, p...)
		if len(b.buf) == limit {
			b.full = true
		}
		return
	}
	if !b.full {
		oldLen := len(b.buf)
		if cap(b.buf) < limit {
			grown := make([]byte, limit)
			copy(grown, b.buf)
			b.buf = grown
		} else {
			b.buf = b.buf[:limit]
		}
		n := copy(b.buf[oldLen:], p)
		m := copy(b.buf[0:], p[n:])
		b.start = m % limit
		b.full = true
		b.truncated = true
		return
	}
	b.truncated = true
	n := copy(b.buf[b.start:], p)
	if n < len(p) {
		m := copy(b.buf[0:], p[n:])
		b.start = m % limit
	} else {
		b.start = (b.start + n) % limit
	}
}

func (b *boundedOutput) String() string {
	if len(b.buf) == 0 {
		return ""
	}
	if !b.full || b.start == 0 {
		return string(b.buf)
	}
	var sb strings.Builder
	sb.Grow(len(b.buf))
	sb.Write(b.buf[b.start:])
	sb.Write(b.buf[:b.start])
	return sb.String()
}

func (b *boundedOutput) lastNonEmptyLine() string {
	if len(b.buf) == 0 {
		return ""
	}
	if !b.full || b.start == 0 {
		return lastNonEmptyLineBytes(b.buf)
	}
	s1, s2 := b.buf[b.start:], b.buf[:b.start]
	t2 := bytes.TrimRightFunc(s2, unicode.IsSpace)
	if len(t2) == 0 {
		return lastNonEmptyLineBytes(s1)
	}
	if idx := bytes.LastIndexByte(t2, '\n'); idx >= 0 {
		return string(bytes.TrimSpace(t2[idx+1:]))
	}
	if idx := bytes.LastIndexByte(s1, '\n'); idx >= 0 {
		tail := make([]byte, 0, len(s1[idx+1:])+len(t2))
		tail = append(tail, s1[idx+1:]...)
		tail = append(tail, t2...)
		if line := bytes.TrimSpace(tail); len(line) > 0 {
			return string(line)
		}
		return lastNonEmptyLineBytes(s1[:idx])
	}
	tail := make([]byte, 0, len(s1)+len(t2))
	tail = append(tail, s1...)
	tail = append(tail, t2...)
	return string(bytes.TrimSpace(tail))
}

type job struct {
	id         int
	command    string
	status     jobStatus
	exitCode   int
	startedAt  time.Time
	finishedAt time.Time
	output     boundedOutput
	outputGen  uint64
	lastLine   string
	logPath    string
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

func lastNonEmptyLineBytes(b []byte) string {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 {
		return ""
	}
	if idx := bytes.LastIndexByte(trimmed, '\n'); idx >= 0 {
		return string(bytes.TrimSpace(trimmed[idx+1:]))
	}
	return string(trimmed)
}

func (j *job) snapshot() jobSnapshot {
	out := j.output.String()
	last := j.lastLine
	if l := j.output.lastNonEmptyLine(); l != "" {
		last = l
	}
	return jobSnapshot{
		ID:         j.id,
		Command:    j.command,
		Status:     j.status,
		ExitCode:   j.exitCode,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
		Output:     out,
		LastLine:   last,
		LogPath:    j.logPath,
		Truncated:  j.output.truncated,
	}
}

func (j *job) summary() jobSnapshot {
	last := j.lastLine
	if l := j.output.lastNonEmptyLine(); l != "" {
		last = l
	}
	return jobSnapshot{
		ID:         j.id,
		Command:    j.command,
		Status:     j.status,
		ExitCode:   j.exitCode,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
		LastLine:   last,
		LogPath:    j.logPath,
		Truncated:  j.output.truncated,
	}
}

func (j *job) record() jobRecord {
	last := j.lastLine
	if l := j.output.lastNonEmptyLine(); l != "" {
		last = l
	}
	return jobRecord{
		ID:         j.id,
		Command:    j.command,
		Status:     j.status,
		ExitCode:   j.exitCode,
		StartedAt:  j.startedAt,
		FinishedAt: j.finishedAt,
		LogPath:    j.logPath,
		LastLine:   last,
	}
}

func defaultJobsLogDir() string {
	return filepath.Join(defaultConfigDir(), "logs", "jobs")
}

type jobManager struct {
	mu           sync.Mutex
	saveMu       sync.Mutex
	saveSeq      uint64
	lastSavedSeq uint64
	nextID       int
	jobs         []*job // newest first
	logDir       string
	journal      io.Writer // nil by default; opt-in via --log-jobs-to-stderr / JDI_LOG_JOBS_TO_STDERR
	onStart      func(int)
	onUpdate     func()
	onFinish     func(jobSnapshot)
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
	maxID := 0
	dirty := false
	seenIDs := make(map[int]bool, len(recs))
	for _, r := range recs {
		if r.ID <= 0 || seenIDs[r.ID] {
			dirty = true
			continue
		}
		seenIDs[r.ID] = true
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
		logPath := ""
		var out []byte
		var truncated bool
		if unlinkPath, ok := resolveUnlinkPathInsideDir(m.logDir, r.LogPath); ok && !m.isIndexPath(unlinkPath) {
			logPath = unlinkPath
			if resolved, ok := resolvePathInsideDir(m.logDir, logPath); ok && !m.isIndexPath(resolved) {
				out, truncated = readLogTail(m.logDir, resolved, maxJobOutputBytes)
			}
		}
		last := r.LastLine
		if l := lastNonEmptyLineBytes(out); l != "" {
			last = l
		}
		j := &job{
			id:         r.ID,
			command:    r.Command,
			status:     status,
			exitCode:   exitCode,
			startedAt:  r.StartedAt,
			finishedAt: finished,
			outputGen:  1,
			lastLine:   last,
			logPath:    logPath,
		}
		j.output.reset(out, truncated)
		m.jobs = append(m.jobs, j)
	}
	slices.SortFunc(m.jobs, func(a, b *job) int {
		return cmp.Compare(b.id, a.id)
	})
	m.nextID = maxID + 1
	var (
		saveSeq  uint64
		saveRecs []jobRecord
	)
	if dirty {
		saveSeq, saveRecs = m.snapshotRecordsLocked()
	}
	m.mu.Unlock()
	if dirty {
		m.saveRecords(saveSeq, saveRecs)
	}
}

func readLogTail(logDir, path string, limit int) ([]byte, bool) {
	resolved, ok := resolvePathInsideDir(logDir, path)
	if !ok {
		return nil, false
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, false
	}
	truncated := false
	if info.Size() > int64(limit) {
		truncated = true
		if _, err := f.Seek(info.Size()-int64(limit), io.SeekStart); err != nil {
			return nil, false
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, int64(limit)))
	if err != nil {
		return nil, false
	}
	return b, truncated
}

func (m *jobManager) snapshotRecordsLocked() (uint64, []jobRecord) {
	m.saveSeq++
	recs := make([]jobRecord, len(m.jobs))
	for i, j := range m.jobs {
		recs[i] = j.record()
	}
	return m.saveSeq, recs
}

func (m *jobManager) saveRecords(seq uint64, recs []jobRecord) {
	idxPath := m.indexPath()
	if idxPath == "" {
		return
	}
	m.saveMu.Lock()
	defer m.saveMu.Unlock()
	if seq <= m.lastSavedSeq {
		return
	}
	if err := os.MkdirAll(m.logDir, 0o700); err != nil {
		return
	}
	data, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return
	}
	if err := writeFileAtomic(idxPath, data, 0o600); err != nil {
		return
	}
	m.lastSavedSeq = seq
}

func (m *jobManager) openLogFile(id int, command string) (*os.File, string) {
	if m.logDir == "" {
		return nil, ""
	}
	if err := os.MkdirAll(m.logDir, 0o700); err != nil {
		return nil, ""
	}
	name := fmt.Sprintf("%03d-%s.log", id, slugify(firstWord(command)))
	fullPath := filepath.Join(m.logDir, name)
	f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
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
	var removedLog string
	if len(m.jobs) > maxRecentJobs {
		for i := len(m.jobs) - 1; i >= 0; i-- {
			if m.jobs[i].status != jobRunning {
				removedLog = m.jobs[i].logPath
				m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
				break
			}
		}
	}
	saveSeq, saveRecs := m.snapshotRecordsLocked()
	onStart := m.onStart
	onUpdate := m.onUpdate
	journal := m.journal
	m.mu.Unlock()

	if removedLog != "" {
		m.removeLogFile(removedLog)
	}
	m.saveRecords(saveSeq, saveRecs)

	if journal != nil {
		_, _ = fmt.Fprintf(journal, "[jdi job#%d] started: %s\n", id, command)
	}
	if onStart != nil {
		onStart(id)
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
	configureJobCmd(cmd)
	var initialLogBytes int64
	if logFile != nil {
		if info, err := logFile.Stat(); err == nil {
			initialLogBytes = info.Size()
		}
	}
	w := &jobWriter{mgr: m, job: j, logFile: logFile, logBytes: initialLogBytes, journal: m.journal}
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
			if j.output.empty() {
				j.output.write([]byte(err.Error()))
				j.outputGen++
			}
		}
	default:
		j.status = jobDone
		j.exitCode = 0
	}
	snap := j.snapshot()
	j.lastLine = snap.LastLine
	saveSeq, saveRecs := m.snapshotRecordsLocked()
	onUpdate := m.onUpdate
	onFinish := m.onFinish
	journal := m.journal
	m.mu.Unlock()

	if logFile != nil {
		_, _ = fmt.Fprintf(logFile, "\n# finished: %s (status=%s exit=%d)\n",
			snap.FinishedAt.Format(time.RFC3339), snap.Status.label(), snap.ExitCode)
	}
	m.saveRecords(saveSeq, saveRecs)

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
	mu        sync.Mutex
	mgr       *jobManager
	job       *job
	logFile   *os.File
	logBytes  int64
	logCapped bool
	journal   io.Writer
	lineBuf   bytes.Buffer
	lastPush  time.Time
}

func (w *jobWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	// Persist raw bytes directly to the job's log file up to maxJobLogBytes.
	if w.logFile != nil && !w.logCapped && len(p) > 0 {
		remaining := maxJobLogBytes - w.logBytes
		if remaining <= 0 {
			w.logCapped = true
			_, _ = io.WriteString(w.logFile, jobLogTruncatedNotice)
		} else if int64(len(p)) <= remaining {
			n, _ := w.logFile.Write(p)
			w.logBytes += int64(n)
		} else {
			n, _ := w.logFile.Write(p[:remaining])
			w.logBytes += int64(n)
			w.logCapped = true
			_, _ = io.WriteString(w.logFile, jobLogTruncatedNotice)
		}
	}

	// Tee complete lines to journal when explicitly enabled without O(N^2) string concat.
	if w.journal != nil && len(p) > 0 {
		rem := p
		for len(rem) > 0 {
			idx := bytes.IndexByte(rem, '\n')
			if idx < 0 {
				w.writePartialJournal(rem)
				break
			}
			line := rem[:idx]
			rem = rem[idx+1:]
			if w.lineBuf.Len() > 0 {
				w.lineBuf.Write(line)
				_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, w.lineBuf.Bytes())
				w.lineBuf.Reset()
			} else {
				_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, line)
			}
		}
	}

	shouldNotify := time.Since(w.lastPush) >= 120*time.Millisecond
	if shouldNotify {
		w.lastPush = time.Now()
	}

	w.mgr.mu.Lock()
	w.job.output.write(p)
	if len(p) > 0 {
		w.job.outputGen++
	}
	var onUpdate func()
	if shouldNotify {
		onUpdate = w.mgr.onUpdate
	}
	w.mgr.mu.Unlock()
	w.mu.Unlock()

	if onUpdate != nil {
		onUpdate()
	}
	return len(p), nil
}

func (w *jobWriter) writePartialJournal(p []byte) {
	for len(p) > 0 {
		space := maxJobOutputBytes - w.lineBuf.Len()
		if space <= 0 {
			_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, w.lineBuf.Bytes())
			w.lineBuf.Reset()
			space = maxJobOutputBytes
		}
		if len(p) <= space {
			w.lineBuf.Write(p)
			return
		}
		w.lineBuf.Write(p[:space])
		_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, w.lineBuf.Bytes())
		w.lineBuf.Reset()
		p = p[space:]
	}
}

func (w *jobWriter) flushJournal() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.journal != nil && w.lineBuf.Len() > 0 {
		_, _ = fmt.Fprintf(w.journal, "[jdi job#%d] %s\n", w.job.id, w.lineBuf.Bytes())
		w.lineBuf.Reset()
	}
}

func (m *jobManager) listSummary() []jobSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]jobSnapshot, len(m.jobs))
	for i, j := range m.jobs {
		out[i] = j.summary()
	}
	return out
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

// getIfChanged avoids copying j.output when knownGen matches j.outputGen.
func (m *jobManager) getIfChanged(id int, knownGen uint64, cachedOutput string) (jobSnapshot, uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.id == id {
			if j.outputGen == knownGen && knownGen != 0 {
				snap := j.summary()
				snap.Output = cachedOutput
				return snap, j.outputGen, true
			}
			snap := j.snapshot()
			return snap, j.outputGen, true
		}
	}
	return jobSnapshot{}, 0, false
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
	var (
		onUpdate   func()
		removedLog string
		saveSeq    uint64
		saveRecs   []jobRecord
		removed    bool
	)
	for i, j := range m.jobs {
		if j.id == id {
			if j.cancel != nil {
				j.cancel()
			}
			removedLog = j.logPath
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
			saveSeq, saveRecs = m.snapshotRecordsLocked()
			onUpdate = m.onUpdate
			removed = true
			break
		}
	}
	m.mu.Unlock()
	if removedLog != "" {
		m.removeLogFile(removedLog)
	}
	if removed {
		m.saveRecords(saveSeq, saveRecs)
	}
	if onUpdate != nil {
		onUpdate()
	}
}

// isIndexPath reports whether target matches m.indexPath() either lexically
// (unfollowed leaf, protecting a symlinked index.json) or after symlink
// resolution (blocking sym.log -> index.json reads/deletions), failing closed on error.
func (m *jobManager) isIndexPath(target string) bool {
	idxPath := m.indexPath()
	if idxPath == "" {
		return false
	}
	unfollowed, ok := resolveUnlinkPathInsideDir(m.logDir, idxPath)
	if !ok {
		return true
	}
	followed, err := resolvePathComponentwise(idxPath)
	if err != nil {
		return true
	}
	matchPath := func(a, b string) bool {
		if a == b {
			return true
		}
		if (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && strings.EqualFold(a, b) {
			return true
		}
		if ai, err1 := os.Lstat(a); err1 == nil {
			if bi, err2 := os.Lstat(b); err2 == nil && os.SameFile(ai, bi) {
				return true
			}
		}
		return false
	}
	if matchPath(target, unfollowed) || matchPath(target, followed) {
		return true
	}
	if ti, err1 := os.Stat(target); err1 == nil {
		if ii, err2 := os.Stat(idxPath); err2 == nil && os.SameFile(ti, ii) {
			return true
		}
	}
	return false
}

func (m *jobManager) removeLogFile(path string) {
	target, ok := resolveUnlinkPathInsideDir(m.logDir, path)
	if !ok || m.isIndexPath(target) {
		return
	}
	_ = os.Remove(target)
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
