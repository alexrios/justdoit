package main

import (
	"testing"
)

func testEntries() []entry {
	raw := []entry{
		{Kind: kindSnippet, ID: "s1", Title: "Phone", Detail: "+1 555-0199", Value: "+1 555-0199"},
		{Kind: kindSnippet, ID: "s2", Title: "Zip", Detail: "94107", Value: "94107"},
		{Kind: kindPrompt, ID: "p1", Title: "Code Review", Detail: "Review diff concisely", Value: "Review this diff", Tags: []string{"code", "review"}},
		{Kind: kindPrompt, ID: "p2", Title: "Executive Summary", Detail: "3 concise bullets", Value: "Summarize in 3 bullets", Tags: []string{"writing"}},
		{Kind: kindSite, ID: "w1", Title: "GitHub", Detail: "Code hosting and PRs", Value: "https://github.com"},
		{Kind: kindApp, ID: "a1", Title: "Firefox", Detail: "firefox", Value: "Firefox"},
	}
	for i := range raw {
		raw[i].index()
	}
	return raw
}

func TestFilterEntriesRankingAndModes(t *testing.T) {
	entries := testEntries()

	got, mode := filterEntries(entries, modeAll, "pho")
	if mode != modeAll {
		t.Fatalf("mode = %v, want modeAll", mode)
	}
	if len(got) != 1 || got[0].ID != "s1" {
		t.Fatalf("expected Phone snippet, got %+v", got)
	}

	// Inline prefix ">" switches to prompts.
	got, mode = filterEntries(entries, modeAll, ">review")
	if mode != modePrompts {
		t.Fatalf("mode = %v, want modePrompts", mode)
	}
	if len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("expected Code Review prompt, got %+v", got)
	}

	// Inline prefix ":" switches to snippets.
	got, mode = filterEntries(entries, modeAll, ":")
	if mode != modeSnippets {
		t.Fatalf("mode = %v, want modeSnippets", mode)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 snippets, got %d", len(got))
	}

	// Inline prefix "w:" switches to sites and matches description.
	got, mode = filterEntries(entries, modeAll, "w:hosting")
	if mode != modeSites {
		t.Fatalf("mode = %v, want modeSites", mode)
	}
	if len(got) != 1 || got[0].ID != "w1" {
		t.Fatalf("expected GitHub site, got %+v", got)
	}

	// Inline prefix "a:" switches to apps.
	got, mode = filterEntries(entries, modeAll, "a:fire")
	if mode != modeApps {
		t.Fatalf("mode = %v, want modeApps", mode)
	}
	if len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("expected Firefox app, got %+v", got)
	}
}

func TestFilterEntriesMultiToken(t *testing.T) {
	entries := testEntries()
	got, _ := filterEntries(entries, modeAll, "code diff")
	if len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("expected Code Review match for multi-token query, got %+v", got)
	}
}

func TestPromptBodySearchAndTitlePriority(t *testing.T) {
	pBodyOnly := entry{
		Kind:   kindPrompt,
		ID:     "p-body",
		Title:  "Generic Helper",
		Detail: "Helper template",
		Value:  "Audit this kubernetes manifest for security issues.",
	}
	pTitleMatch := entry{
		Kind:   kindPrompt,
		ID:     "p-title",
		Title:  "Kubernetes Review",
		Detail: "Cluster checklist",
		Value:  "Check resource limits and probes.",
	}
	pBodyOnly.index()
	pTitleMatch.index()

	entries := []entry{pBodyOnly, pTitleMatch}

	// Query matching only in body finds the prompt.
	got, _ := filterEntries(entries, modePrompts, "manifest")
	if len(got) != 1 || got[0].ID != "p-body" {
		t.Fatalf("expected body-only prompt match, got %+v", got)
	}

	// Query matching title ranks ahead of body-only match.
	got, _ = filterEntries(entries, modePrompts, "kubernetes")
	if len(got) != 2 || got[0].ID != "p-title" || got[1].ID != "p-body" {
		t.Fatalf("expected title match before body match, got %+v", got)
	}

	// Loose fuzzy letters scattered across body should not falsely match.
	got, _ = filterEntries(entries, modePrompts, "axyz")
	if len(got) != 0 {
		t.Fatalf("expected no fuzzy false positive in body, got %+v", got)
	}
}
