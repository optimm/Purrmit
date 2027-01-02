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
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/optimm/Purrmit/internal/agenthost"
	"github.com/optimm/Purrmit/internal/credentialpolicy"
	"github.com/optimm/Purrmit/internal/github"
	"github.com/optimm/Purrmit/internal/vault"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed frontend/dist
var assets embed.FS

func main() {
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "agent" && args[1] == "profile" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := agenthost.RunProfile(ctx, args[2:], os.Stdout)
		stop()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	state, err := desktopState(args)
	if err != nil {
		log.Fatal(err)
	}
	web, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		log.Fatal("could not load the bundled desktop assets")
	}
	app := newApp(state, len(os.Args) == 1)
	var desktopMenu desktopMenuLifecycle
	closeApp := sync.OnceFunc(func() {
		desktopMenu.close()
		app.close()
	})
	defer closeApp()
	prepareMenuNotifications()
	if err := wails.Run(&options.App{
		Title:             "Purrmit",
		Width:             1200,
		Height:            840,
		MinWidth:          680,
		MinHeight:         540,
		HideWindowOnClose: true,
		AssetServer:       &assetserver.Options{Assets: web},
		DragAndDrop:       &options.DragAndDrop{DisableWebViewDrop: true},
		Bind:              []interface{}{app},
		OnStartup:         app.startVault,
		OnDomReady:        func(ctx context.Context) { desktopMenu.start(ctx, app) },
		OnShutdown:        func(context.Context) { closeApp() },
	}); err != nil {
		closeApp()
		log.Fatal("could not open the Purrmit window")
	}
}

type desktopMenuLifecycle struct {
	mu          sync.Mutex
	stopMonitor func()
	closed      bool
}

func (m *desktopMenuLifecycle) start(ctx context.Context, app *App) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.stopMonitor != nil {
		return
	}
	installMenu(func() {
		runtime.Show(ctx)
		runtime.WindowUnminimise(ctx)
		runtime.WindowShow(ctx)
		runtime.EventsEmit(ctx, "desk:review")
	}, func() {
		runtime.Quit(ctx)
	}, func() {
		runtime.EventsEmit(ctx, "desk:hidden")
	})
	m.stopMonitor = startApprovalMonitor(app.ctx, app.selectedApprovalStatus, updateMenu, notifyApproval)
}

func (m *desktopMenuLifecycle) close() {
	m.mu.Lock()
	m.closed = true
	stopMonitor := m.stopMonitor
	m.mu.Unlock()
	if stopMonitor != nil {
		stopMonitor()
	}
	removeMenu()
}

func (a *App) startVault(ctx context.Context) {
	const cancel = "Cancel"
	chooseFile := func(title string) (string, error) {
		return runtime.OpenFileDialog(ctx, runtime.OpenDialogOptions{Title: title})
	}
	confirm := func(title, message, action string) (bool, error) {
		selection, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
			Type:          runtime.WarningDialog,
			Title:         title,
			Message:       message,
			Buttons:       []string{cancel, action},
			DefaultButton: cancel,
			CancelButton:  cancel,
		})
		return selection == action, err
	}
	a.localModel.setDialogs(chooseFile, confirm)
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	a.chooseMCPProject = func() (string, error) {
		return runtime.OpenDirectoryDialog(ctx, runtime.OpenDialogOptions{Title: "Choose the Claude Code project"})
	}
	a.vault = &vaultActions{
		chooseFile: chooseFile,
		confirm:    confirm,
		readKey:    readVaultKey,
		add:        github.AddAppKey,
		verify:     github.VerifyAppKey,
		remove:     github.RemoveAppKey,
	}
	a.credentials = &credentialActions{
		store:         vault.Store{},
		promptSecret:  promptCredentialSecret,
		confirmAPI:    confirmAPICredential,
		confirmRemove: confirmRemoveCredential,
	}
	a.credentialPolicies = &credentialPolicyActions{
		load:   credentialpolicy.Load,
		save:   credentialpolicy.Save,
		remove: credentialpolicy.Remove,
	}
}
