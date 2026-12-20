package main

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

const frecencyHalfLifeHours = 7 * 24 // 7-day exponential decay

type usageRecord struct {
	Count    int       `json:"count"`
	LastUsed time.Time `json:"last_used"`
}

type frecencyState struct {
	Usage map[string]usageRecord `json:"usage"`
}

type frecencyStore struct {
	mu           sync.Mutex
	path         string
	records      map[string]usageRecord
	saveSeq      int64
	saveMu       sync.Mutex
	lastSavedSeq int64
}

func defaultStatePath() string {
	return filepath.Join(defaultConfigDir(), "state.json")
}

func newFrecencyStore(path string) *frecencyStore {
	return &frecencyStore{
		path:    path,
		records: map[string]usageRecord{},
	}
}

func (s *frecencyStore) load() error {
	if s.path == "" {
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var st frecencyState
	if err := json.Unmarshal(raw, &st); err != nil {
		log.Printf("ignoring invalid %s: %v", s.path, err)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = map[string]usageRecord{}
	}
	for id, rec := range st.Usage {
		if id == "" || rec.Count <= 0 {
			continue
		}
		cur, exists := s.records[id]
		if !exists || rec.LastUsed.After(cur.LastUsed) || rec.Count > cur.Count {
			s.records[id] = rec
		}
	}
	return nil
}

func (s *frecencyStore) record(id string, now time.Time) (int64, map[string]usageRecord) {
	if id == "" {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = map[string]usageRecord{}
	}
	rec := s.records[id]
	rec.Count++
	rec.LastUsed = now.UTC()
	s.records[id] = rec
	s.saveSeq++
	if s.path == "" {
		return s.saveSeq, nil
	}
	return s.saveSeq, maps.Clone(s.records)
}

func (s *frecencyStore) saveSnapshot(seq int64, snap map[string]usageRecord) error {
	if s.path == "" {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if seq <= s.lastSavedSeq {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	if snap == nil {
		snap = map[string]usageRecord{}
	}
	data, err := json.Marshal(frecencyState{Usage: snap}, jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	s.lastSavedSeq = seq
	return nil
}

func (s *frecencyStore) recordAndSave(id string, now time.Time) error {
	seq, snap := s.record(id, now)
	return s.saveSnapshot(seq, snap)
}

func frecencyScore(rec usageRecord, now time.Time) float64 {
	if rec.Count <= 0 {
		return 0
	}
	ageHours := max(now.Sub(rec.LastUsed).Hours(), 0)
	decay := math.Exp(-ageHours * math.Ln2 / frecencyHalfLifeHours)
	return float64(rec.Count) * decay
}

func (s *frecencyStore) score(id string, now time.Time) float64 {
	if id == "" {
		return 0
	}
	s.mu.Lock()
	rec := s.records[id]
	s.mu.Unlock()
	return frecencyScore(rec, now)
}

// sortEntries stably floats frequently and recently used non-job entries ahead
// while keeping background/history job rows pinned at the top.
func (s *frecencyStore) sortEntries(entries []entry, now time.Time) {
	if len(entries) < 2 {
		return
	}
	s.mu.Lock()
	if len(s.records) == 0 {
		s.mu.Unlock()
		return
	}
	scores := make(map[string]float64, len(s.records))
	for id, rec := range s.records {
		if sc := frecencyScore(rec, now); sc > 0 {
			scores[id] = sc
		}
	}
	s.mu.Unlock()
	if len(scores) == 0 {
		return
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		aJob := a.Kind == kindJob
		bJob := b.Kind == kindJob
		if aJob != bJob {
			if aJob {
				return -1
			}
			return 1
		}
		if aJob {
			return 0
		}
		return cmp.Compare(scores[b.ID], scores[a.ID])
	})
}
