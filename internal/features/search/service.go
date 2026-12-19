package search

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	excerptContextBeforeRunes = 40
	excerptContextAfterRunes  = 80
	excerptEllipsis           = "..."
)

// ServiceOptions configures dependencies for the search Core service.
type ServiceOptions struct {
	Logger EventLogger
}

// Service implements query validation, strategy selection, and excerpt building.
type Service struct {
	repo   Repository
	logger EventLogger
}

// NewService constructs a search Service backed by repo.
func NewService(repo Repository, opts ServiceOptions) *Service {
	return &Service{
		repo:   repo,
		logger: opts.Logger,
	}
}

// PrepareQuery trims whitespace, validates rune length, and selects instr or trigram mode.
func PrepareQuery(raw string) (PreparedQuery, error) {
	trimmed := strings.TrimSpace(raw)
	runeCount := utf8.RuneCountInString(trimmed)
	if runeCount < MinQueryRunes {
		return PreparedQuery{RuneCount: runeCount}, &QueryError{Reason: QueryErrorTooShort}
	}
	if runeCount > MaxQueryRunes {
		return PreparedQuery{RuneCount: runeCount}, &QueryError{Reason: QueryErrorTooLong}
	}
	if runeCount <= ShortQueryMaxRunes {
		return PreparedQuery{
			Mode:      SearchModeInstr,
			Needle:    trimmed,
			RuneCount: runeCount,
		}, nil
	}
	return PreparedQuery{
		Mode:      SearchModeTrigram,
		Needle:    trimmed,
		FTSPhrase: BuildFTS5Phrase(trimmed),
		RuneCount: runeCount,
	}, nil
}

// BuildFTS5Phrase wraps a literal string in escaped double quotes for FTS5 MATCH.
func BuildFTS5Phrase(literal string) string {
	return `"` + strings.ReplaceAll(literal, `"`, `""`) + `"`
}

// FindFirstMatch locates the first case-sensitive match in body and returns a plain-text excerpt and 1-based line.
func FindFirstMatch(body, needle string) (string, int, bool) {
	if needle == "" {
		return "", 0, false
	}
	idx := strings.Index(body, needle)
	if idx < 0 {
		return "", 0, false
	}
	matchLine := 1 + strings.Count(body[:idx], "\n")
	excerpt := buildPlainExcerpt(body, idx, idx+len(needle))
	return excerpt, matchLine, true
}

func buildPlainExcerpt(body string, matchStart, matchEnd int) string {
	startByte := stepBackRunes(body, matchStart, excerptContextBeforeRunes)
	endByte := stepForwardRunes(body, matchEnd, excerptContextAfterRunes)

	slice := body[startByte:endByte]
	slice = strings.ReplaceAll(slice, "\r\n", " ")
	slice = strings.ReplaceAll(slice, "\r", " ")
	slice = strings.ReplaceAll(slice, "\n", " ")
	slice = strings.ReplaceAll(slice, "\t", " ")
	slice = strings.TrimSpace(slice)

	var b strings.Builder
	if startByte > 0 {
		b.WriteString(excerptEllipsis)
	}
	b.WriteString(slice)
	if endByte < len(body) {
		b.WriteString(excerptEllipsis)
	}
	return b.String()
}

func stepBackRunes(s string, pos, maxRunes int) int {
	for count := 0; pos > 0 && count < maxRunes; count++ {
		_, size := utf8.DecodeLastRuneInString(s[:pos])
		if size <= 0 {
			break
		}
		pos -= size
	}
	return pos
}

func stepForwardRunes(s string, pos, maxRunes int) int {
	for count := 0; pos < len(s) && count < maxRunes; count++ {
		_, size := utf8.DecodeRuneInString(s[pos:])
		if size <= 0 {
			break
		}
		pos += size
	}
	return pos
}

// Search validates rawQuery, runs literal substring lookup, and returns up to 50 sorted documents.
func (s *Service) Search(ctx context.Context, rawQuery string) (SearchResponse, error) {
	if s == nil || s.repo == nil {
		return SearchResponse{}, errors.New("search service is not initialized")
	}
	prepared, err := PrepareQuery(rawQuery)
	if err != nil {
		s.emitLog(SearchLogEvent{
			QueryRuneCount: prepared.RuneCount,
			ErrorCode:      "invalid_input",
		})
		return SearchResponse{}, err
	}

	var candidates []DocumentCandidate
	switch prepared.Mode {
	case SearchModeInstr:
		candidates, err = s.repo.SearchByInstr(ctx, prepared.Needle, MaxSearchResults)
	case SearchModeTrigram:
		candidates, err = s.repo.SearchByTrigram(ctx, prepared.FTSPhrase, prepared.Needle, MaxSearchResults)
	}
	if err != nil {
		s.emitLog(SearchLogEvent{
			Mode:           prepared.Mode,
			QueryRuneCount: prepared.RuneCount,
			ErrorCode:      "io_error",
		})
		return SearchResponse{}, errors.New("search query execution failed")
	}

	results := make([]SearchResult, 0, len(candidates))
	for _, cand := range candidates {
		excerpt, matchLine, ok := FindFirstMatch(cand.Body, prepared.Needle)
		if !ok {
			continue
		}
		results = append(results, SearchResult{
			DocumentID:    cand.DocumentID,
			ProjectID:     cand.ProjectID,
			ProjectName:   cand.ProjectName,
			RelativePath:  cand.RelativePath,
			Environment:   cand.Environment,
			RootScanState: cand.RootScanState,
			Excerpt:       excerpt,
			MatchLine:     matchLine,
		})
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].ProjectName != results[j].ProjectName {
			return results[i].ProjectName < results[j].ProjectName
		}
		if results[i].RelativePath != results[j].RelativePath {
			return results[i].RelativePath < results[j].RelativePath
		}
		return results[i].DocumentID < results[j].DocumentID
	})
	if len(results) > MaxSearchResults {
		results = results[:MaxSearchResults]
	}

	s.emitLog(SearchLogEvent{
		Mode:           prepared.Mode,
		QueryRuneCount: prepared.RuneCount,
		ResultCount:    len(results),
	})
	return SearchResponse{Results: results}, nil
}

func (s *Service) emitLog(ev SearchLogEvent) {
	if s.logger != nil {
		s.logger(ev)
	}
}
