package main

import (
	"bytes"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/quick"
	"time"
	"unicode/utf8"
)

// Property tests covering every bug fix in git history (8d61908, 7857af7)
// and verifying core invariants that hold without counterexamples.

func TestPropBoundedOutputRingMatchesTailModel(t *testing.T) {
	f := func(limit uint8, chunks [][]byte) bool {
		lim := int(limit%64) + 1
		var ring boundedOutput
		ring.limit = lim
		var model []byte
		modelTrunc := false

		for _, c := range chunks {
			ring.write(c)
			model = append(model, c...)
			if len(model) > lim {
				model = model[len(model)-lim:]
				modelTrunc = true
			}
			if ring.String() != string(model) {
				return false
			}
			if ring.truncated != modelTrunc {
				return false
			}
			if ring.empty() != (len(model) == 0) {
				return false
			}
			if ring.lastNonEmptyLine() != lastNonEmptyLine(string(model)) {
				return false
			}
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

func TestPropBoundedOutputLastLineUnicodeWrap(t *testing.T) {
	// Regression property for jobs.go:202-207: multi-byte Unicode whitespace
	// straddling the ring-buffer wrap boundary after '\n' must match lastNonEmptyLine(String()).
	ws := []string{" ", "\t", "\n", "\r\n", "\u00a0", "\u2003", "\u3000"}
	rng := rand.New(rand.NewSource(42))
	for range 500 {
		lim := 1 + rng.Intn(24)
		var ring boundedOutput
		ring.limit = lim
		var model []byte
		for range 1 + rng.Intn(10) {
			var chunk string
			switch rng.Intn(4) {
			case 0:
				chunk = ws[rng.Intn(len(ws))]
			case 1:
				chunk = "αβγ"
			case 2:
				chunk = "hi"
			default:
				chunk = "\u2003\u2003"
			}
			b := []byte(chunk)
			ring.write(b)
			model = append(model, b...)
			if len(model) > lim {
				model = model[len(model)-lim:]
			}
			if got, want := ring.lastNonEmptyLine(), lastNonEmptyLine(string(model)); got != want {
				t.Fatalf("lim=%d model=%q got=%q want=%q", lim, model, got, want)
			}
		}
	}
}

func TestPropCommandsJSONRoundTripArbitraryText(t *testing.T) {
	// Regression property for pipe-delimited commands.txt -> commands.json (8d61908):
	// titles, commands, and descriptions containing '|', '\n', quotes, and unicode survive round-trip.
	f := func(titleRaw, cmdRaw, descRaw string) bool {
		title := strings.TrimSpace(titleRaw)
		cmd := strings.TrimSpace(cmdRaw)
		desc := strings.TrimSpace(descRaw)
		if title == "" || cmd == "" || !utf8.ValidString(title) || !utf8.ValidString(cmd) || !utf8.ValidString(desc) {
			return true
		}
		dir := t.TempDir()
		path := filepath.Join(dir, "commands.json")
		if err := saveCommand(path, 0, title, cmd, desc); err != nil {
			return false
		}
		info, err := os.Stat(path)
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			return false
		}
		loaded, _ := loadCommands(path)
		if len(loaded) != 1 {
			return false
		}
		got := loaded[0]
		wantDetail := desc
		if wantDetail == "" {
			wantDetail = cmd
		}
		return got.Title == title && got.Value == cmd && got.Detail == wantDetail && got.CommandID != ""
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 150}); err != nil {
		t.Fatal(err)
	}
}

func TestPropPromptFrontmatterTitlePreservedOverHeading(t *testing.T) {
	// Regression property (8d61908): frontmatter title is preserved even when body starts with '# Heading'.
	f := func(titleSeed, headingSeed, bodyTail string) bool {
		title := strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ").Replace(titleSeed))
		heading := strings.TrimSpace(strings.NewReplacer("\n", " ", "\r", " ").Replace(headingSeed))
		tail := strings.ReplaceAll(bodyTail, "\r\n", "\n")
		if title == "" || heading == "" {
			return true
		}
		raw := fmt.Sprintf("---\ntitle: %s\n---\n\n# %s\n%s\n", title, heading, tail)
		e := parsePromptFile("/tmp/x.md", "x.md", raw)
		return e.Title == title && strings.HasPrefix(e.Value, "# "+heading)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 250}); err != nil {
		t.Fatal(err)
	}
}

