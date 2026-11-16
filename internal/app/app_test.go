package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

type memSecrets map[string][]byte

func (m memSecrets) Set(k string, v []byte) error { m[k] = v; return nil }
func (m memSecrets) Get(k string) ([]byte, error) {
	if v, ok := m[k]; ok {
		return v, nil
	}
	return nil, mygo.ErrSecretNotFound
}
func (m memSecrets) Delete(k string) error { delete(m, k); return nil }

func newTestApp(t *testing.T) (*app, *ui.Tester) {
	t.Helper()
	s, err := store.OpenAt(context.Background(), filepath.Join(t.TempDir(), "hosts.db"), memSecrets{})
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	a := &app{active: -1, store: s, postFn: func(func()) {}}
	a.reload()
	return a, ui.NewTester(a.view, 1000, 640)
}

// ⌘N opens the form; "user@host" typed as the address saves both, and the
// host's menu deletes it after asking.
func TestAddAndDeleteHost(t *testing.T) {
	a, tt := newTestApp(t)
	tt.Key(ui.Cmd, ui.KeyN)
	if !a.form.open {
		t.Fatal("⌘N did not open the form")
	}
	tt.Type("root@10.0.0.9")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if a.form.open || len(a.hosts) != 1 {
		t.Fatalf("form open %v, hosts %+v, err %q", a.form.open, a.hosts, a.form.err)
	}
	if h := a.hosts[0]; h.Address != "10.0.0.9" || h.Username != "root" || h.Port != 22 {
		t.Fatalf("saved %+v", h)
	}
	if err := tt.RightClick("10.0.0.9"); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Delete…"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	if len(a.hosts) != 0 {
		t.Fatalf("hosts after delete %+v", a.hosts)
	}
}

// An empty address is refused, keeping the form open.
func TestHostNeedsAddress(t *testing.T) {
	a, tt := newTestApp(t)
	a.newHost()
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if !a.form.open || a.form.err == "" || len(a.hosts) != 0 {
		t.Fatalf("open %v err %q hosts %d", a.form.open, a.form.err, len(a.hosts))
	}
}

// Closing a tab keeps the one shown when it is another, and moves to its
// neighbor when it is the one shown.
func TestCloseTab(t *testing.T) {
	a := &app{active: 2}
	for i := range 4 {
		a.tabs = append(a.tabs, &tab{id: i})
	}
	a.closeTab(0) // before the active one
	if a.active != 1 || a.tabs[a.active].id != 2 {
		t.Fatalf("active %d", a.active)
	}
	a.closeTab(2) // the last, after it
	if a.active != 1 || a.tabs[a.active].id != 2 {
		t.Fatalf("active %d", a.active)
	}
	a.closeTab(1) // the active, the last one now
	if a.active != 0 || a.tabs[0].id != 1 {
		t.Fatalf("active %d", a.active)
	}
	a.closeTab(0)
	if a.active != -1 {
		t.Fatalf("active %d with no tabs", a.active)
	}
}

// Fixing a host from its failed tab and connecting dials that tab again,
// rather than opening another beside it (found driving the app).
func TestEditFromFailedTabReusesIt(t *testing.T) {
	a, tt := newTestApp(t)
	h, err := a.store.Save(context.Background(), store.Host{Label: "box", Address: "127.0.0.1", Port: 1})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	a.tabs = []*tab{{id: 1, host: h, state: tabFailed, err: "refused"}}
	a.active = 0
	tt.Frame()
	if err := tt.Click("Edit Host…"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Save & Connect"); err != nil {
		t.Fatal(err)
	}
	if len(a.tabs) != 1 || a.active != 0 || a.tabs[0].state != tabConnecting {
		t.Fatalf("%d tabs, active %d, state %v", len(a.tabs), a.active, a.tabs[0].state)
	}
	a.tabs[0].close()
}

