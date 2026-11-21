//go:build ios || android

package app

import (
	"context"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/platform"
	"mygoterm/internal/store"
)

// Run starts the mobile shell (iOS, Android) and returns when it exits.
func Run() error {
	a := newApp(platform.Current())
	mygo.App.WhenReady(func() {
		s, err := store.Open(context.Background())
		if err != nil {
			log.Printf("open database: %v", err)
			a.loadErr = "Could not open the database: " + err.Error()
		} else {
			a.store = s
		}
		a.lock = applicationLock{secrets: store.DefaultSecrets, locked: true}
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:   mygo.App.Name(),
			Content: ui.View(a.view),
		})
		a.readAppLock()
		a.win.OnClosed(func() {
			for _, t := range a.tabs {
				t.close()
			}
			if a.store != nil {
				a.store.Close()
			}
		})
	})
	return mygo.App.Run()
}
