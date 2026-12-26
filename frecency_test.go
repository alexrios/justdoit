package main

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestFrecencyRoundTripAndRanking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	st := newFrecencyStore(path)
	if err := st.load(); err != nil {
		t.Fatalf("load missing state: %v", err)
	}

	// Record snippet:phone twice (recent) and snippet:email once (older).
	if err := st.recordAndSave("snip:email", now.Add(-14*24*time.Hour)); err != nil {
		t.Fatalf("record email: %v", err)
	}
	if err := st.recordAndSave("snip:phone", now.Add(-1*time.Hour)); err != nil {
		t.Fatalf("record phone 1: %v", err)
	}
	if err := st.recordAndSave("snip:phone", now); err != nil {
		t.Fatalf("record phone 2: %v", err)
	}

	// Ensure no leftover .tmp file after atomic rename.
	if matches, err := filepath.Glob(path + ".*.tmp"); err != nil || len(matches) > 0 {
		t.Fatalf("expected no .tmp file, matches=%v err=%v", matches, err)
	}

	// Reload into a fresh store and verify ordering.
	reloaded := newFrecencyStore(path)
	if err := reloaded.load(); err != nil {
		t.Fatalf("reload state: %v", err)
	}
	if got, want := reloaded.score("snip:phone", now), reloaded.score("snip:email", now); got <= want {
		t.Fatalf("expected phone score (%f) > email score (%f)", got, want)
	}

	entries := []entry{
		{Kind: kindSnippet, ID: "snip:unused", Title: "Unused"},
		{Kind: kindSnippet, ID: "snip:email", Title: "Email"},
		{Kind: kindJob, ID: "job:1", Title: "sleep 5"},
		{Kind: kindSnippet, ID: "snip:phone", Title: "Phone"},
	}
	reloaded.sortEntries(entries, now)

	// Jobs stay pinned at top, then phone, email, unused.
	wantOrder := []string{"job:1", "snip:phone", "snip:email", "snip:unused"}
	for i, wantID := range wantOrder {
		if entries[i].ID != wantID {
			t.Fatalf("entries[%d].ID = %q, want %q (full=%+v)", i, entries[i].ID, wantID, entries)
		}
	}
}

func TestFrecencyDecayAndInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newFrecencyStore(path)
	if err := st.load(); err != nil {
		t.Fatalf("expected corrupt file to be ignored cleanly, got %v", err)
	}

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	// Same count: recent item outranks week-old item.
	st.record("cmd:old", now.Add(-7*24*time.Hour))
	st.record("cmd:new", now)
	if st.score("cmd:new", now) <= st.score("cmd:old", now) {
		t.Fatalf("expected recent item to outrank old item with same count")
	}

	// Half-life check: 7 days old should be ~half of fresh score.
	oldScore := st.score("cmd:old", now)
	newScore := st.score("cmd:new", now)
	ratio := oldScore / newScore
	if ratio < 0.49 || ratio > 0.51 {
		t.Fatalf("7-day decay ratio = %f, want ~0.5", ratio)
	}
}

func TestFrecencyConcurrentSaves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	st := newFrecencyStore(path)
	now := time.Now().UTC()

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "snip:a"
			if i%2 == 0 {
				id = "snip:b"
			}
			seq, snap := st.record(id, now)
			if err := st.saveSnapshot(seq, snap); err != nil {
				t.Errorf("saveSnapshot(%d): %v", seq, err)
			}
		}(i)
	}
	wg.Wait()

	reloaded := newFrecencyStore(path)
	if err := reloaded.load(); err != nil {
		t.Fatalf("reload after concurrent saves: %v", err)
	}
	reloaded.mu.Lock()
	total := reloaded.records["snip:a"].Count + reloaded.records["snip:b"].Count
	reloaded.mu.Unlock()
	if total != 12 {
		t.Fatalf("total persisted count = %d, want 12", total)
	}
}
