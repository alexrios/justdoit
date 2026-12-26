package main

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

type scoredEntry struct {
	entry entry
	score int
	index int
}

// hasModePrefix reports whether query begins with a valid jdi mode prefix.
func hasModePrefix(query string) bool {
	eff, _ := resolveModePrefix(modeAll, query)
	return eff != modeAll
}

// resolveModePrefix checks if a query starts with a quick mode prefix when in modeAll.
// Supported: ">" or "p:" for Prompts, ":" or ";" or "s:" for Snippets, "w:" or "@" for Sites,
// "a:" for Apps.
func resolveModePrefix(mode viewMode, query string) (viewMode, string) {
	q := strings.TrimSpace(query)
	if mode != modeAll || q == "" {
		return mode, q
	}
	lower := strings.ToLower(q)
	switch {
	case strings.HasPrefix(q, ">"):
		return modePrompts, strings.TrimSpace(q[1:])
	case strings.HasPrefix(lower, "p:"):
		return modePrompts, strings.TrimSpace(q[2:])
	case strings.HasPrefix(q, ":"), strings.HasPrefix(q, ";"):
		return modeSnippets, strings.TrimSpace(q[1:])
	case strings.HasPrefix(lower, "s:"):
		return modeSnippets, strings.TrimSpace(q[2:])
	case strings.HasPrefix(lower, "w:"):
		return modeSites, strings.TrimSpace(q[2:])
	case strings.HasPrefix(q, "@"):
		return modeSites, strings.TrimSpace(q[1:])
	case strings.HasPrefix(lower, "a:"):
		return modeApps, strings.TrimSpace(q[2:])
	default:
		return mode, q
	}
}

func matchesMode(e entry, mode viewMode) bool {
	switch mode {
	case modeSnippets:
		return e.Kind == kindSnippet
	case modePrompts:
		return e.Kind == kindPrompt
	case modeSites:
		return e.Kind == kindSite
	case modeApps:
		return e.Kind == kindApp
	case modeRun:
		return e.Kind == kindJob || e.Kind == kindRun || e.Kind == kindCommand
	default:
		return true
	}
}

// filterEntries filters and ranks entries by mode and multi-token query.
// Prefix matches rank ahead of word-start, substring, and fuzzy subsequence matches.
func filterEntries(entries []entry, mode viewMode, query string) ([]entry, viewMode) {
	effectiveMode, q := resolveModePrefix(mode, query)
	origTokens := strings.Fields(q)
	tokens := strings.Fields(strings.ToLower(q))

	if len(tokens) == 0 {
		out := make([]entry, 0, len(entries))
		for _, e := range entries {
			if matchesMode(e, effectiveMode) {
				out = append(out, e)
			}
		}
		return out, effectiveMode
	}

	var matches []scoredEntry
	for i, e := range entries {
		if !matchesMode(e, effectiveMode) {
			continue
		}

		// For search-template sites, "<site> <term...>" extracts the trailing words
		// as the query parameter (e.g. "github mygo launcher"), unless the full query
		// directly matches the site's title (e.g. "github search").
		if e.Kind == kindSite && e.IsSearch && len(origTokens) >= 2 {
			fullLower := strings.Join(tokens, " ")
			if !strings.HasPrefix(e.searchTitle, fullLower) && !strings.Contains(e.searchTitle, " "+fullLower) {
				if s, ok := siteTriggerScore(e.searchTitle, tokens[0]); ok {
					matched := e
					matched.SearchQuery = strings.Join(origTokens[1:], " ")
					matches = append(matches, scoredEntry{
						entry: matched,
						score: s + 1500,
						index: i,
					})
					continue
				}
			}
		}

		total := 0
		ok := true
		for _, tok := range tokens {
			s, matched := entryTokenScore(e, tok)
			if !matched {
				ok = false
				break
			}
			total += s
		}
		if ok {
			matches = append(matches, scoredEntry{
				entry: e,
				score: total,
				index: i,
			})
		}
	}

	slices.SortFunc(matches, func(a, b scoredEntry) int {
		if c := cmp.Compare(b.score, a.score); c != 0 {
			return c
		}
		if c := cmp.Compare(a.entry.Kind, b.entry.Kind); c != 0 {
			return c
		}
		return cmp.Compare(a.index, b.index)
	})

	out := make([]entry, len(matches))
	for i, m := range matches {
		out[i] = m.entry
	}
	if effectiveMode == modeRun && q != "" {
		runEntry := entry{
			Kind:   kindRun,
			ID:     "run:" + q,
			Title:  q,
			Detail: "Run shell command (Esc sends to bg)",
			Value:  q,
			Source: "sh -c",
		}
		runEntry.index()
		out = append([]entry{runEntry}, out...)
	}
	return out, effectiveMode
}

func siteTriggerScore(titleLower, trigger string) (int, bool) {
	if titleLower == "" || trigger == "" {
		return 0, false
	}
	if strings.HasPrefix(titleLower, trigger) {
		return 3000 - len(titleLower), true
	}
	if strings.Contains(titleLower, " "+trigger) || strings.Contains(titleLower, "-"+trigger) {
		return 2400 - len(titleLower), true
	}
	return 0, false
}

func entryTokenScore(e entry, tok string) (int, bool) {
	if s, ok := matchScore(e.searchTitle, tok); ok {
		return max(s, 0) + 2000, true
	}
	if s, ok := matchScore(e.searchMeta, tok); ok {
		return max(s, 0) + 800, true
	}
	if e.searchBody != "" {
		if s, ok := bodyMatchScore(e.searchBody, tok); ok {
			return s, true
		}
	}
	return 0, false
}

// bodyMatchScore matches prompt body text without loose fuzzy subsequences,
// avoiding false positives across long multi-line prompts.
func bodyMatchScore(lower, qLower string) (int, bool) {
	if lower == "" || qLower == "" {
		return 0, false
	}
	if strings.Contains(lower, " "+qLower) || strings.Contains(lower, "\n"+qLower) || strings.HasPrefix(lower, qLower) {
		idx := strings.Index(lower, qLower)
		return 1500 - min(idx, 500), true
	}
	if idx := strings.Index(lower, qLower); idx >= 0 {
		return 1000 - min(idx, 500), true
	}
	return 0, false
}

func matchScore(lower, qLower string) (int, bool) {
	if lower == "" || qLower == "" {
		return 0, false
	}
	if strings.HasPrefix(lower, qLower) {
		return 3000 - len(lower), true
	}
	if strings.Contains(lower, " "+qLower) || strings.Contains(lower, "-"+qLower) || strings.Contains(lower, "_"+qLower) {
		return 2400 - len(lower), true
	}
	if idx := strings.Index(lower, qLower); idx >= 0 {
		return 2000 - idx*2 - len(lower), true
	}

	// Fuzzy subsequence match.
	qRunes := []rune(qLower)
	qi := 0
	score := 1000
	prevMatched := false
	var prevRune rune
	for i, r := range lower {
		if r == qRunes[qi] {
			if prevMatched {
				score += 15
			}
			if i == 0 || !unicode.IsLetter(prevRune) {
				score += 5
			}
			prevMatched = true
			qi++
			if qi == len(qRunes) {
				return score - len(lower), true
			}
		} else {
			prevMatched = false
		}
		prevRune = r
	}
	return 0, false
}
