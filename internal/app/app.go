// Package app is MyGoTerm's state and its native UI.
package app

import (
	"context"
	"log"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

type tabState int

const (
	tabConnecting tabState = iota
	tabConnected
	tabClosed // the session ended; the terminal still shows what it printed
	tabFailed // connecting failed; err says why
)

// tab is one session: a terminal connected to a host.
type tab struct {
	id    int
	host  store.Host
	title string // the remote shell's title, once it sets one
	state tabState
	err   string
	// keyChanged is set when connecting failed as the server's host key
	// is not the one known: err then explains.
	keyChanged bool
	// ask is the new host key the connection waits to have trusted.
	ask    *hostKeyAsk
	term   *terminal.Terminal
	sess   *sshx.Session
	cancel context.CancelFunc // stops connecting
}

// hostKeyAsk is a question to the user: trust this host key?
type hostKeyAsk struct {
	key    sshx.HostKey
	answer chan<- bool // buffered: answering never blocks
}

func (t *tab) label() string {
	if t.title != "" {
		return t.title
	}
	return t.host.Title()
}

// app is the window's state. It is read and changed on the main thread
// only: by the view, and by goroutines through post.
type app struct {
	win   *mygo.Window
	store *store.Store

	hosts    []store.Host
	selected string // the ID of the host chosen in the sidebar
	query    string
	loadErr  string

	tabs   []*tab
	active int // index into tabs, -1 for the home page
	nextID int

	form      hostForm
	deleting  deleteDialog
	importing importDialog
	toast     string

	// postFn, if set, replaces post, as in tests, which have no window.
	postFn func(func())
}

// post runs fn on the main thread and redraws the window.
func (a *app) post(fn func()) {
	if a.postFn != nil {
		a.postFn(fn)
		return
	}
	if a.win != nil {
		a.win.Update(fn)
	}
}

// Run starts the app and returns when it quits.
func Run() error {
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	a := &app{active: -1}
	mygo.App.WhenReady(func() {
		s, err := store.Open(context.Background())
		if err != nil {
			log.Printf("open database: %v", err)
			a.loadErr = "Could not open the database: " + err.Error()
		} else {
			a.store = s
			a.reload()
		}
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

// reload reads the hosts again.
func (a *app) reload() {
	if a.store == nil {
		return
	}
	hosts, err := a.store.Hosts(context.Background())
	if err != nil {
		a.loadErr = err.Error()
		return
	}
	a.hosts, a.loadErr = hosts, ""
}

func (a *app) hostByID(id string) (store.Host, bool) {
	for _, h := range a.hosts {
		if h.ID == id {
			return h, true
		}
	}
	return store.Host{}, false
}
