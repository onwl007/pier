//go:build !ios && !android

package app

import (
	"context"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/platform"
	"mygoterm/internal/store"
)

// Run starts the desktop shell (macOS, Windows, Linux) and returns when it quits.
func Run() error {
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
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
			Title:                mygo.App.Name(),
			Width:                1100,
			Height:               700,
			MinWidth:             760,
			MinHeight:            440,
			StateKey:             "main",
			TitleBarStyle:        mygo.TitleBarHidden,
			TitleBarHeight:       tabBarHeight,
			TrafficLightPosition: &mygo.Point{X: 16, Y: 16},
			Vibrancy:             mygo.VibrancySidebar,
			Content:              ui.View(a.view),
		})
		a.readAppLock()
		// Opening the app again shows the window that runs.
		mygo.App.OnSecondInstance(func([]string, string) {
			a.win.Show()
			a.win.Focus()
		})
		a.win.OnClosed(func() {
			for _, t := range a.tabs {
				t.close()
			}
			if a.store != nil {
				a.store.Close()
			}
			mygo.App.Quit()
		})
	})
	return mygo.App.Run()
}
