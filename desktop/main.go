//go:build darwin && desktop && production

package main

/*
#cgo LDFLAGS: -framework UniformTypeIdentifiers
// Wails uses UTType in its Darwin dialog implementation.
*/
import "C"

import (
	"context"
	"embed"
	"io/fs"
	"log"
	"os"

	"agent-security/internal/github"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed frontend/dist
var assets embed.FS

func main() {
	state, err := desktopState(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	web, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		log.Fatal("could not load the bundled desktop assets")
	}
	app := newApp(state, len(os.Args) == 1)
	defer app.close()
	if err := wails.Run(&options.App{
		Title:       "Agent Security",
		Width:       1200,
		Height:      840,
		MinWidth:    680,
		MinHeight:   540,
		AssetServer: &assetserver.Options{Assets: web},
		DragAndDrop: &options.DragAndDrop{DisableWebViewDrop: true},
		Bind:        []interface{}{app},
		OnStartup:   app.startVault,
		OnShutdown:  func(context.Context) { app.close() },
	}); err != nil {
		app.close()
		log.Fatal("could not open the Agent Security window")
	}
}

func (a *App) startVault(ctx context.Context) {
	const cancel = "Cancel"
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	a.vault = &vaultActions{
		chooseFile: func(title string) (string, error) {
			return runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{Title: title})
		},
		confirm: func(title, message, action string) (bool, error) {
			selection, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
				Type:          runtime.WarningDialog,
				Title:         title,
				Message:       message,
				Buttons:       []string{cancel, action},
				DefaultButton: cancel,
				CancelButton:  cancel,
			})
			return selection == action, err
		},
		readKey: readVaultKey,
		add:     github.AddAppKey,
		verify:  github.VerifyAppKey,
		remove:  github.RemoveAppKey,
	}
}
