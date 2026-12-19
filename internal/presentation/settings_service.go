package presentation

import (
	"context"
	"errors"
	"strings"

	"tenkyu/internal/features/scan"
)

// RootSettingsStore loads merged root settings and edits config.jsonc roots.
type RootSettingsStore interface {
	Load() scan.RootSettings
	AddRoot(revision, raw string) (scan.RootSettings, error)
	RemoveRoot(revision, raw string) (scan.RootSettings, error)
}

// FolderPicker opens a native folder dialog. Cancellation returns "" and nil.
type FolderPicker interface {
	PickFolder(ctx context.Context) (string, error)
}

// ConfigErrorDTO explains why config.jsonc cannot be edited.
type ConfigErrorDTO struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

// RootSettingEntryDTO is one row of the settings screen root list.
type RootSettingEntryDTO struct {
	Source      scan.RootSource  `json:"source"`
	Environment scan.Environment `json:"environment"`
	Path        string           `json:"path"`
	Scanned     bool             `json:"scanned"`
	CoveredBy   string           `json:"covered_by"`
}

// HayateExclusionDTO is one hayate entry that was not used. Number is 1-based.
type HayateExclusionDTO struct {
	Number int                        `json:"number"`
	Reason scan.HayateExclusionReason `json:"reason"`
	Detail string                     `json:"detail"`
}

// HayateSettingsDTO reports how the hayate settings file was read.
type HayateSettingsDTO struct {
	Path     string               `json:"path"`
	State    scan.HayateState     `json:"state"`
	Error    string               `json:"error"`
	Excluded []HayateExclusionDTO `json:"excluded"`
}

// RootSettingsDTO is the settings screen snapshot.
type RootSettingsDTO struct {
	ConfigPath  string                `json:"config_path"`
	ConfigError *ConfigErrorDTO       `json:"config_error"`
	Revision    string                `json:"revision"`
	Roots       []RootSettingEntryDTO `json:"roots"`
	Hayate      HayateSettingsDTO     `json:"hayate"`
}

// RootEditResult reports a saved edit and the rescan it started or joined.
// ScanError is set when the save succeeded but the rescan failed.
type RootEditResult struct {
	Settings  RootSettingsDTO    `json:"settings"`
	Scan      *TriggerScanResult `json:"scan"`
	ScanError *IPCError          `json:"scan_error"`
}

// SettingsService exposes root settings IPC methods to Wails.
type SettingsService struct {
	store   RootSettingsStore
	trigger ScanTrigger
	picker  FolderPicker
}

// NewSettingsService creates a SettingsService.
func NewSettingsService(store RootSettingsStore, trigger ScanTrigger, picker FolderPicker) *SettingsService {
	return &SettingsService{store: store, trigger: trigger, picker: picker}
}

func notInitialized(what string) error {
	return &IPCError{Code: IPCErrorIOError, Message: what + " is not initialized"}
}

// GetRootSettings returns the merged root list, hayate state and config revision.
func (s *SettingsService) GetRootSettings() (RootSettingsDTO, error) {
	if s == nil || s.store == nil {
		return RootSettingsDTO{}, notInitialized("settings store")
	}
	return toRootSettingsDTO(s.store.Load()), nil
}

// AddRoot appends path to config.jsonc roots and rescans on success.
func (s *SettingsService) AddRoot(ctx context.Context, path, revision string) (RootEditResult, error) {
	return s.edit(ctx, path, func(store RootSettingsStore, raw string) (scan.RootSettings, error) {
		return store.AddRoot(revision, raw)
	})
}

// RemoveRoot removes path from config.jsonc roots and rescans on success.
func (s *SettingsService) RemoveRoot(ctx context.Context, path, revision string) (RootEditResult, error) {
	return s.edit(ctx, path, func(store RootSettingsStore, raw string) (scan.RootSettings, error) {
		return store.RemoveRoot(revision, raw)
	})
}

// PickFolder opens the native folder dialog; cancellation returns "".
func (s *SettingsService) PickFolder(ctx context.Context) (string, error) {
	if s == nil || s.picker == nil {
		return "", notInitialized("folder dialog")
	}
	path, err := s.picker.PickFolder(ctx)
	if err != nil {
		return "", &IPCError{Code: IPCErrorIOError, Message: "folder dialog failed"}
	}
	return path, nil
}

