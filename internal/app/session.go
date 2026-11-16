package app

import (
	"context"
	"errors"
	"fmt"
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
	t.state, t.err, t.title, t.keyChanged, t.ask = tabConnecting, "", "", false, nil
	chain, err := store.Chain(a.hosts, t.host)
	if err != nil {
		t.state, t.err = tabFailed, err.Error()
		return
	}
	target := a.target(t.host)
	for _, j := range chain {
		target.Jumps = append(target.Jumps, a.target(j))
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	confirm := func(ctx context.Context, k sshx.HostKey) bool { return a.askHostKey(ctx, t, k) }
	target.ConfirmHostKey = confirm
	for i := range target.Jumps {
		target.Jumps[i].ConfirmHostKey = confirm
	}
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
				t.fail(err)
				return
			}
			a.attach(t, sess)
		})
	}()
}

// askHostKey asks, in t, whether to trust a new host key, and waits for
// the answer, or for ctx to end as the tab closes or stops connecting. It
// runs on the connecting goroutine.
func (a *app) askHostKey(ctx context.Context, t *tab, k sshx.HostKey) bool {
	answer := make(chan bool, 1)
	a.post(func() {
		if ctx.Err() == nil {
			t.ask = &hostKeyAsk{key: k, answer: answer}
		}
	})
	select {
	case ok := <-answer:
		return ok
	case <-ctx.Done():
		return false
	}
}

// fail shows why connecting failed.
func (t *tab) fail(err error) {
	t.state, t.err = tabFailed, explain(err)
	_, t.keyChanged = errors.AsType[*sshx.HostKeyChangedError](err)
}

// answerHostKey gives t's question its answer.
func (t *tab) answerHostKey(trust bool) {
	if t.ask != nil {
		t.ask.answer <- trust
		t.ask = nil
	}
}

// target is how to connect to h, with its stored password or passphrase.
func (a *app) target(h store.Host) sshx.Target {
	t := sshx.Target{Address: h.Address, Port: h.Port, Username: h.Username}
	secret := ""
	if a.store != nil {
		secret = a.store.Secret(h.ID)
	}
	if h.Auth == store.AuthKey {
		t.KeyPath, t.Passphrase = h.KeyPath, secret
	} else {
		t.Password = secret
	}
	return t
}

// route says how h is reached: "web → db → h", or "" when directly.
func (a *app) route(h store.Host) string {
	chain, err := store.Chain(a.hosts, h)
	if err != nil {
		return err.Error()
	}
	if len(chain) == 0 {
		return ""
	}
	names := make([]string, 0, len(chain)+1)
	for _, j := range chain {
		names = append(names, j.Title())
	}
	return strings.Join(append(names, h.Title()), " → ")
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
	t.ask = nil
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
	if e, ok := errors.AsType[*sshx.HostKeyChangedError](err); ok {
		return fmt.Sprintf("The server's host key is not the one saved for %s. Someone may be intercepting the connection, "+
			"or the server was reinstalled.\nIts key is now %s.\nIf you know why it changed, remove line %d of %s "+
			"(ssh-keygen -R %s) and connect again.", e.Host, e.Fingerprint, e.Line, e.KnownHosts, e.Host)
	}
	switch {
	case errors.Is(err, sshx.ErrHostKeyRejected):
		return "You did not trust the server's host key, so MyGoTerm did not log in."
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
