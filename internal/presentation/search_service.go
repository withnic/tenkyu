package presentation

import (
	"context"

	"tenkyu/internal/features/search"
)

// SearchService exposes full-text search IPC methods to Wails.
type SearchService struct {
	service *search.Service
}

// NewSearchService creates a SearchService backed by service.
func NewSearchService(service *search.Service) *SearchService {
	return &SearchService{service: service}
}

// Search validates query and returns up to 50 matching documents with excerpts and match lines.
func (s *SearchService) Search(ctx context.Context, query string) (search.SearchResponse, error) {
	if s == nil || s.service == nil {
		return search.SearchResponse{}, &IPCError{
			Code:    IPCErrorIOError,
			Message: "search service is not initialized",
		}
	}
	res, err := s.service.Search(ctx, query)
	if err != nil {
		return search.SearchResponse{}, mapSearchError(err)
	}
	return res, nil
}