// A host's jump host is chosen in its form and saved; the jump host cannot
// then choose it in turn, which would loop, and the host's page shows the
// way through.
func TestChooseJumpHost(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()
	bastion, _ := a.store.Save(ctx, store.Host{Label: "bastion", Address: "1.1.1.1", Username: "root"})
	db, _ := a.store.Save(ctx, store.Host{Label: "db", Address: "10.0.0.5"})
	a.reload()
	a.editHost(db)
	tt.Frame()
	if err := tt.Click(noJump); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("bastion (root@1.1.1.1)"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	db, _ = a.hostByID(db.ID)
	if a.form.open || db.JumpID != bastion.ID {
		t.Fatalf("form open %v err %q, db %+v", a.form.open, a.form.err, db)
	}
	if labels, _ := a.jumpOptions(bastion); len(labels) != 1 {
		t.Fatalf("bastion may jump through %q", labels)
	}
	a.selected = db.ID
	tt.Frame()
	if !tt.HasText("Via bastion → db") {
		t.Fatalf("texts %q", tt.Texts())
	}
}

// A host whose jump host is gone fails at once, saying so.
func TestDialMissingJumpHost(t *testing.T) {
	a, _ := newTestApp(t)
	a.connect(store.Host{ID: "h", Address: "10.0.0.5", JumpID: "gone"})
	if tb := a.tabs[0]; tb.state != tabFailed || !strings.Contains(tb.err, "jump host was deleted") {
		t.Fatalf("state %v err %q", tb.state, tb.err)
	}
}

// Importing ~/.ssh/config saves the hosts picked, skips those added
// already and those needing ProxyCommand, and links ProxyJump chains: to
// another alias, and to a user@host:port that is saved as a new host.
func TestImportSSHConfig(t *testing.T) {
	a, tt := newTestApp(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(`
Host bastion
  HostName 1.2.3.4
  User admin
Host app
  HostName 10.0.0.7
  IdentityFile ~/.ssh/id_app
  ProxyJump edge@5.6.7.8:2200,bastion
Host old
  HostName 10.0.0.9
Host orb
  ProxyCommand orb
`), 0o600)
	a.store.Save(t.Context(), store.Host{Label: "old", Address: "10.0.0.9"})
	a.reload()

	done := make(chan func(), 1)
	a.postFn = func(f func()) { done <- f }
	if err := tt.Click("Import ~/.ssh/config…"); err != nil {
		t.Fatal(err)
	}
	(<-done)()
	tt.Frame()
	if !tt.HasText("Already added") || !tt.HasText("Uses ProxyCommand, which MyGoTerm cannot run") {
		t.Fatalf("texts %q", tt.Texts())
	}
	if err := tt.Click("Import 2 Hosts"); err != nil {
		t.Fatal(err)
	}
	if a.importing.open || len(a.hosts) != 4 {
		t.Fatalf("open %v err %q hosts %+v", a.importing.open, a.importing.err, a.hosts)
	}
	byLabel := func(l string) store.Host {
		for _, h := range a.hosts {
			if h.Title() == l {
				return h
			}
		}
		t.Fatalf("no %q in %+v", l, a.hosts)
		return store.Host{}
	}
	app, bastion, edge := byLabel("app"), byLabel("bastion"), byLabel("5.6.7.8")
	if app.Auth != store.AuthKey || app.KeyPath != "~/.ssh/id_app" || app.JumpID != bastion.ID {
		t.Fatalf("app %+v", app)
	}
	if bastion.Username != "admin" || bastion.JumpID != edge.ID || edge.Port != 2200 || edge.Username != "edge" {
		t.Fatalf("bastion %+v edge %+v", bastion, edge)
	}
	if r := a.route(app); r != "5.6.7.8 → bastion → app" {
		t.Fatalf("route %q", r)
	}
}

// A new host key is asked about in its tab: trusting answers the waiting
// connection, and closing the tab instead stops the wait.
func TestHostKeyQuestion(t *testing.T) {
	a, tt := newTestApp(t)
	posted := make(chan func(), 1)
	a.postFn = func(f func()) { posted <- f }
	tb := &tab{id: 1, host: store.Host{Address: "10.0.0.5"}, state: tabConnecting}
	a.tabs, a.active = []*tab{tb}, 0
	key := sshx.HostKey{Host: "10.0.0.5", Type: "ssh-ed25519", Fingerprint: "SHA256:abc"}

	got := make(chan bool, 1)
	go func() { got <- a.askHostKey(t.Context(), tb, key) }()
	(<-posted)()
	tt.Frame()
	if !tt.HasText("SHA256:abc") {
		t.Fatalf("texts %q", tt.Texts())
	}
	if err := tt.Click("Trust & Connect"); err != nil {
		t.Fatal(err)
	}
	if !<-got || tb.ask != nil {
		t.Fatal("trusting did not answer")
	}

	ctx, cancel := context.WithCancel(t.Context())
	go func() { got <- a.askHostKey(ctx, tb, key) }()
	(<-posted)()
	tb.cancel = cancel
	a.closeTab(0)
	if <-got {
		t.Fatal("a closed tab trusted the key")
	}
}

// A changed host key fails loudly, saying how to fix it.
func TestHostKeyChangedMessage(t *testing.T) {
	a, tt := newTestApp(t)
	err := fmt.Errorf("jump host x: %w", &sshx.HostKeyChangedError{Host: "[h]:22", Fingerprint: "SHA256:new", KnownHosts: "/k", Line: 3})
	tb := &tab{id: 1, host: store.Host{Address: "h"}}
	tb.fail(err)
	a.tabs, a.active = []*tab{tb}, 0
	tt.Frame()
	if !tt.HasText("⚠ Host key changed for h") || !strings.Contains(tb.err, "remove line 3 of /k") {
		t.Fatalf("texts %q", tt.Texts())
	}
}
