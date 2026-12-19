package search

import (
	"context"
	"errors"

	"tenkyu/internal/features/scan"
)

const (
	// MinQueryRunes is the minimum trimmed Unicode code point count for search queries.
	MinQueryRunes = 2
	// MaxQueryRunes is the maximum trimmed Unicode code point count for search queries.
	MaxQueryRunes = 128
	// ShortQueryMaxRunes is the maximum rune count handled with instr instead of trigram.
	ShortQueryMaxRunes = 2
	// MaxSearchResults caps the number of returned documents per query.
	MaxSearchResults = 50
)

// SearchMode identifies which SQLite lookup strategy executes a query.
type SearchMode string

const (
	SearchModeInstr   SearchMode = "instr"
	SearchModeTrigram SearchMode = "trigram"
)

// QueryErrorReason classifies invalid search query lengths.
type QueryErrorReason string

const (
	QueryErrorTooShort QueryErrorReason = "query_too_short"
	QueryErrorTooLong  QueryErrorReason = "query_too_long"
)

// ErrInvalidQuery reports a search query outside the 2..128 Unicode code point range.
var ErrInvalidQuery = errors.New("invalid search query")

// QueryError reports an input validation failure without echoing the raw query text.
type QueryError struct {
	Reason QueryErrorReason
}

// Error returns a generic validation message without including query text.
func (e *QueryError) Error() string {
	if e == nil {
		return ErrInvalidQuery.Error()
	}
	switch e.Reason {
	case QueryErrorTooShort:
		return "search query must be at least 2 characters"
	case QueryErrorTooLong:
		return "search query must be at most 128 characters"
	default:
		return ErrInvalidQuery.Error()
	}
}

// Unwrap returns ErrInvalidQuery.
func (e *QueryError) Unwrap() error {
	return ErrInvalidQuery
}

// PreparedQuery holds a validated literal needle and its SQLite lookup plan.
type PreparedQuery struct {
	Mode      SearchMode
	Needle    string
	FTSPhrase string
	RuneCount int
}

// SearchResult represents one matched document with plain-text excerpt and 1-based match line.
type SearchResult struct {
	DocumentID    int64            `json:"document_id"`
	ProjectID     string           `json:"project_id"`
	ProjectName   string           `json:"project_name"`
	RelativePath  string           `json:"relative_path"`
	Environment   scan.Environment `json:"environment"`
	RootScanState scan.ScanState   `json:"root_scan_state"`
	Excerpt       string           `json:"excerpt"`
	MatchLine     int              `json:"match_line"`
}

// SearchResponse is returned to the UI by SearchService.Search.
type SearchResponse struct {
	Results []SearchResult `json:"results"`
}

// DocumentCandidate holds a matched row returned by the search repository.
type DocumentCandidate struct {
	DocumentID    int64
	ProjectID     string
	ProjectName   string
	RelativePath  string
	Environment   scan.Environment
	RootScanState scan.ScanState
	Body          string
}

// SearchLogEvent records safe search telemetry without query or document body text.
type SearchLogEvent struct {
	Mode           SearchMode
	QueryRuneCount int
	ResultCount    int
	ErrorCode      string
}

// EventLogger receives safe search telemetry events.
type EventLogger func(SearchLogEvent)

// Repository queries indexed documents matching a literal substring.
type Repository interface {
	SearchByInstr(ctx context.Context, needle string, limit int) ([]DocumentCandidate, error)
	SearchByTrigram(ctx context.Context, ftsPhrase string, literalNeedle string, limit int) ([]DocumentCandidate, error)
}
