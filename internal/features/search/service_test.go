package search

import (
	"context"
	"errors"
	"strings"
	"testing"

	"tenkyu/internal/features/scan"
)

type mockSearchRepo struct {
	instrCandidates   []DocumentCandidate
	trigramCandidates []DocumentCandidate
	instrErr          error
	trigramErr        error
	instrCalls        int
	trigramCalls      int
	lastNeedle        string
	lastFTSPhrase     string
	lastLimit         int
}

func (m *mockSearchRepo) SearchByInstr(_ context.Context, needle string, limit int) ([]DocumentCandidate, error) {
	m.instrCalls++
	m.lastNeedle = needle
	m.lastLimit = limit
	if m.instrErr != nil {
		return nil, m.instrErr
	}
	return m.instrCandidates, nil
}

func (m *mockSearchRepo) SearchByTrigram(_ context.Context, ftsPhrase string, literalNeedle string, limit int) ([]DocumentCandidate, error) {
	m.trigramCalls++
	m.lastFTSPhrase = ftsPhrase
	m.lastNeedle = literalNeedle
	m.lastLimit = limit
	if m.trigramErr != nil {
		return nil, m.trigramErr
	}
	return m.trigramCandidates, nil
}

func TestSEARCH01PrepareQueryBoundariesAndQuotes(t *testing.T) {
	tests := []struct {
		name      string
		raw       string
		wantMode  SearchMode
		wantQuery string
		wantFTS   string
		wantRunes int
		wantErr   QueryErrorReason
	}{
		{name: "empty", raw: "", wantErr: QueryErrorTooShort},
		{name: "spaces only", raw: "  \t\u3000  ", wantErr: QueryErrorTooShort},
		{name: "1 ascii", raw: "z", wantErr: QueryErrorTooShort},
		{name: "1 japanese", raw: "進", wantErr: QueryErrorTooShort},
		{name: "1 emoji 4-byte rune", raw: "🚀", wantErr: QueryErrorTooShort},
		{name: "1 char with surrounding spaces", raw: "  進  ", wantErr: QueryErrorTooShort},
		{name: "2 ascii", raw: "ab", wantMode: SearchModeInstr, wantQuery: "ab", wantRunes: 2},
		{name: "2 japanese trimmed", raw: "  進捗 \n", wantMode: SearchModeInstr, wantQuery: "進捗", wantRunes: 2},
		{name: "2 quotes", raw: `""`, wantMode: SearchModeInstr, wantQuery: `""`, wantRunes: 2},
		{name: "2 emojis", raw: "🚀🎉", wantMode: SearchModeInstr, wantQuery: "🚀🎉", wantRunes: 2},
		{name: "3 ascii", raw: "AbC", wantMode: SearchModeTrigram, wantQuery: "AbC", wantFTS: `"AbC"`, wantRunes: 3},
		{name: "3 japanese", raw: "進捗表", wantMode: SearchModeTrigram, wantQuery: "進捗表", wantFTS: `"進捗表"`, wantRunes: 3},
		{name: "quotes escaped for FTS5", raw: `a"b"c`, wantMode: SearchModeTrigram, wantQuery: `a"b"c`, wantFTS: `"a""b""c"`, wantRunes: 5},
		{name: "three double quotes", raw: `"""`, wantMode: SearchModeTrigram, wantQuery: `"""`, wantFTS: `""""""""`, wantRunes: 3},
		{name: "128 japanese runes with outer spaces", raw: " " + strings.Repeat("あ", 128) + " ", wantMode: SearchModeTrigram, wantQuery: strings.Repeat("あ", 128), wantFTS: `"` + strings.Repeat("あ", 128) + `"`, wantRunes: 128},
		{name: "129 ascii runes", raw: strings.Repeat("x", 129), wantErr: QueryErrorTooLong},
		{name: "129 japanese runes", raw: strings.Repeat("あ", 129), wantErr: QueryErrorTooLong},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PrepareQuery(tc.raw)
			if tc.wantErr != "" {
				var qErr *QueryError
				if !errors.As(err, &qErr) {
					t.Fatalf("expected *QueryError, got %v", err)
				}
				if !errors.Is(err, ErrInvalidQuery) {
					t.Fatalf("expected ErrInvalidQuery unwrap, got %v", err)
				}
				if qErr.Reason != tc.wantErr {
					t.Fatalf("Reason = %q, want %q", qErr.Reason, tc.wantErr)
				}
				if strings.TrimSpace(tc.raw) != "" && strings.Contains(err.Error(), strings.TrimSpace(tc.raw)) {
					t.Fatalf("error leaked raw query text: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Mode != tc.wantMode || got.Needle != tc.wantQuery || got.FTSPhrase != tc.wantFTS || got.RuneCount != tc.wantRunes {
				t.Fatalf("got %+v, want mode=%q needle=%q fts=%q runes=%d", got, tc.wantMode, tc.wantQuery, tc.wantFTS, tc.wantRunes)
			}
		})
	}
}

