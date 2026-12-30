// Command desktop is a chat app with its own window, for any model: the big vendors with your own keys,
// or one that runs on your machine.
//
// The page is the one of the web app, from package chat in ../chat, and app/ has everything behind it.
// This file is the window, made with Wails: the page talks to Go inside the app, with no port open.
package main

import (
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/tzookb/minyan/apps/desktop/app"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// policy is what the page may load: only what the app itself serves. A reply can hold an image or a
// link that a file or a tool put there, and loading it would tell someone what is in the chat.
const policy = "default-src 'self'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self' data:; object-src 'none'; frame-src 'none'; form-action 'none'; base-uri 'none'"

func defaultDir() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	return filepath.Join(dir, "minyan")
}

func main() {
	dir := flag.String("dir", defaultDir(), "where conversations and settings are saved")
	flag.Parse()
	useShellPath()

	var ui *application.App
	var window *application.WebviewWindow
	// The options come first: with SingleInstance a second start ends in application.New, before it
	// opens the database.
	var backend http.Handler
	var closeOnce sync.Once
	var chats *app.App
	shutdown := func() {
		closeOnce.Do(func() {
			if err := chats.Close(); err != nil {
				log.Print(err)
			}
		})
	}
	id := "com.github.tzookb.minyan"
	if *dir != defaultDir() { // another folder is another app
		id += "." + filepath.Base(*dir)
	}
	ui = application.New(application.Options{
		Name:        "minyan",
		Description: "Chat with any model",
		Icon:        icon,
		Assets: application.AssetOptions{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Security-Policy", policy)
				backend.ServeHTTP(w, r)
			}),
			DisableLogging: true,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: id,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
					window.Restore()
					window.Focus()
				}
			},
		},
		Mac:        application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
		OnShutdown: shutdown,
	})

	var err error
	chats, err = app.Open(app.Options{Dir: *dir, OpenURL: ui.Browser.OpenURL})
	if err != nil {
		log.Fatal(err)
	}
	backend = chats

	// Replies go to the page as they are written. The webview on Windows holds an HTTP response back
	// until it is complete, so they take Wails' stream.
	ui.HandleStream("watch", func(c *application.StreamConn) {
		defer c.Close()
		id, err := c.Receive()
		if err != nil {
			return
		}
		_ = chats.Chat.Watch(c.Context(), string(id), c.Send)
	})

	ui.Menu.SetApplicationMenu(application.DefaultApplicationMenu()) // on macOS copy and paste need it
	window = ui.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "minyan", Width: 1100, Height: 760, MinWidth: 420, MinHeight: 480, URL: "/",
	})
	if err := ui.Run(); err != nil {
		log.Fatal(err)
	}
	shutdown()
}