func (s *SettingsService) edit(
	ctx context.Context,
	path string,
	apply func(RootSettingsStore, string) (scan.RootSettings, error),
) (RootEditResult, error) {
	if s == nil || s.store == nil {
		return RootEditResult{}, notInitialized("settings store")
	}
	if strings.TrimSpace(path) == "" {
		return RootEditResult{}, &IPCError{
			Code:       IPCErrorInvalidInput,
			ReasonCode: string(scan.RootEditReasonInvalidPath),
			Message:    "path is empty",
		}
	}
	settings, err := apply(s.store, path)
	if err != nil {
		return RootEditResult{}, mapSettingsError(err)
	}
	result := RootEditResult{Settings: toRootSettingsDTO(settings)}
	if s.trigger == nil {
		result.ScanError = &IPCError{Code: IPCErrorIOError, Message: "scan service is not initialized"}
		return result, nil
	}
	scanned, err := s.trigger.TriggerScan(ctx)
	if err != nil {
		var ipcErr *IPCError
		if errors.As(mapScanError(err), &ipcErr) {
			result.ScanError = ipcErr
		}
		return result, nil
	}
	dto := toTriggerScanResult(scanned)
	result.Scan = &dto
	return result, nil
}

func mapSettingsError(err error) error {
	var editErr *scan.RootEditError
	if errors.As(err, &editErr) {
		code := IPCErrorIOError
		switch editErr.Kind {
		case scan.RootEditInvalidInput:
			code = IPCErrorInvalidInput
		case scan.RootEditNotFound:
			code = IPCErrorNotFound
		case scan.RootEditConflict:
			code = IPCErrorConflict
		}
		detail := editErr.OtherPath
		if detail == "" {
			detail = editErr.Path
		}
		return &IPCError{Code: code, ReasonCode: string(editErr.Reason), Message: editErr.Error(), Detail: detail}
	}
	var cfgErr *scan.ConfigError
	if errors.As(err, &cfgErr) {
		return &IPCError{Code: IPCErrorInvalidInput, ReasonCode: string(cfgErr.Kind), Message: cfgErr.Error()}
	}
	return &IPCError{Code: IPCErrorIOError, Message: err.Error()}
}

func toConfigErrorDTO(err error) *ConfigErrorDTO {
	if err == nil {
		return nil
	}
	var cfgErr *scan.ConfigError
	if errors.As(err, &cfgErr) {
		return &ConfigErrorDTO{Kind: string(cfgErr.Kind), Message: cfgErr.Error()}
	}
	return &ConfigErrorDTO{Kind: "io", Message: err.Error()}
}

func toRootSettingsDTO(settings scan.RootSettings) RootSettingsDTO {
	roots := make([]RootSettingEntryDTO, 0, len(settings.Entries))
	for _, entry := range settings.Entries {
		row := RootSettingEntryDTO{
			Source:      entry.Source,
			Environment: entry.Root.Environment,
			Path:        entry.Root.Path,
			Scanned:     entry.Scanned(),
		}
		if entry.CoveredBy != nil {
			row.CoveredBy = entry.CoveredBy.Path
		}
		roots = append(roots, row)
	}
	excluded := make([]HayateExclusionDTO, 0, len(settings.Hayate.Excluded))
	for _, ex := range settings.Hayate.Excluded {
		excluded = append(excluded, HayateExclusionDTO{Number: ex.Number, Reason: ex.Reason, Detail: ex.Detail})
	}
	hayate := HayateSettingsDTO{
		Path:     settings.Hayate.Path,
		State:    settings.Hayate.State,
		Excluded: excluded,
	}
	if settings.Hayate.Err != nil {
		hayate.Error = settings.Hayate.Err.Error()
	}
	return RootSettingsDTO{
		ConfigPath:  settings.ConfigPath,
		ConfigError: toConfigErrorDTO(settings.ConfigErr),
		Revision:    settings.Revision,
		Roots:       roots,
		Hayate:      hayate,
	}
}
