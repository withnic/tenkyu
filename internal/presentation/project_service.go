package presentation

import (
	"context"

	"tenkyu/internal/features/project"
	"tenkyu/internal/features/task"
)

// URLOpener opens a checked origin URL in the default browser (ADR-013).
type URLOpener interface {
	OpenURL(url string) error
}

// URLOpenerFunc adapts a function to URLOpener.
type URLOpenerFunc func(url string) error

// OpenURL calls f with url.
func (f URLOpenerFunc) OpenURL(url string) error { return f(url) }

// ProjectService exposes project listing, detail, task toggle, and origin IPC methods to Wails.
type ProjectService struct {
	service *project.Service
	tasks   *task.Service
	opener  URLOpener
}

// NewProjectService creates a ProjectService backed by service without task updates.
func NewProjectService(service *project.Service) *ProjectService {
	return &ProjectService{service: service}
}

// NewProjectServiceWithTasks creates a ProjectService that also serves ToggleTask through tasks.
func NewProjectServiceWithTasks(service *project.Service, tasks *task.Service) *ProjectService {
	return &ProjectService{service: service, tasks: tasks}
}

// NewProjectServiceWithOpener creates a ProjectService that also serves OpenOrigin through opener.
func NewProjectServiceWithOpener(service *project.Service, tasks *task.Service, opener URLOpener) *ProjectService {
	return &ProjectService{service: service, tasks: tasks, opener: opener}
}

// ListProjects returns all indexed roots and summarized projects.
func (s *ProjectService) ListProjects(ctx context.Context) (project.ProjectList, error) {
	if s == nil || s.service == nil {
		return project.ProjectList{}, &IPCError{
			Code:    IPCErrorIOError,
			Message: "project service is not initialized",
		}
	}
	res, err := s.service.ListProjects(ctx)
	if err != nil {
		return project.ProjectList{}, mapProjectError(err)
	}
	return res, nil
}

// GetProjectDetail returns the summary and the named worktree's documents; "" means the representative.
func (s *ProjectService) GetProjectDetail(ctx context.Context, id string, worktree string) (project.ProjectDetail, error) {
	if s == nil || s.service == nil {
		return project.ProjectDetail{}, &IPCError{
			Code:    IPCErrorIOError,
			Message: "project service is not initialized",
		}
	}
	res, err := s.service.GetProjectDetail(ctx, id, worktree)
	if err != nil {
		return project.ProjectDetail{}, mapProjectError(err)
	}
	return res, nil
}

// ToggleTask updates one indexed checkbox; the request carries no path or body from the client.
func (s *ProjectService) ToggleTask(ctx context.Context, request task.ToggleRequest) (task.ToggleResult, error) {
	if s == nil || s.tasks == nil {
		return task.ToggleResult{}, &IPCError{
			Code:    IPCErrorIOError,
			Message: "task service is not initialized",
		}
	}
	res, err := s.tasks.ToggleTask(ctx, request)
	if err != nil {
		return task.ToggleResult{}, mapTaskError(err)
	}
	return res, nil
}

// OpenOrigin opens the project's stored origin URL; the client sends only the project ID (ADR-013).
func (s *ProjectService) OpenOrigin(ctx context.Context, projectID string) error {
	if s == nil || s.service == nil || s.opener == nil {
		return &IPCError{Code: IPCErrorIOError, Message: "origin opener is not initialized"}
	}
	url, err := s.service.OriginURL(ctx, projectID)
	if err != nil {
		return mapProjectError(err)
	}
	if err := s.opener.OpenURL(url); err != nil {
		return &IPCError{Code: IPCErrorIOError, Message: "failed to open origin in the browser"}
	}
	return nil
}

// GetImage returns an indexed image as a data: URL or a reason code; the client sends only the ID (ADR-014).
func (s *ProjectService) GetImage(ctx context.Context, imageID int64) (project.ImageData, error) {
	if s == nil || s.service == nil {
		return project.ImageData{}, &IPCError{Code: IPCErrorIOError, Message: "project service is not initialized"}
	}
	res, err := s.service.GetImage(ctx, imageID)
	if err != nil {
		return project.ImageData{}, &IPCError{Code: IPCErrorIOError, Message: "failed to load image"}
	}
	return res, nil
}