func TestSEARCH01FindFirstMatchCaseAndLine(t *testing.T) {
	t.Run("case sensitive matching", func(t *testing.T) {
		body := "lowercase abc\nUPPERCASE ABC\nTarget AbC here\n"
		if _, _, ok := FindFirstMatch(body, "aBc"); ok {
			t.Fatal("expected case-sensitive mismatch for aBc")
		}
		excerpt, line, ok := FindFirstMatch(body, "AbC")
		if !ok {
			t.Fatal("expected case-sensitive match for AbC")
		}
		if line != 3 {
			t.Fatalf("line = %d, want 3", line)
		}
		if !strings.Contains(excerpt, "Target AbC here") {
			t.Fatalf("excerpt = %q, want Target AbC here", excerpt)
		}
	})

	t.Run("first occurrence line across LF and CRLF", func(t *testing.T) {
		body := "# Title\r\n\r\n<!-- hidden 進捗表 -->\r\n開発進捗表の1回目\r\n開発進捗表の2回目\r\n"
		excerpt, line, ok := FindFirstMatch(body, "進捗表")
		if !ok {
			t.Fatal("expected match")
		}
		if line != 3 {
			t.Fatalf("line = %d, want 3 (first match)", line)
		}
		if strings.Contains(excerpt, "<mark>") || strings.Contains(excerpt, "\n") || strings.Contains(excerpt, "\r") {
			t.Fatalf("excerpt must be single-line plain text, got %q", excerpt)
		}
	})

	t.Run("long japanese body excerpt stays valid UTF-8", func(t *testing.T) {
		prefix := strings.Repeat("あ", 60)
		suffix := strings.Repeat("い", 100)
		body := prefix + "開発進捗表" + suffix
		excerpt, line, ok := FindFirstMatch(body, "進捗")
		if !ok {
			t.Fatal("expected match")
		}
		if line != 1 {
			t.Fatalf("line = %d, want 1", line)
		}
		if !strings.HasPrefix(excerpt, "...") || !strings.HasSuffix(excerpt, "...") {
			t.Fatalf("expected ellipsis around truncated excerpt, got %q", excerpt)
		}
		if !strings.Contains(excerpt, "開発進捗表") {
			t.Fatalf("excerpt missing matched text: %q", excerpt)
		}
	})
}

func TestSEARCH01ServiceDispatchSortingAndCap(t *testing.T) {
	ctx := context.Background()
	repo := &mockSearchRepo{
		instrCandidates: []DocumentCandidate{
			{DocumentID: 20, ProjectID: "p2", ProjectName: "beta", RelativePath: "b.md", Environment: scan.EnvironmentWindows, RootScanState: scan.ScanStateReady, Body: "line1\n進捗"},
			{DocumentID: 10, ProjectID: "p1", ProjectName: "alpha", RelativePath: "z.md", Environment: scan.EnvironmentWindows, RootScanState: scan.ScanStateReady, Body: "進捗"},
			{DocumentID: 5, ProjectID: "p1", ProjectName: "alpha", RelativePath: "a.md", Environment: scan.EnvironmentWindows, RootScanState: scan.ScanStateReady, Body: "no match"},
			{DocumentID: 3, ProjectID: "p1", ProjectName: "alpha", RelativePath: "a.md", Environment: scan.EnvironmentWindows, RootScanState: scan.ScanStateReady, Body: "first\nsecond 進捗"},
		},
	}

	var events []SearchLogEvent
	svc := NewService(repo, ServiceOptions{
		Logger: func(ev SearchLogEvent) {
			events = append(events, ev)
		},
	})

	resp, err := svc.Search(ctx, " 進捗 ")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if repo.instrCalls != 1 || repo.trigramCalls != 0 {
		t.Fatalf("calls instr=%d trigram=%d, want 1/0", repo.instrCalls, repo.trigramCalls)
	}
	if repo.lastNeedle != "進捗" || repo.lastLimit != MaxSearchResults {
		t.Fatalf("needle=%q limit=%d", repo.lastNeedle, repo.lastLimit)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(resp.Results))
	}
	if resp.Results[0].DocumentID != 3 || resp.Results[1].DocumentID != 10 || resp.Results[2].DocumentID != 20 {
		t.Fatalf("unexpected order: %+v", resp.Results)
	}
	if resp.Results[0].MatchLine != 2 {
		t.Fatalf("first MatchLine = %d, want 2", resp.Results[0].MatchLine)
	}
	if len(events) != 1 || events[0].Mode != SearchModeInstr || events[0].QueryRuneCount != 2 || events[0].ResultCount != 3 {
		t.Fatalf("unexpected log events: %+v", events)
	}
}
