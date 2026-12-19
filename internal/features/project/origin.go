package project

import (
	"context"
	"errors"
	"strings"

	"tenkyu/internal/features/scan"
)

const (
	originPrefixHTTPS = "https://"
	originPrefixHTTP  = "http://"
)

var (
	// ErrOriginNotFound reports a project without a stored origin URL.
	ErrOriginNotFound = errors.New("origin url not found")
	// ErrInvalidOriginURL reports a stored origin URL that fails the re-check before opening (ADR-013).
	ErrInvalidOriginURL = errors.New("invalid origin url")
)

// ValidateOriginURL re-checks a stored origin: http/https, a host, no userinfo, already normalized.
func ValidateOriginURL(raw string) bool {
	if raw == "" || len(raw) > scan.MaxOriginURLLength {
		return false
	}
	rest, ok := strings.CutPrefix(raw, originPrefixHTTPS)
	if !ok {
		rest, ok = strings.CutPrefix(raw, originPrefixHTTP)
	}
	if !ok {
		return false
	}
	authority, _, _ := strings.Cut(rest, "/")
	if authority == "" || strings.ContainsAny(authority, "@?#") {
		return false
	}
	normalized, ok := scan.NormalizeOriginURL(raw)
	return ok && normalized == raw
}

// OriginLabel returns the `host/path` shown for a valid origin URL, or nil.
func OriginLabel(raw *string) *string {
	if raw == nil || !ValidateOriginURL(*raw) {
		return nil
	}
	label := strings.TrimPrefix(strings.TrimPrefix(*raw, originPrefixHTTPS), originPrefixHTTP)
	return &label
}

func validOriginURL(raw *string) *string {
	if raw == nil || !ValidateOriginURL(*raw) {
		return nil
	}
	return cloneStrPtr(raw)
}

// OriginURL returns the stored origin of project id after the re-check; the client never supplies the URL.
func (s *Service) OriginURL(ctx context.Context, id string) (string, error) {
	if s == nil || s.repo == nil {
		return "", errors.New("project service is not initialized")
	}
	if err := ValidateProjectID(id); err != nil {
		return "", err
	}
	rec, found, err := s.repo.GetProject(ctx, id)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrProjectNotFound
	}
	if rec.OriginURL == nil || *rec.OriginURL == "" {
		return "", ErrOriginNotFound
	}
	if !ValidateOriginURL(*rec.OriginURL) {
		return "", ErrInvalidOriginURL
	}
	return *rec.OriginURL, nil
}