func TestPropIsPathInsideDirLexicalContainment(t *testing.T) {
	// Regression property (7857af7): lexical traversal, sibling-prefix, and dir-self paths are rejected.
	// Note: symlink escape is NOT covered by lexical checks (documented in audit).
	f := func(suffix string) bool {
		base := t.TempDir()
		dir := filepath.Join(base, "safe")
		var b strings.Builder
		for _, r := range suffix {
			if r < 0x20 || strings.ContainsRune(`/\.:"|?*<>`, r) {
				continue
			}
			b.WriteRune(r)
		}
		cleanSeg := b.String()
		if cleanSeg == "" {
			cleanSeg = "a"
		}
		if isPathInsideDir(dir, dir) {
			return false
		}
		if isPathInsideDir(dir, filepath.Join(base, "safe-evil", cleanSeg)) {
			return false
		}
		if isPathInsideDir(dir, filepath.Join(dir, "..", cleanSeg)) {
			return false
		}
		if isPathInsideDir(dir, filepath.Join(dir, "..", "safe-evil", cleanSeg)) {
			return false
		}
		if !isPathInsideDir(dir, filepath.Join(dir, cleanSeg)) {
			return false
		}
		return !isPathInsideDir("", filepath.Join(dir, cleanSeg)) && !isPathInsideDir(dir, "")
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestPropJobWriterDiskCapAndSingleNotice(t *testing.T) {
	// Regression property (7857af7): on-disk job log never writes payload bytes past maxJobLogBytes
	// and emits at most one truncation notice.
	const capOverride = maxJobLogBytes
	rng := rand.New(rand.NewSource(7))
	for range 8 {
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		logPath := filepath.Join(dir, "job.log")
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		j := &job{id: 1, command: "gen", status: jobRunning, logPath: logPath}
		m.jobs = []*job{j}
		w := &jobWriter{mgr: m, job: j, logFile: f}

		total := 0
		chunk := bytes.Repeat([]byte("Z"), 128*1024)
		for total < capOverride+512*1024 {
			n := rng.Intn(len(chunk)) + 1
			_, _ = w.Write(chunk[:n])
			total += n
		}
		sentinel := []byte("PAST-CAP-SENTINEL")
		_, _ = w.Write(sentinel)
		_ = f.Close()

		data, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) != capOverride+len(jobLogTruncatedNotice) {
			t.Fatalf("len=%d want=%d", len(data), capOverride+len(jobLogTruncatedNotice))
		}
		if got := bytes.Count(data, []byte(jobLogTruncatedNotice)); got != 1 {
			t.Fatalf("notice count=%d want=1", got)
		}
		if bytes.Contains(data, sentinel) {
			t.Fatal("sentinel leaked past cap")
		}
	}
}

func TestPropJobManagerSaveSeqMonotonic(t *testing.T) {
	// Regression property (8d61908): stale saveRecords(seq) never overwrites a newer saved seq.
	f := func(seqs []uint8) bool {
		if len(seqs) == 0 {
			return true
		}
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		var maxSeq uint64
		for _, s := range seqs {
			seq := uint64(s) + 1
			recs := []jobRecord{{ID: int(seq), Command: fmt.Sprintf("cmd-%d", seq), Status: jobDone}}
			m.saveRecords(seq, recs)
			if seq > maxSeq {
				maxSeq = seq
			}
			if m.lastSavedSeq != maxSeq {
				return false
			}
		}
		// Reload and confirm persisted record matches maxSeq, not the last call.
		m2 := newJobManagerWithDir(dir, nil)
		return len(m2.jobs) == 1 && m2.jobs[0].id == int(maxSeq)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 80}); err != nil {
		t.Fatal(err)
	}
}

