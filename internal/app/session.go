package app

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"pier/internal/sshx"
	"pier/internal/store"
	"pier/locales"
)

// connect opens a new tab connecting to h, and shows it.
func (a *app) connect(h store.Host) {
	t := a.newTab()
	t.host = h
	a.dial(t)
}

func (a *app) localShell() {
	if !a.caps().LocalShell {
		return
	}
	t := a.newTab()
	t.local = true
	a.attach(t, nil)
}

func (a *app) newTab() *tab {
	a.nextID++
	t := &tab{id: a.nextID}
	a.tabs = append(a.tabs, t)
	a.active = len(a.tabs) - 1
	a.tabAnimDir = 1
	a.tabAnimKeyboard = false
	a.sidebarHidden = true
	return t
}

// dial connects t's host on a goroutine; the tab shows the outcome.
func (a *app) dial(t *tab) {
	t.state, t.err, t.title, t.keyChanged, t.ask = tabConnecting, "", "", false, nil
	t.hopStatus, t.hopEndpoint = "", ""
	effective, chain, err := a.groups.Route(a.hosts, t.host)
	if err != nil {
		t.state, t.err = tabFailed, err.Error()
		return
	}
	target := a.targetWithOrigin(t.host, effective)
	interval := time.Duration(a.preferences.KeepAliveSeconds) * time.Second
	target.KeepAliveInterval = &interval
	for _, j := range chain {
		origJump := j
		if orig, ok := a.hostByID(j.ID); ok {
			origJump = orig
		}
		target.Jumps = append(target.Jumps, a.targetWithOrigin(origJump, j))
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	if len(chain) > 0 {
		target.OnHop = func(index int, endpoint string) {
			a.post(func() {
				if ctx.Err() == nil {
					t.hopStatus = a.msg(nil).SessHopStatus(index+1, len(chain)+1, endpoint)
					t.hopEndpoint = endpoint
				}
			})
		}
	}
	confirm := func(ctx context.Context, k sshx.HostKey) bool { return a.askHostKey(ctx, t, k) }
	configure := func(hop *sshx.Target) {
		name := hop.Name()
		hop.ConfirmHostKey = confirm
		hop.Challenge = func(user, instruction string, questions []string, echo []bool) ([]string, error) {
			return a.askChallenge(ctx, t, name, instruction, questions, echo)
		}
	}
	configure(&target)
	if t.host.ID == "" {
		target.AskPassword = func() (string, error) {
			answers, err := a.askChallenge(ctx, t, target.Name(), "", []string{a.msg(nil).HostFormPassword()}, []bool{false})
			if err != nil {
				return "", err
			}
			return answers[0], nil
		}
	}
	for i := range target.Jumps {
		configure(&target.Jumps[i])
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
				t.failWith(a.msg(nil), err)
				if t.attempts > 0 && retryableDialError(err) {
					a.scheduleReconnect(t)
				}
				return
			}
			t.hopStatus, t.hopEndpoint = "", ""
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

type authChallenge struct {
	host, instruction string
	questions         []string
	echo              []bool
	answers           []string
	reply             chan []string
}

func (a *app) askChallenge(ctx context.Context, t *tab, host, instruction string, questions []string, echo []bool) ([]string, error) {
	if len(questions) == 0 && instruction == "" {
		return []string{}, nil
	}
	if len(questions) != len(echo) {
		return nil, errors.New("invalid SSH challenge")
	}
	ch := &authChallenge{host: host, instruction: instruction, questions: questions, echo: echo, answers: make([]string, len(questions)), reply: make(chan []string, 1)}
	a.post(func() {
		if ctx.Err() == nil {
			t.challenge = ch
		}
	})
	select {
	case answers := <-ch.reply:
		return answers, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fail shows why connecting failed using default English messages.
func (t *tab) fail(err error) {
	t.failWith(locales.In(""), err)
}

func (t *tab) failWith(m locales.Messages, err error) {
	t.state, t.err = tabFailed, explainFor(m, err)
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
	return a.targetWithOrigin(h, h)
}

func (a *app) targetWithOrigin(orig, h store.Host) sshx.Target {
	t := sshx.Target{
		ProxyURL:     h.ProxyURL,
		ProxyViaJump: h.ProxyViaJump,
		Address:      h.Address,
		Port:         h.Port,
		Username:     h.Username,
		Env:          sshx.ParseEnv(h.Env),
		ForwardAgent: h.ForwardAgent,
	}
	if h.ProxyID != "" && a.store != nil {
		proxyID := h.ProxyID
		t.ProxyURL = ""
		t.ProxyCredential = func(ctx context.Context) (string, sshx.ProxyAuth, error) {
			raw, user, pw, err := a.store.ProxyLogin(ctx, proxyID)
			return raw, sshx.ProxyAuth{Username: user, Password: pw}, err
		}
	}
	if h.ForwardAgent && h.Auth != store.AuthAgent && a.store != nil {
		credID := h.CredentialID
		t.AgentRing = func(ctx context.Context) (agent.Agent, error) {
			return a.store.KeychainAgent(ctx, credID)
		}
	}
	if h.Auth == store.AuthAgent {
		t.RequireAgent = true
		return t
	}
	if h.Auth == store.AuthCredential {
		t.Credential = func(ctx context.Context) (string, string, ssh.Signer, error) {
			return a.store.CredentialLogin(ctx, h.CredentialID)
		}
		if item, ok := a.credentialByID(h.CredentialID); ok && item.Username != "" {
			if orig.Auth == store.AuthCredential || t.Username == "" {
				t.Username = item.Username
			}
		}
		return t
	}
	secret := ""
	if a.store != nil && h.ID != "" {
		secret = a.store.Secret(h.ID)
	}
	if h.Auth == store.AuthKey {
		t.KeyPath, t.Passphrase = h.KeyPath, secret
	} else if h.Auth != store.AuthGroup {
		t.Password = secret
	}
	return t
}

// route says how h is reached: "web → db → h", or "" when directly.
func (a *app) route(h store.Host) string {
	_, chain, err := a.groups.Route(a.hosts, h)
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
	var term *terminal.Terminal
	opts := terminal.Options{
		ShellIntegration: t.local,
		OptionAsAlt:      true,
		CopyOnSelect:     terminal.CopyOnSelectClipboard,
		Padding:          terminal.Padding{X: 10, Y: 6},
		PaddingColor:     terminal.PaddingExtend,
		OnTitle: func(title string) {
			a.post(func() {
				if t.term == term {
					t.title = title
				}
			})
		},
		OnExit: func(int) {
			a.post(func() {
				if t.term == term && t.state == tabConnected {
					if t.log != nil {
						if err := t.log.stop(); err != nil {
							a.toast = err.Error()
						}
					}
					t.state = tabClosed
					if sess != nil && sess.Interrupted() {
						a.scheduleReconnect(t)
					}
				}
			})
		},
	}
	p := a.preferences
	opts.Theme = a.terminalTheme
	opts.Font = terminal.Font{Family: p.Family, Size: float32(p.Size)}
	switch p.Cursor {
	case "Bar":
		opts.Cursor = terminal.CursorBar
	case "Underline":
		opts.Cursor = terminal.CursorUnderline
	}
	t.log = &sessionLog{onError: func(err error) { a.post(func() { a.toast = "Session log: " + err.Error() }) }}
	if t.local {
		if err := a.platform().LocalShell().Configure(&opts, p.Shell, t.log); err != nil {
			t.state, t.err = tabFailed, err.Error()
			return
		}
		if opts.Conn == nil {
			t.log = nil
		}
	}
	if sess != nil {
		opts.Conn = loggedSession{sess, t.log}
		opts.OnDrop = func(paths []string) bool { return a.droppedFiles(t, paths) }
		opts.OnPaste = func(data transfer.Data) bool {
			paths, err := data.Files()
			return err == nil && a.droppedFiles(t, paths)
		}
	}
	var err error
	term, err = terminal.New(opts)
	if err != nil {
		if opts.Conn != nil {
			opts.Conn.Close()
		}
		t.state, t.err = tabFailed, "terminal: "+err.Error()
		return
	}
	if t.term != nil {
		t.term.Close()
	}
	t.term, t.sess, t.state = term, sess, tabConnected
	if sess != nil {
		a.loadForwards(t)
		if cmd := strings.TrimSpace(t.host.StartupCommand); cmd != "" {
			normalized := strings.ReplaceAll(cmd, "\r\n", "\n")
			term.Send([]byte(strings.TrimRight(normalized, "\r\n") + "\r"))
		}
	}
	if sess != nil && t.host.ID != "" && a.store != nil {
		if err := a.store.RecordConnection(context.Background(), t.host.ID); err != nil {
			a.toast = err.Error()
		} else {
			a.reload()
		}
	}
	t.attempts = 0
}

func retryableDialError(err error) bool {
	_, network := errors.AsType[*net.OpError](err)
	return network || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (t *tab) stopRetry() {
	if t.retryTimer != nil {
		t.retryTimer.Stop()
		t.retryTimer = nil
	}
}

func (a *app) scheduleReconnect(t *tab) {
	if t.attempts >= 4 {
		return
	}
	delay := time.Second << t.attempts
	t.attempts++
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		a.post(func() {
			if t.retryTimer == timer {
				a.reconnect(t)
			}
		})
	})
	t.retryTimer = timer
}

// reconnect dials t's host again, with its settings as saved now.
func (a *app) reconnect(t *tab) {
	if h, ok := a.hostByID(t.host.ID); ok {
		t.host = h
	}
	// Keep unsaved editor content across automatic transport reconnects.
	// Jobs from the old channel must still see a different browser instance.
	oldFiles := t.files
	t.close()
	if oldFiles != nil && oldFiles.edit != nil {
		t.files = &fileBrowser{visible: oldFiles.visible, local: oldFiles.local, remote: oldFiles.remote, edit: oldFiles.edit}
	}
	if t.local {
		t.title = ""
		a.attach(t, nil)
		return
	}
	a.dial(t)
}

// close stops t's connection and frees its terminal.
func (t *tab) close() {
	if t.files != nil && t.files.cancel != nil {
		t.files.cancel()
	}
	t.files = nil
	for _, f := range t.forwards {
		f.stop()
	}
	t.stopRetry()
	t.ask = nil
	t.challenge = nil
	t.finding, t.findText = false, ""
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
	if t.log != nil {
		t.log.stop()
		t.log = nil
	}
}

// closeTab closes the tab at i.
func (a *app) closeTab(i int) {
	if i < 0 || i >= len(a.tabs) {
		return
	}
	closing := a.tabs[i]
	var remaining *tab
	if split := closing.split; split != nil {
		if a.active == i {
			remaining = split.first
			if remaining == closing {
				remaining = split.second
			}
		}
		split.detach()
	}
	for _, r := range closing.rules {
		if f := closing.forwards[r.ID]; f != nil && f.cancel != nil {
			f.stop()
			a.handoffForward(closing, r)
		}
	}
	closing.close()
	a.tabs = append(a.tabs[:i], a.tabs[i+1:]...)
	switch {
	case remaining != nil:
		a.active = slices.Index(a.tabs, remaining)
	case len(a.tabs) == 0:
		a.active = -1
		a.sidebarHidden = false
	case a.active > i || a.active >= len(a.tabs):
		a.active--
	}
}

// explainFor says what went wrong in the user's language, keeping the cause.
func explainFor(m locales.Messages, err error) string {
	msg := err.Error()
	if e, ok := errors.AsType[*sshx.HostKeyChangedError](err); ok {
		return m.SessExplainHostKeyChanged(e.Host, e.Fingerprint, e.Line, e.KnownHosts)
	}
	switch {
	case errors.Is(err, sshx.ErrHostKeyRejected):
		return m.SessExplainHostKeyRejected()
	case strings.Contains(msg, "unable to authenticate"):
		return m.SessExplainAuthFailed(msg)
	case strings.Contains(msg, "connection refused"):
		return m.SessExplainConnRefused(msg)
	case strings.Contains(msg, "i/o timeout"), errors.Is(err, context.DeadlineExceeded):
		return m.SessExplainTimeout(msg)
	case strings.Contains(msg, "no such host"):
		return m.SessExplainNoSuchHost(msg)
	}
	return msg
}
