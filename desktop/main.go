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

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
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
		OnShutdown:  func(context.Context) { app.close() },
	}); err != nil {
		app.close()
		log.Fatal("could not open the Agent Security window")
	}
}