func TestPropFrecencySaveSeqMonotonicAndDecayBounded(t *testing.T) {
	// Regression properties (8d61908):
	// 1. saveSnapshot ignores stale seq <= lastSavedSeq.
	// 2. frecencyScore is always in [0, count] and monotonically non-increasing in age.
	f := func(count uint8, age1Hours, age2Hours uint16) bool {
		now := time.Now().UTC()
		rec := usageRecord{Count: int(count), LastUsed: now.Add(-time.Duration(age1Hours) * time.Hour)}
		s1 := frecencyScore(rec, now)
		if math.IsNaN(s1) || math.IsInf(s1, 0) || s1 < 0 || s1 > float64(rec.Count) {
			return false
		}
		a1, a2 := int(age1Hours), int(age2Hours)
		if a1 > a2 {
			a1, a2 = a2, a1
		}
		rEarly := usageRecord{Count: int(count), LastUsed: now.Add(-time.Duration(a1) * time.Hour)}
		rLate := usageRecord{Count: int(count), LastUsed: now.Add(-time.Duration(a2) * time.Hour)}
		return frecencyScore(rEarly, now) >= frecencyScore(rLate, now)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	s := newFrecencyStore(path)
	if err := s.saveSnapshot(10, map[string]usageRecord{"new": {Count: 10, LastUsed: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	if err := s.saveSnapshot(5, map[string]usageRecord{"old": {Count: 1, LastUsed: time.Now().UTC()}}); err != nil {
		t.Fatal(err)
	}
	s2 := newFrecencyStore(path)
	if err := s2.load(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s2.records["old"]; ok {
		t.Fatal("stale snapshot overwrote newer state")
	}
	if s2.records["new"].Count != 10 {
		t.Fatalf("new count=%d want=10", s2.records["new"].Count)
	}
}

func TestPropResolveConfigRejectsInvalidBooleans(t *testing.T) {
	// Regression property (7857af7): any non-ParseBool value in settings.toml or env returns an error.
	f := func(raw string) bool {
		clean := strings.NewReplacer("\n", "", "\r", "", "#", "", `"`, "", `'`, "").Replace(strings.TrimSpace(raw))
		if clean == "" {
			return true
		}
		if _, err := strconv.ParseBool(clean); err == nil {
			return true
		}
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "settings.toml")
		content := fmt.Sprintf("hide_on_blur = %q\n", clean)
		if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
			return false
		}
		emptyCfg := filepath.Join(dir, "empty.toml")
		if err := os.WriteFile(emptyCfg, nil, 0o600); err != nil {
			return false
		}
		_, _, _, errFile := resolveConfig([]string{"--config", cfgPath}, func(string) (string, bool) { return "", false })
		_, _, _, errEnv := resolveConfig([]string{"--config", emptyCfg}, func(k string) (string, bool) {
			if k == "JDI_HIDE_ON_BLUR" {
				return clean, true
			}
			return "", false
		})
		return errFile != nil && errEnv != nil
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 150}); err != nil {
		t.Fatal(err)
	}
}

func TestPropParseCommandHandlesValuedFlags(t *testing.T) {
	// Regression property (7857af7): valued flags before a subcommand never masquerade as the command.
	cmds := []string{"show", "hide", "reload", "new-prompt", "quit", "toggle"}
	f := func(shortcut string, idx uint8) bool {
		sc := strings.NewReplacer("\x00", "", "-", "x").Replace(shortcut)
		if sc == "" {
			sc = "Alt+Space"
		}
		cmd := cmds[int(idx)%len(cmds)]
		got := parseCommand([]string{"jdi", "--shortcut", sc, "--hide-on-blur=false", cmd})
		return got == cmd
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatal(err)
	}
}

func TestPropHasModePrefixAgreesWithResolveModePrefix(t *testing.T) {
	prefixes := []string{"", ">", "p:", "P:", ":", ";", "s:", "S:", "w:", "W:", "@", "a:", "A:", "x:", "  "}
	f := func(pIdx uint8, rest string) bool {
		q := prefixes[int(pIdx)%len(prefixes)] + rest
		eff, _ := resolveModePrefix(modeAll, q)
		return hasModePrefix(q) == (eff != modeAll)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}

func TestPropFrecencySortPinsJobsFirst(t *testing.T) {
	// Implicit invariant: frecency sort never moves non-job entries ahead of job entries
	// and preserves relative order among jobs.
	f := func(kinds []uint8, counts []uint8) bool {
		n := min(len(kinds), len(counts))
		if n < 2 {
			return true
		}
		entries := make([]entry, n)
		fs := newFrecencyStore("")
		now := time.Now().UTC()
		var wantJobIDs []string
		for i := range n {
			k := entryKind(int(kinds[i]) % 7)
			id := fmt.Sprintf("e:%d", i)
			entries[i] = entry{Kind: k, ID: id}
			if k == kindJob {
				wantJobIDs = append(wantJobIDs, id)
			}
			fs.records[id] = usageRecord{Count: int(counts[i]) + 1, LastUsed: now}
		}
		fs.sortEntries(entries, now)
		seenNonJob := false
		var gotJobIDs []string
		for _, e := range entries {
			if e.Kind == kindJob {
				if seenNonJob {
					return false
				}
				gotJobIDs = append(gotJobIDs, e.ID)
			} else {
				seenNonJob = true
			}
		}
		return slices.Equal(wantJobIDs, gotJobIDs)
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 300}); err != nil {
		t.Fatal(err)
	}
}

func TestPropLoadHistoryMarksRunningJobsFailed(t *testing.T) {
	// Regression property: any job persisted as jobRunning becomes jobFailed (exit -1) on reload.
	f := func(ids []uint8) bool {
		if len(ids) == 0 {
			return true
		}
		dir := t.TempDir()
		recs := make([]jobRecord, 0, len(ids))
		for _, id := range ids {
			recs = append(recs, jobRecord{
				ID:        int(id) + 1,
				Command:   "echo hi",
				Status:    jobRunning,
				StartedAt: time.Now().Add(-time.Minute),
			})
		}
		m := newJobManagerWithDir(dir, nil)
		m.saveRecords(1, recs)

		reloaded := newJobManagerWithDir(dir, nil)
		for _, j := range reloaded.jobs {
			if j.status != jobFailed || j.exitCode != -1 || j.finishedAt.IsZero() {
				return false
			}
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 50}); err != nil {
		t.Fatal(err)
	}
}

func TestRegressionAuditFixes(t *testing.T) {
	t.Run("isPathInsideDir_and_deletePrompt_reject_symlink_escape", func(t *testing.T) {
		root := t.TempDir()
		inside := filepath.Join(root, "inside")
		outside := filepath.Join(root, "outside")
		if err := os.MkdirAll(inside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o700); err != nil {
			t.Fatal(err)
		}
		secret := filepath.Join(outside, "secret.md")
		if err := os.WriteFile(secret, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(inside, "escape")
		if err := os.Symlink(outside, link); err != nil {
			t.Skip(err)
		}
		escaped := filepath.Join(link, "secret.md")
		if isPathInsideDir(inside, escaped) {
			t.Fatalf("expected symlink escape %q to be rejected", escaped)
		}
		if err := deletePrompt(inside, escaped); err == nil {
			t.Fatal("expected deletePrompt to reject symlink escape")
		}
		if err := deletePrompt(inside, secret); err == nil {
			t.Fatal("expected deletePrompt to reject path outside dir")
		}
		if _, err := os.Stat(secret); err != nil {
			t.Fatalf("outside secret must remain intact: %v", err)
		}
	})

	t.Run("frecency_load_merge_is_monotonic", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "state.json")
		t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		t2 := t1.Add(24 * time.Hour)

		s := newFrecencyStore(p)
		s.records["a"] = usageRecord{Count: 5, LastUsed: t1}
		if err := os.WriteFile(p, []byte(`{"usage":{"a":{"count":1,"last_used":"`+t2.Format(time.RFC3339)+`"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.load(); err != nil {
			t.Fatal(err)
		}
		if s.records["a"].Count != 5 || !s.records["a"].LastUsed.Equal(t2) {
			t.Fatalf("got %+v, want Count=5 LastUsed=%v", s.records["a"], t2)
		}
	})

	t.Run("saveShortcutSetting_round_trip_section_dup_and_perms", func(t *testing.T) {
		dir := t.TempDir()

		// Unrelated trailing section must not capture shortcut.
		p1 := filepath.Join(dir, "s1.toml")
		if err := os.WriteFile(p1, []byte("[ui]\ntheme = \"dark\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := saveShortcutSetting(p1, "Alt+Space"); err != nil {
			t.Fatal(err)
		}
		var cfg1 config
		if err := applySettingsFile(&cfg1, p1, map[string]bool{}); err != nil {
			t.Fatal(err)
		}
		if cfg1.shortcut != "Alt+Space" {
			t.Fatalf("section leak: got %q want Alt+Space", cfg1.shortcut)
		}
		info, err := os.Stat(p1)
		if err != nil {
			t.Fatalf("stat %s: %v", p1, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 perms, got perm=%o", info.Mode().Perm())
		}

		// Escaped value round-trips via strconv.Unquote.
		p2 := filepath.Join(dir, "s2.toml")
		if err := saveShortcutSetting(p2, `Ctrl+\`); err != nil {
			t.Fatal(err)
		}
		var cfg2 config
		if err := applySettingsFile(&cfg2, p2, map[string]bool{}); err != nil {
			t.Fatal(err)
		}
		if cfg2.shortcut != `Ctrl+\` {
			t.Fatalf("escape round-trip: got %q want %q", cfg2.shortcut, `Ctrl+\`)
		}

		// Duplicate key updates the last (winning) occurrence.
		p3 := filepath.Join(dir, "s3.toml")
		if err := os.WriteFile(p3, []byte("shortcut = \"Ctrl+A\"\n[general]\nshortcut = \"Ctrl+B\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := saveShortcutSetting(p3, "Alt+Space"); err != nil {
			t.Fatal(err)
		}
		var cfg3 config
		if err := applySettingsFile(&cfg3, p3, map[string]bool{}); err != nil {
			t.Fatal(err)
		}
		if cfg3.shortcut != "Alt+Space" {
			t.Fatalf("duplicate key: got %q want Alt+Space", cfg3.shortcut)
		}
	})

	t.Run("savePrompt_sanitizes_frontmatter_newlines", func(t *testing.T) {
		dir := t.TempDir()
		p, err := savePrompt(dir, "", "Evil\n---\nInjected", "d1\nd2", "t1\nt2", "real body")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		e := parsePromptFile(p, filepath.Base(p), string(raw))
		if e.Value != "real body" {
			t.Fatalf("frontmatter injection: body=%q want %q", e.Value, "real body")
		}
		if strings.Contains(e.Title, "\n") || strings.Contains(e.Detail, "\n") {
			t.Fatalf("newlines leaked into frontmatter: title=%q desc=%q", e.Title, e.Detail)
		}
	})

	t.Run("jobWriter_journal_flushes_long_no_newline_bounded", func(t *testing.T) {
		var journal bytes.Buffer
		m := newJobManager()
		j := &job{id: 1, command: "x", status: jobRunning}
		w := &jobWriter{mgr: m, job: j, journal: &journal}
		chunk := bytes.Repeat([]byte("a"), 64*1024)
		for range 10 {
			if _, err := w.Write(chunk); err != nil {
				t.Fatal(err)
			}
			if w.lineBuf.Len() > maxJobOutputBytes {
				t.Fatalf("lineBuf exceeded cap mid-stream: %d > %d", w.lineBuf.Len(), maxJobOutputBytes)
			}
		}
		if journal.Len() == 0 {
			t.Fatal("expected partial-line flush to emit bytes before flushJournal()")
		}
		w.flushJournal()
		if w.lineBuf.Len() != 0 {
			t.Fatalf("expected empty lineBuf after flush, got %d", w.lineBuf.Len())
		}
		if got := strings.Count(journal.String(), "a"); got != 10*64*1024 {
			t.Fatalf("lost journal bytes: got %d want %d", got, 10*64*1024)
		}
	})

	t.Run("filter_title_beats_body_even_when_long", func(t *testing.T) {
		e := entry{Kind: kindPrompt, Title: strings.Repeat("a", 4600), Value: "needle"}
		e.index()
		sTitle, okT := entryTokenScore(e, "a")
		sBody, okB := entryTokenScore(e, "needle")
		if !okT || !okB || sTitle <= sBody {
			t.Fatalf("expected title score (%d, %v) > body score (%d, %v)", sTitle, okT, sBody, okB)
		}
	})

	t.Run("openSaveCommand_truncates_utf8_on_rune_boundary", func(t *testing.T) {
		l := &launcher{}
		cmd := "a" + strings.Repeat("é", 40)
		l.openSaveCommand(cmd, 0)
		if !utf8.ValidString(l.cmdEditor.title) {
			t.Fatalf("invalid UTF-8 title: %q", l.cmdEditor.title)
		}
		if len([]rune(l.cmdEditor.title)) != 36 {
			t.Fatalf("rune len=%d want 36", len([]rune(l.cmdEditor.title)))
		}
	})

	t.Run("resolveSiteURL_path_vs_query_escaping", func(t *testing.T) {
		if got := resolveSiteURL("https://example.com/wiki/%s", "go lang"); got != "https://example.com/wiki/go%20lang" {
			t.Fatalf("path escape got %q", got)
		}
		if got := resolveSiteURL("https://example.com/search?q=%s", "go lang"); got != "https://example.com/search?q=go+lang" {
			t.Fatalf("query escape got %q", got)
		}
	})

	t.Run("saved_command_by_id_survives_external_reorder", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "commands.json")
		if err := saveCommand(p, 0, "First", "echo 1", ""); err != nil {
			t.Fatal(err)
		}
		if err := saveCommand(p, 0, "Second", "echo 2", ""); err != nil {
			t.Fatal(err)
		}
		loaded, _ := loadCommands(p)
		secondID := loaded[1].CommandID
		// Externally delete first item, shifting Second from line 2 to line 1.
		if err := deleteCommand(p, 1); err != nil {
			t.Fatal(err)
		}
		if err := saveCommandByID(p, secondID, 2, "Second Updated", "echo 22", "desc"); err != nil {
			t.Fatal(err)
		}
		loaded, _ = loadCommands(p)
		if len(loaded) != 1 || loaded[0].Title != "Second Updated" || loaded[0].Value != "echo 22" {
			t.Fatalf("unexpected commands after ID update: %+v", loaded)
		}
		if err := deleteCommandByID(p, secondID, 99); err != nil {
			t.Fatal(err)
		}
		loaded, _ = loadCommands(p)
		if len(loaded) != 0 {
			t.Fatalf("expected empty commands after ID delete, got %+v", loaded)
		}
	})

	t.Run("loadHistory_sorts_desc_and_deduplicates", func(t *testing.T) {
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		recs := []jobRecord{
			{ID: 2, Command: "two", Status: jobDone},
			{ID: 5, Command: "five", Status: jobDone},
			{ID: 2, Command: "dup-two", Status: jobFailed},
			{ID: 0, Command: "invalid", Status: jobDone},
			{ID: 3, Command: "three", Status: jobDone},
		}
		m.saveRecords(1, recs)
		reloaded := newJobManagerWithDir(dir, nil)
		if len(reloaded.jobs) != 3 {
			t.Fatalf("len=%d want 3", len(reloaded.jobs))
		}
		if reloaded.jobs[0].id != 5 || reloaded.jobs[1].id != 3 || reloaded.jobs[2].id != 2 {
			t.Fatalf("unexpected order: %d, %d, %d", reloaded.jobs[0].id, reloaded.jobs[1].id, reloaded.jobs[2].id)
		}
		if reloaded.nextID != 6 {
			t.Fatalf("nextID=%d want 6", reloaded.nextID)
		}
		// Persisted jobs start with non-zero outputGen so getIfChanged reuses cached output.
		if _, gen, ok := reloaded.getIfChanged(5, 0, ""); !ok || gen == 0 {
			t.Fatalf("expected non-zero outputGen for reloaded job, got ok=%v gen=%d", ok, gen)
		}
	})

	t.Run("jobManager_getIfChanged_reuses_cached_output", func(t *testing.T) {
		m := newJobManager()
		j := &job{id: 1, command: "cmd", status: jobRunning}
		j.output.write([]byte("hello"))
		j.outputGen = 1
		m.jobs = []*job{j}

		snap, gen, ok := m.getIfChanged(1, 0, "")
		if !ok || gen != 1 || snap.Output != "hello" {
			t.Fatalf("initial getIfChanged: ok=%v gen=%d out=%q", ok, gen, snap.Output)
		}
		// Sentinel cached string proves j.output.String() was not re-materialized.
		snap2, gen2, ok := m.getIfChanged(1, gen, "CACHED")
		if !ok || gen2 != 1 || snap2.Output != "CACHED" {
			t.Fatalf("cached getIfChanged: ok=%v gen=%d out=%q", ok, gen2, snap2.Output)
		}
	})

	t.Run("filter_exact_site_title_not_swallowed_as_search", func(t *testing.T) {
		entries := cloneIndexed(sampleSites)
		res, _ := filterEntries(entries, modeAll, "github search")
		if len(res) == 0 || res[0].Title != "GitHub Search" || res[0].SearchQuery != "" {
			t.Fatalf("expected title match without SearchQuery, got %+v", res)
		}
		res2, _ := filterEntries(entries, modeAll, "github mygo")
		if len(res2) == 0 || res2[0].SearchQuery != "mygo" {
			t.Fatalf("expected SearchQuery=mygo, got %+v", res2)
		}
	})

	t.Run("snippet_and_site_ids_survive_line_insertion_and_dedupe_collisions", func(t *testing.T) {
		dir := t.TempDir()
		notes1 := filepath.Join(dir, "notes1.txt")
		notes2 := filepath.Join(dir, "notes2.txt")
		_ = os.WriteFile(notes1, []byte("Email|a@example.com\nEmail|b@example.com\n"), 0o600)
		_ = os.WriteFile(notes2, []byte("Inserted|top\nEmail|a@example.com\nEmail|b@example.com\n"), 0o600)
		s1, _ := loadSnippets(notes1)
		s2, _ := loadSnippets(notes2)
		if s1[0].ID != s2[1].ID || s1[1].ID != s2[2].ID {
			t.Fatalf("snippet IDs shifted on line insert: s1=%v s2=%v", []string{s1[0].ID, s1[1].ID}, []string{s2[1].ID, s2[2].ID})
		}
		if s1[0].ID == s1[1].ID {
			t.Fatalf("duplicate snippet titles collided on ID %q", s1[0].ID)
		}

		sites1 := filepath.Join(dir, "sites1.txt")
		sites2 := filepath.Join(dir, "sites2.txt")
		_ = os.WriteFile(sites1, []byte("GH|https://github.com\nGH2|https://github.com\n"), 0o600)
		_ = os.WriteFile(sites2, []byte("New|https://example.com\nGH|https://github.com\nGH2|https://github.com\n"), 0o600)
		w1, _ := loadSites(sites1)
		w2, _ := loadSites(sites2)
		if w1[0].ID != w2[1].ID || w1[1].ID != w2[2].ID {
			t.Fatalf("site IDs shifted on line insert: w1=%v w2=%v", []string{w1[0].ID, w1[1].ID}, []string{w2[1].ID, w2[2].ID})
		}
		if w1[0].ID == w1[1].ID {
			t.Fatalf("duplicate site URLs collided on ID %q", w1[0].ID)
		}
	})

	t.Run("pasteFocusDelay_env_override_and_bounds", func(t *testing.T) {
		noEnv := func(string) (string, bool) { return "", false }
		if got := pasteFocusDelay(noEnv); got != defaultPasteFocusDelay {
			t.Fatalf("default delay = %v, want %v", got, defaultPasteFocusDelay)
		}
		set := func(v string) func(string) (string, bool) {
			return func(k string) (string, bool) { return v, k == "JDI_PASTE_DELAY_MS" }
		}
		if got := pasteFocusDelay(set("0")); got != 0 {
			t.Fatalf("delay(0) = %v, want 0", got)
		}
		if got := pasteFocusDelay(set("45")); got != 45*time.Millisecond {
			t.Fatalf("delay(45) = %v, want 45ms", got)
		}
		if got := pasteFocusDelay(set("-5")); got != defaultPasteFocusDelay {
			t.Fatalf("delay(-5) = %v, want default", got)
		}
		if got := pasteFocusDelay(set("99999")); got != defaultPasteFocusDelay {
			t.Fatalf("delay(99999) = %v, want default", got)
		}
		if got := pasteFocusDelay(set("nope")); got != defaultPasteFocusDelay {
			t.Fatalf("delay(nope) = %v, want default", got)
		}
	})

	t.Run("resolvePathInsideDir_blocks_symlink_dotdot_dangling_and_loops", func(t *testing.T) {
		root := t.TempDir()
		inside := filepath.Join(root, "inside")
		outside := filepath.Join(root, "outside")
		outsideSub := filepath.Join(outside, "sub")
		if err := os.MkdirAll(inside, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outsideSub, 0o700); err != nil {
			t.Fatal(err)
		}
		secret := filepath.Join(outside, "secret.md")
		if err := os.WriteFile(secret, []byte("top-secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkSub := filepath.Join(inside, "link")
		if err := os.Symlink(outsideSub, linkSub); err != nil {
			t.Skip(err)
		}
		// Classic POSIX traversal: inside/link/../secret.md escapes via symlink resolution before "..".
		traversal := linkSub + string(filepath.Separator) + ".." + string(filepath.Separator) + "secret.md"
		if isPathInsideDir(inside, traversal) {
			t.Fatalf("symlink + .. bypass allowed: %q", traversal)
		}
		if got, _ := readLogTail(inside, traversal, 1024); got != nil {
			t.Fatalf("readLogTail leaked outside file: %q", got)
		}
		if err := deletePrompt(inside, traversal); err == nil {
			t.Fatal("deletePrompt allowed symlink + .. escape")
		}
		// Dangling symlink inside dir pointing outside must be rejected.
		dangling := filepath.Join(inside, "dangling.md")
		if err := os.Symlink(filepath.Join(outside, "does-not-exist.md"), dangling); err != nil {
			t.Fatal(err)
		}
		if isPathInsideDir(inside, dangling) {
			t.Fatalf("dangling symlink escape allowed: %q", dangling)
		}
		// Symlink loop must fail closed.
		loopA := filepath.Join(inside, "loopA")
		loopB := filepath.Join(inside, "loopB")
		_ = os.Symlink(loopB, loopA)
		_ = os.Symlink(loopA, loopB)
		if isPathInsideDir(inside, loopA) {
			t.Fatalf("symlink loop unexpectedly allowed: %q", loopA)
		}
		if _, err := os.Stat(secret); err != nil {
			t.Fatalf("outside secret was disturbed: %v", err)
		}
	})

	t.Run("uniqueEntryID_avoids_natural_hash_suffix_collision", func(t *testing.T) {
		dir := t.TempDir()
		sites := filepath.Join(dir, "sites.txt")
		content := "A|https://example.com/p\nB|https://example.com/p\nC|https://example.com/p#2\n"
		if err := os.WriteFile(sites, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, _ := loadSites(sites)
		seen := map[string]bool{}
		for _, e := range got {
			if seen[e.ID] {
				t.Fatalf("colliding site ID %q in %+v", e.ID, got)
			}
			seen[e.ID] = true
		}
	})

	t.Run("filter_exact_site_title_handles_multiple_spaces", func(t *testing.T) {
		entries := cloneIndexed(sampleSites)
		res, _ := filterEntries(entries, modeAll, "github  search")
		if len(res) == 0 || res[0].Title != "GitHub Search" || res[0].SearchQuery != "" {
			t.Fatalf("expected title match without SearchQuery, got %+v", res)
		}
	})

	t.Run("resolveConfig_expands_tilde_in_config_flag", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		if runtime.GOOS == "windows" {
			t.Setenv("USERPROFILE", home)
		}
		cfgFile := filepath.Join(home, "custom-jdi.toml")
		if err := os.WriteFile(cfgFile, []byte("shortcut = \"Alt+K\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, _, _, err := resolveConfig([]string{"--config", "~/custom-jdi.toml"}, func(string) (string, bool) { return "", false })
		if err != nil {
			t.Fatalf("resolveConfig(--config ~/...) error: %v", err)
		}
		if cfg.shortcut != "Alt+K" || cfg.settingsPath != cfgFile {
			t.Fatalf("got shortcut=%q settingsPath=%q, want Alt+K / %q", cfg.shortcut, cfg.settingsPath, cfgFile)
		}
	})

	t.Run("savePrompt_caps_long_title_and_skips_dangling_symlink", func(t *testing.T) {
		dir := t.TempDir()
		longTitle := strings.Repeat("a", 300)
		saved, err := savePrompt(dir, "", longTitle, "", "", "body")
		if err != nil {
			t.Fatalf("savePrompt(long title) error: %v", err)
		}
		if got := len(filepath.Base(saved)); got > maxSlugLen+len(".md") {
			t.Fatalf("filename too long: %d bytes (%q)", got, filepath.Base(saved))
		}

		// Dangling symlink at candidate path must not be clobbered.
		symTarget := filepath.Join(t.TempDir(), "outside-missing.md")
		dangling := filepath.Join(dir, "dangling-test.md")
		if err := os.Symlink(symTarget, dangling); err != nil {
			t.Skip(err)
		}
		saved2, err := savePrompt(dir, "", "dangling test", "", "", "safe body")
		if err != nil {
			t.Fatalf("savePrompt(dangling collision) error: %v", err)
		}
		if filepath.Base(saved2) != "dangling-test-2.md" {
			t.Fatalf("expected dangling-test-2.md, got %q", filepath.Base(saved2))
		}
		if _, err := os.Stat(symTarget); !os.IsNotExist(err) {
			t.Fatalf("dangling symlink target must not be created: err=%v", err)
		}
	})

	t.Run("substituteSearchTemplate_escapes_fragment_with_PathEscape", func(t *testing.T) {
		if got := resolveSiteURL("https://example.com/docs#%s", "go lang"); got != "https://example.com/docs#go%20lang" {
			t.Fatalf("fragment escape got %q", got)
		}
		if got := resolveSiteURL("https://example.com/p?a=%s#%s", "go lang"); got != "https://example.com/p?a=go+lang#go%20lang" {
			t.Fatalf("query+fragment escape got %q", got)
		}
	})

	t.Run("savePrompt_canonical_paths_and_deletePrompt_unlinks_symlink_only", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "real")
		linkDir := filepath.Join(root, "link")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Skip(err)
		}
		created, err := savePrompt(linkDir, "", "Same Path", "", "", "v1")
		if err != nil {
			t.Fatal(err)
		}
		updated, err := savePrompt(linkDir, created, "Same Path", "", "", "v2")
		if err != nil {
			t.Fatal(err)
		}
		if created != updated {
			t.Fatalf("create/update path mismatch: created=%q updated=%q", created, updated)
		}

		alias := filepath.Join(realDir, "alias.md")
		if err := os.Symlink(created, alias); err != nil {
			t.Fatal(err)
		}
		if err := deletePrompt(linkDir, alias); err != nil {
			t.Fatalf("deletePrompt(alias) error: %v", err)
		}
		if _, err := os.Lstat(alias); !os.IsNotExist(err) {
			t.Fatalf("expected symlink alias to be removed, err=%v", err)
		}
		if _, err := os.Stat(created); err != nil {
			t.Fatalf("symlink target was deleted instead of symlink: %v", err)
		}
	})

	t.Run("jobManager_remove_unlinks_symlink_only_and_protects_index", func(t *testing.T) {
		dir := t.TempDir()
		m := newJobManagerWithDir(dir, nil)
		target := filepath.Join(dir, "001-real.log")
		if err := os.WriteFile(target, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
		sym := filepath.Join(dir, "002-sym.log")
		if err := os.Symlink(target, sym); err != nil {
			t.Skip(err)
		}
		m.removeLogFile(sym)
		if _, err := os.Lstat(sym); !os.IsNotExist(err) {
			t.Fatalf("expected log symlink to be removed, err=%v", err)
		}
		if _, err := os.Stat(target); err != nil {
			t.Fatalf("target log was deleted instead of symlink: %v", err)
		}
		idx := m.indexPath()
		if err := os.WriteFile(idx, []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
		m.removeLogFile(idx)
		if _, err := os.Stat(idx); err != nil {
			t.Fatalf("index.json was removed: %v", err)
		}
		// Hardlink to index.json must also be refused by os.SameFile check.
		hard := filepath.Join(dir, "003-hard.log")
		if err := os.Link(idx, hard); err == nil {
			m.removeLogFile(hard)
			if _, err := os.Stat(hard); err != nil {
				t.Fatalf("hardlink to index.json was removed: %v", err)
			}
		}
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			upper := filepath.Join(dir, "INDEX.JSON")
			m.removeLogFile(upper)
			if _, err := os.Stat(idx); err != nil {
				t.Fatalf("index.json removed via case variant: %v", err)
			}
		}
		// Symlinked index.json itself must also be protected by isIndexPath.
		symDir := t.TempDir()
		realIdx := filepath.Join(symDir, "real-index.json")
		if err := os.WriteFile(realIdx, []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
		symIdx := filepath.Join(symDir, "index.json")
		if err := os.Symlink(realIdx, symIdx); err == nil {
			sm := newJobManagerWithDir(symDir, nil)
			if !sm.isIndexPath(symIdx) {
				t.Fatal("symlinked index.json was not recognized by isIndexPath")
			}
			sm.removeLogFile(symIdx)
			if _, err := os.Lstat(symIdx); err != nil {
				t.Fatalf("symlinked index.json was removed: %v", err)
			}
		}
	})
}

func TestPropSlugifyMatchesSimpleASCIIModel(t *testing.T) {
	f := func(s string) bool {
		got := slugify(s)
		if got == "" || len(got) > maxSlugLen {
			return false
		}
		if strings.HasPrefix(got, "-") || strings.HasSuffix(got, "-") || strings.Contains(got, "--") {
			return false
		}
		for i := range len(got) {
			c := got[i]
			ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-'
			if !ok {
				return false
			}
		}
		return true
	}
	if err := quick.Check(f, &quick.Config{MaxCount: 500}); err != nil {
		t.Fatal(err)
	}
}
