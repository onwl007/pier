package app

import (
	"context"
	"errors"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

// connect opens a new tab connecting to h, and shows it.
func (a *app) connect(h store.Host) {
	a.nextID++
	t := &tab{id: a.nextID, host: h}
	a.tabs = append(a.tabs, t)
	a.active = len(a.tabs) - 1
	a.dial(t)
}

// dial connects t's host on a goroutine; the tab shows the outcome.
func (a *app) dial(t *tab) {
	t.state, t.err, t.title = tabConnecting, "", ""
	target := sshx.Target{
		Address:  t.host.Address,
		Port:     t.host.Port,
		Username: t.host.Username,
	}
	secret := ""
	if a.store != nil {
		secret = a.store.Secret(t.host.ID)
	}
	switch t.host.Auth {
	case store.AuthKey:
		target.KeyPath, target.Passphrase = t.host.KeyPath, secret
	default:
		target.Password = secret
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	go func() {
		sess, err := sshx.Connect(ctx, target, 120, 36)
		a.post(func() {
			if ctx.Err() != nil {
				// The tab closed, was canceled or dialed again meanwhile.
				if sess != nil {
					sess.Close()
				}
				return
			}
			cancel()
			t.cancel = nil
			if err != nil {
				t.state, t.err = tabFailed, explain(err)
				return
			}
			a.attach(t, sess)
		})
	}()
}

// attach shows sess in t's terminal, on the main thread.
func (a *app) attach(t *tab, sess *sshx.Session) {
	term, err := terminal.New(terminal.Options{
		Conn:         sess,
		OptionAsAlt:  true,
		CopyOnSelect: terminal.CopyOnSelectClipboard,
		Padding:      terminal.Padding{X: 10, Y: 6},
		PaddingColor: terminal.PaddingExtend,
		OnTitle: func(title string) {
			a.post(func() { t.title = title })
		},
		OnExit: func(int) {
			a.post(func() {
				if t.sess == sess && t.state == tabConnected {
					t.state = tabClosed
				}
			})
		},
	})
	if err != nil {
		sess.Close()
		t.state, t.err = tabFailed, "terminal: "+err.Error()
		return
	}
	if t.term != nil {
		t.term.Close()
	}
	t.term, t.sess, t.state = term, sess, tabConnected
}

// reconnect dials t's host again, with its settings as saved now.
func (a *app) reconnect(t *tab) {
	if h, ok := a.hostByID(t.host.ID); ok {
		t.host = h
	}
	t.close()
	a.dial(t)
}

// close stops t's connection and frees its terminal.
func (t *tab) close() {
	if t.cancel != nil {
		t.cancel()
		t.cancel = nil
	}
	if t.term != nil {
		t.term.Close() // closes the Conn, the session
		t.term = nil
	} else if t.sess != nil {
		t.sess.Close()
	}
	t.sess = nil
}

// closeTab closes the tab at i.
func (a *app) closeTab(i int) {
	if i < 0 || i >= len(a.tabs) {
		return
	}
	a.tabs[i].close()
	a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
	switch {
	case len(a.tabs) == 0:
		a.active = -1
	case a.active > i || a.active >= len(a.tabs):
		a.active--
	}
}

// explain says what went wrong in the user's words, keeping the cause.
func explain(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"):
		return "Authentication failed: the username, password or key was refused. Edit the host to fix them.\n(" + msg + ")"
	case strings.Contains(msg, "connection refused"):
		return "Nothing accepts SSH connections at this address and port.\n(" + msg + ")"
	case strings.Contains(msg, "i/o timeout"), errors.Is(err, context.DeadlineExceeded):
		return "The host did not answer in time: check the address, the network or a firewall.\n(" + msg + ")"
	case strings.Contains(msg, "no such host"):
		return "The address could not be found.\n(" + msg + ")"
	}
	return msg
}
