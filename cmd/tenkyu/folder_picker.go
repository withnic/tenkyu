package main

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"
	"tenkyu/internal/features/scan"
	"tenkyu/internal/presentation"
)

// Wails' Windows dialog reports cancellation with this unexported error text.
const dialogCancelledMessage = "cancelled by user"

type wailsFolderPicker struct{}

// PickFolder opens the native folder dialog and returns the chosen directory.
func (wailsFolderPicker) PickFolder(context.Context) (string, error) {
	app := application.Get()
	if app == nil {
		return "", nil
	}
	path, err := app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		SetTitle("ルートにするフォルダを選ぶ").
		PromptForSingleSelection()
	if err != nil && err.Error() == dialogCancelledMessage {
		return "", nil
	}
	return path, err
}

func newSettingsService(store *scan.RootSettingsStore, trigger presentation.ScanTrigger) *presentation.SettingsService {
	if store == nil {
		return presentation.NewSettingsService(nil, trigger, wailsFolderPicker{})
	}
	return presentation.NewSettingsService(store, trigger, wailsFolderPicker{})
}
