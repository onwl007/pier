package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"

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
	return testAppAt(t, filepath.Join(t.TempDir(), "hosts.db"))
}

func testAppAt(t *testing.T, path string) (*app, *ui.Tester) {
	t.Helper()
	secrets := memSecrets{}
	s, err := store.OpenAt(t.Context(), path, secrets)
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	a := &app{active: -1, store: s, lock: applicationLock{secrets: secrets}, postFn: func(func()) {}}
	a.loadSettings()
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
	if err := tt.Click("Proxy URL"); err != nil {
		t.Fatal(err)
	}
	tt.Type("socks5://127.0.0.1:1080")
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if a.form.open || len(a.hosts) != 1 {
		t.Fatalf("form open %v, hosts %+v, err %q", a.form.open, a.hosts, a.form.err)
	}
	if h := a.hosts[0]; h.Address != "10.0.0.9" || h.Username != "root" || h.Port != 22 || a.target(h).ProxyURL != "socks5://127.0.0.1:1080" {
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

func TestReorderAndBulkDeleteHosts(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "hosts.db")
	a, tt := testAppAt(t, dbPath)
	ctx := t.Context()
	for _, name := range []string{"Alpha", "Beta", "Gamma"} {
		h, err := a.store.Save(ctx, store.Host{Label: name, Address: "example.test"})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.store.SetSecret(h.ID, "secret", ""); err != nil {
			t.Fatal(err)
		}
	}
	a.reload()
	tt.Frame()
	first, ok := tt.Find("Alpha")
	if !ok {
		t.Fatal("missing first row")
	}
	last, ok := tt.Find("Gamma")
	if !ok {
		t.Fatal("missing last row")
	}
	x, y := first.X+6, first.Y+first.H/2
	tt.Press(x, y)
	tt.Move(x, y+10)
	tt.Move(x, last.Y+last.H/2)
	tt.Release(x, last.Y+last.H/2)
	reopened, _ := testAppAt(t, dbPath)
	if reopened.hosts[0].Label != "Beta" || reopened.hosts[2].Label != "Alpha" {
		t.Fatal("lost order on reopen")
	}
	a.reload()
	tt.Frame()
	if a.hosts[0].Label != "Beta" || a.hosts[2].Label != "Alpha" {
		t.Fatalf("drag order %+v", a.hosts)
	}
	ids := []string{a.hosts[0].ID, a.hosts[1].ID}
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	choose := func() {
		t.Helper()
		if err := tt.RightClick("Beta"); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("Delete multiple…"); err != nil {
			t.Fatal(err)
		}
		click("Gamma")
		click("Continue")
		if !tt.HasText("Delete 2 selected hosts?") {
			t.Fatal(tt.Texts())
		}
	}
	choose()
	click("Cancel")
	if len(a.hosts) != 3 {
		t.Fatal("canceled deletion changed hosts")
	}
	choose()
	click("Delete")
	if len(a.hosts) != 1 || a.hosts[0].Label != "Alpha" || a.store.Secret(a.hosts[0].ID) != "secret" {
		t.Fatalf("survivors %+v", a.hosts)
	}
	for _, id := range ids {
		if a.store.Secret(id) != "" {
			t.Fatal("deleted password remains")
		}
	}
}

func TestDuplicateHostFromMenu(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()
	source, err := a.store.Save(ctx, store.Host{Address: "origin.example", Username: "ops", Tags: "lab", Color: "Green"})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetSecret(source.ID, "example password", ""); err != nil {
		t.Fatal(err)
	}
	if err := a.store.RecordConnection(ctx, source.ID); err != nil {
		t.Fatal(err)
	}
	rule, err := a.store.SaveForward(ctx, store.ForwardRule{HostID: source.ID, Direction: "local", Listen: "127.0.0.1:0", Destination: "localhost:80", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt.Frame()
	open := func() {
		t.Helper()
		if err := tt.RightClick(source.Address); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("Duplicate…"); err != nil {
			t.Fatal(err)
		}
	}
	open()
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	if hs, err := a.store.Hosts(ctx); err != nil || len(hs) != 1 {
		t.Fatal(hs, err)
	}
	posted := make(chan func(), 1)
	a.postFn = func(f func()) { posted <- f }
	open()
	if err := tt.Click("Duplicate"); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-posted:
		f()
	case <-time.After(5 * time.Second):
		t.Fatal("copy timed out")
	}
	copy, ok := a.hostByID(a.selected)
	if !ok || copy.ID == source.ID || copy.Label != "origin.example copy" || copy.Username != source.Username || copy.Color != source.Color || copy.Tags != source.Tags || copy.ConnectionCount != 0 || a.store.Secret(copy.ID) != "example password" {
		t.Fatalf("unexpected copy %+v; %s", copy, a.toast)
	}
	rules, err := a.store.ForwardRules(ctx, copy.ID)
	if err != nil || len(rules) != 1 || rules[0].ID == rule.ID {
		t.Fatal(rules, err)
	}
	rule.ID, rule.HostID = rules[0].ID, copy.ID
	if rules[0] != rule {
		t.Fatal("changed forward", rules)
	}
	if err := a.store.Delete(ctx, copy.ID); err != nil {
		t.Fatal(err)
	}
	if a.store.Secret(source.ID) != "example password" {
		t.Fatal("copy shared the original host's keychain entry")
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

func TestJumpProgressSurvivesHandshakeFailure(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if conn, err := ln.Accept(); err == nil {
			conn.Close()
		}
	}()
	a, tt := newTestApp(t)
	posted := make(chan func(), 8)
	a.postFn = func(fn func()) { posted <- fn }
	jump := store.Host{ID: "jump", Address: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Username: "relay"}
	a.hosts = []store.Host{jump}
	a.connect(store.Host{Address: "destination.invalid", JumpID: jump.ID})
	tb := a.tabs[a.active]
	defer tb.close()
	want := "Hop 1 of 2 · relay@" + ln.Addr().String()
	for _, state := range []tabState{tabConnecting, tabFailed} {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("missing connection progress")
		}
		tt.Frame()
		if tb.state != state || !tt.HasText(want) {
			t.Fatalf("state %v, texts %q", tb.state, tt.Texts())
		}
	}
}

func TestLocalShellSearch(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	a, tt := newTestApp(t)
	if err := tt.Click("Local shell"); err != nil {
		t.Fatal(err)
	}
	if a.active != 0 || !a.tabs[0].local {
		t.Fatal("local shell tab did not open")
	}
	tb := a.tabs[0]
	t.Cleanup(tb.close)
	if tb.term == nil {
		t.Fatal(tb.err)
	}
	tb.term.Send([]byte("printf 'need%s\\n' le\r"))
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("needle")
	deadline := time.Now().Add(4 * time.Second)
	for tb.term.SearchStatus().Total == 0 && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if tb.term.SearchStatus().Total == 0 {
		t.Fatalf("shell output missing: %q", tb.term.Text())
	}
	if tb.findText != "needle" || tb.term.SearchStatus().Text != "needle" {
		t.Fatalf("find input %q, status %+v", tb.findText, tb.term.SearchStatus())
	}
	if err := tt.Click("Done"); err != nil {
		t.Fatal(err)
	}
	if tb.finding || tb.term.SearchStatus().Text != "" {
		t.Fatal("search remained active")
	}
}

func TestTerminalSplit(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("HISTFILE", filepath.Join(t.TempDir(), "history"))
	a, tt := newTestApp(t)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	command := func(name string) { t.Helper(); tt.Key(ui.Cmd, ui.KeyK); tt.Type(name); tt.Key(0, ui.KeyEnter) }
	click("Local shell")
	one := a.tabs[0]
	defer one.close()
	command("Split right")
	if len(a.tabs) != 2 || one.split == nil {
		t.Fatal("split did not create two sessions")
	}
	two := a.tabs[1]
	defer two.close()
	panes := func() (ui.Rect, ui.Rect) {
		t.Helper()
		first, ok := tt.Find("Terminal Local shell")
		if !ok {
			t.Fatal("missing first terminal", tt.Texts())
		}
		second, ok := tt.Find("Terminal Local shell (2)")
		if !ok {
			t.Fatal("missing second terminal", tt.Texts())
		}
		return first, second
	}
	left, right := panes()
	if left.W < 100 || right.W < 100 || left.X+left.W > right.X+1 {
		t.Fatal("side by side layout", left, right)
	}
	typeIn := func(box ui.Rect, index int, word string) {
		t.Helper()
		tt.ClickAt(box.X+box.W/2, box.Y+box.H/2)
		tt.Frame()
		if a.active != index {
			t.Fatalf("focused pane %d, active tab %d", index, a.active)
		}
		tt.Type("echo " + word)
		tt.Key(0, ui.KeyEnter)
		for deadline := time.Now().Add(3 * time.Second); !strings.Contains(a.tabs[index].term.Text(), word); time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("missing %s: %q", word, a.tabs[index].term.Text())
			}
			tt.Frame()
		}
	}
	dividerX, dividerY := (left.X+left.W+right.X)/2, left.Y+left.H/2
	tt.Press(dividerX, dividerY)
	tt.Move(dividerX+65, dividerY)
	tt.Release(dividerX+65, dividerY)
	resizedLeft, resizedRight := panes()
	if resizedLeft.W < left.W+35 || resizedRight.W > right.W-35 {
		t.Fatal("divider failed to resize panes", resizedLeft, resizedRight)
	}
	left, right = resizedLeft, resizedRight
	typeIn(left, 0, "alpha_pane")
	typeIn(right, 1, "beta_pane")
	if strings.Contains(one.term.Text(), "beta_pane") || strings.Contains(two.term.Text(), "alpha_pane") {
		t.Fatal("input went to both terminals")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	if !two.finding || one.finding {
		t.Fatal("search opened in the wrong pane")
	}
	click("Done")
	tt.Key(ui.Cmd, ui.Key1)
	tt.Frame()
	if a.active != 0 || !tt.Focused("Terminal Local shell") {
		t.Fatalf("tab shortcut lost pane focus: %d", a.active)
	}
	command("Split below")
	top, bottom := panes()
	if top.H < 100 || bottom.H < 100 || top.Y+top.H > bottom.Y+1 {
		t.Fatal("stacked layout", top, bottom)
	}
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "terminal-split.png"))
	}
	command("Unsplit")
	if one.split != nil || len(a.tabs) != 2 {
		t.Fatal("unsplit closed a session")
	}
	if err := tt.RightClick(a.tabLabel(1)); err != nil {
		t.Fatal(err)
	}
	if err := tt.ChooseMenuItem("Split with current tab"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if two.split == nil || a.active != 1 {
		t.Fatalf("pair existing sessions: %d", a.active)
	}
	tt.Key(ui.Cmd, ui.KeyW)
	if a.active != 0 || len(a.tabs) != 1 || one.split != nil || one.term == nil || two.term != nil {
		t.Fatal("closing pane lost the other session")
	}
}

func TestQuickHostResolution(t *testing.T) {
	profile := store.Host{ID: "stored", Label: "edge", Address: "2001:db8::1", Port: 2222, Username: "deploy", JumpID: "gateway"}
	a := app{hosts: []store.Host{profile}}
	for _, input := range []string{"edge", "deploy@[2001:db8::1]:2222"} {
		if got, err := a.quickHost(input); err != nil || got != profile {
			t.Errorf("%q: got %+v, %v", input, got, err)
		}
	}
	for _, input := range []string{"", "@box", "host:0", "host:65536", "host:abc", "[broken]", "u@x@y", "a b", "host/path"} {
		if _, err := a.quickHost(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
	for _, input := range []string{"2001:db8::2", "[2001:db8::2]"} {
		if got, err := a.quickHost(input); err != nil || got.Address != "2001:db8::2" || got.Port != 22 || got.ID != "" {
			t.Errorf("%q: got %+v, %v", input, got, err)
		}
	}
	a.hosts = append(a.hosts, profile)
	if _, err := a.quickHost("edge"); err == nil {
		t.Fatal("ambiguous profile accepted")
	}
}

func TestLauncherShortcuts(t *testing.T) {
	a, tt := newTestApp(t)
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Type("New host")
	tt.Key(0, ui.KeyEnter)
	if !a.form.open || a.launcher.open {
		t.Fatal("command palette did not open host form")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Key(ui.Cmd, ui.KeyT)
	tt.Type("dev@127.0.0.1:1")
	tt.Key(0, ui.KeyEnter)
	if a.launcher.open || len(a.tabs) != 1 {
		t.Fatal("quick connect did not open a tab")
	}
	defer a.tabs[0].close()
	h := a.tabs[0].host
	if h.Username != "dev" || h.Address != "127.0.0.1" || h.Port != 1 || h.ID != "" {
		t.Fatalf("quick connect target %+v", h)
	}
	hosts, err := a.store.Hosts(t.Context())
	if err != nil || len(hosts) != 0 {
		t.Fatalf("saved hosts %+v, %v", hosts, err)
	}
}

func TestRunSavedSnippet(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	a, tt := newTestApp(t)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click("Local shell")
	tb := a.tabs[a.active]
	defer tb.close()
	click("Snippets")
	click("New snippet")
	tt.Type("Greeting")
	click("Command")
	tt.Type("printf 'hello-%s-%s\\n' '{{name}}' '{{name}}'")
	click("Save snippet")
	if len(a.snippets.list) != 1 {
		t.Fatalf("snippet list %+v, error %q", a.snippets.list, a.snippets.err)
	}
	click("Done")
	click("Snippets")
	click("Run")
	tt.Type("world")
	click("Run snippet")
	deadline := time.Now().Add(4 * time.Second)
	for !strings.Contains(tb.term.Text(), "hello-world-world") && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(10 * time.Millisecond)
	}
	if a.snippets.open || !strings.Contains(tb.term.Text(), "hello-world-world") {
		t.Fatalf("shell output %q", tb.term.Text())
	}
	click("Snippets")
	click("Delete")
	click("Delete snippet")
	if len(a.snippets.list) != 0 {
		t.Fatal("deleted snippet was still listed")
	}
}

func TestSettingsApplyAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.db")
	a, tt := testAppAt(t, path)
	t.Setenv("SHELL", "/bin/sh")
	a.localShell()
	tb := a.tabs[0]
	defer tb.close()
	tt.Frame()
	before, _ := tb.term.Size()
	tt.Key(ui.Cmd, ui.KeyComma)
	if !a.settings.open {
		t.Fatal("settings shortcut failed")
	}
	a.settings.draft.Shell = "/missing-shell-for-test"
	if err := tt.Click("Save settings"); err != nil {
		t.Fatal(err)
	}
	if a.settings.err == "" || !a.settings.open {
		t.Fatal("invalid shell accepted")
	}
	a.settings.draft.Shell = "/bin/sh"
	a.settings.draft.Theme = "Dracula"
	a.settings.draft.Cursor = "Bar"
	a.settings.draft.Family = "Menlo"
	a.settings.size = 26
	a.settings.keepAlive = 0
	tt.Frame()
	if err := tt.Click("Save settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	after, _ := tb.term.Size()
	if a.settings.open || a.terminalTheme == nil || tb.term == nil || before <= after {
		t.Fatalf("save failed or grid did not resize: %d -> %d, error %q", before, after, a.settings.err)
	}
	// Reopen an independent connection to the database and run startup loading.
	secrets := memSecrets{}
	s, err := store.OpenAt(t.Context(), path, secrets)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	reopened := app{store: s}
	reopened.loadSettings()
	if reopened.terminalTheme == nil || reopened.preferences != a.preferences || reopened.preferences.KeepAliveSeconds != 0 {
		t.Fatalf("reopened preferences %+v", reopened.preferences)
	}
}

func TestReconnectAfterTransportLoss(t *testing.T) {
	a, tt := newTestApp(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := a.store.SaveCredential(t.Context(), store.Credential{Name: "SSH login", Username: "operator"}, []byte("before-rotation"))
	if err != nil {
		t.Fatal(err)
	}
	var expected atomic.Value
	expected.Store("before-rotation")
	cfg := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if meta.User() == "operator" && string(pw) == expected.Load().(string) {
			return nil, nil
		}
		return nil, os.ErrPermission
	}}
	cfg.AddHostKey(signer)
	old := sshx.KnownHostsPath
	path := filepath.Join(t.TempDir(), "known_hosts")
	sshx.KnownHostsPath = func() string { return path }
	defer func() { sshx.KnownHostsPath = old }()
	t.Setenv("SSH_AUTH_SOCK", "")
	type serverSession struct {
		ssh.Channel
		transport    net.Conn
		disconnected <-chan struct{}
	}
	sessions := make(chan serverSession, 1)
	go func() {
		for range 4 {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
			if err != nil {
				raw.Close()
				return
			}
			go ssh.DiscardRequests(reqs)
			go func() {
				closed := make(chan struct{})
				defer close(closed)
				defer conn.Close()
				for nc := range chans {
					ch, requests, err := nc.Accept()
					if err != nil {
						return
					}
					for req := range requests {
						req.Reply(true, nil)
						if req.Type == "shell" {
							sessions <- serverSession{Channel: ch, transport: raw, disconnected: closed}
						}
					}
				}
			}()
		}
	}()
	posted := make(chan func(), 64)
	a.postFn = func(f func()) { posted <- f }
	saved, err := a.store.Save(t.Context(), store.Host{Auth: store.AuthCredential, CredentialID: identity.ID, Address: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	a.connect(saved)
	tb := a.tabs[0]
	defer tb.close()
	until := func(check func() bool) {
		t.Helper()
		deadline := time.NewTimer(6 * time.Second)
		defer deadline.Stop()
		for !check() {
			select {
			case f := <-posted:
				f()
				tt.Frame()
			case <-deadline.C:
				t.Fatalf("session timed out in state %v: %s", tb.state, tb.err)
			}
		}
	}
	until(func() bool { return tb.ask != nil })
	if err := tt.Click("Trust & Connect"); err != nil {
		t.Fatal(err)
	}
	until(func() bool { return tb.state == tabConnected })
	first := tb.term
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	click("Port forwards")
	click("New forward")
	click("Destination")
	tt.Type("127.0.0.1:12345")
	click("Start when this host connects")
	click("Save and start")
	if len(tb.rules) != 1 || a.forwarding.err != "" {
		t.Fatalf("saving rule: %q", a.forwarding.err)
	}
	rule := tb.rules[0]
	until(func() bool { f := a.forwardRuns[rule.ID]; return f != nil && f.handle != nil })
	addr := a.forwardRuns[rule.ID].handle.Address
	if !tt.HasText("Listening on " + addr) {
		t.Fatal("no bound address in panel")
	}
	click("Stop")
	click("Start")
	until(func() bool { return a.forwardRuns[rule.ID].handle != nil })
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "forwards.png"))
	}
	click("Done")
	owner := a.forwardRuns[rule.ID]
	if _, err := a.store.SaveCredential(t.Context(), identity, []byte("after-rotation")); err != nil {
		t.Fatal(err)
	}
	expected.Store("after-rotation")
	ch := <-sessions
	logPath := filepath.Join(t.TempDir(), "ssh.log")
	click("Log…")
	a.logging.path = logPath
	click("Start logging")
	until(func() bool { return tb.log.path() == logPath })
	data := "\x1b[32mremote output\x1b[0m\r\n"
	if _, err := ch.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	waitLog := func(want string) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			got, err := os.ReadFile(logPath)
			if err == nil && string(got) == want {
				return
			}
			time.Sleep(time.Millisecond)
		}
		got, err := os.ReadFile(logPath)
		t.Fatalf("log %q: %v, want %q", got, err, want)
	}
	waitLog(data)
	click("Stop log")
	ch.Write([]byte("outside logging\r\n"))
	for deadline := time.Now().Add(time.Second); !strings.Contains(tb.term.Text(), "outside logging"); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("terminal stopped receiving output")
		}
	}
	click("Log…")
	a.logging.path = logPath
	click("Start logging")
	until(func() bool { return tb.log.path() == logPath })
	ch.Write([]byte("second\r\n"))
	waitLog(data + "second\r\n")
	oldLog := tb.log
	ch.transport.Close()
	until(func() bool { return tb.state == tabConnected && tb.term != first })
	until(func() bool { f := a.forwardRuns[rule.ID]; return f != nil && f != owner && f.handle != nil })
	if oldLog.path() != "" || tb.log.path() != "" {
		t.Fatal("log survived a disconnected session")
	}
	reconnected := a.forwardRuns[rule.ID]
	firstTarget := <-sessions
	a.connect(saved)
	other := a.tabs[a.active]
	defer other.close()
	until(func() bool { return other.state == tabConnected })
	if a.forwardRuns[rule.ID] != reconnected {
		t.Fatal("second tab started a duplicate listener")
	}
	second := <-sessions
	a.connect(saved)
	third := a.tabs[a.active]
	defer third.close()
	until(func() bool { return third.state == tabConnected })
	thirdClosed := (<-sessions).disconnected
	for i, tab := range []*tab{tb, other, third} {
		tt.Key(ui.Cmd, ui.Key1+ui.Key(i))
		if a.active != i || a.tabs[a.active] != tab {
			t.Fatalf("shortcut selected wrong SSH tab %d", i+1)
		}
	}
	tt.Key(ui.Cmd, ui.KeyW)
	select {
	case <-thirdClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the third tab left its SSH transport open")
	}
	if len(a.tabs) != 2 || a.tabs[0] != tb || a.tabs[1] != other {
		t.Fatal("closing one SSH tab removed another")
	}
	for i, ch := range []ssh.Channel{firstTarget, second} {
		label := fmt.Sprintf("still-connected-%d", i)
		if _, err := io.WriteString(ch, label); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for !strings.Contains(a.tabs[i].term.Text(), label) {
			if time.Now().After(deadline) {
				t.Fatalf("surviving terminal %d lost its output", i)
			}
			time.Sleep(time.Millisecond)
		}
	}
	if err := a.store.SaveSnippet(t.Context(), store.Snippet{Name: "Working directory", Body: "pwd {{option}}"}); err != nil {
		t.Fatal(err)
	}
	click("Snippets")
	click("Run in…")
	click(a.tabLabel(0))
	click("Value for option")
	tt.Type("-P")
	if a.snippets.values[0] != "-P" {
		t.Fatalf("variable %q", a.snippets.values)
	}
	click("Run in 2 sessions")
	if a.snippets.open {
		t.Fatal("batch snippet stayed open", a.snippets.err)
	}
	for _, ch := range []ssh.Channel{firstTarget, second} {
		got := make(chan string, 1)
		go func() {
			buf := make([]byte, len("pwd -P\r"))
			_, err := io.ReadFull(ch, buf)
			if err != nil {
				got <- err.Error()
				return
			}
			got <- string(buf)
		}()
		select {
		case actual := <-got:
			if actual != "pwd -P\r" {
				t.Fatalf("batch snippet %q", actual)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("batch snippet did not reach SSH channel")
		}
	}
	a.closeTab(0)
	until(func() bool { f := a.forwardRuns[rule.ID]; return f != reconnected && f.handle != nil })
	click("Port forwards")
	click("Remove")
	click("Done")
	persisted, err := a.store.ForwardRules(t.Context(), saved.ID)
	if err != nil || len(persisted) != 0 {
		t.Fatal("forward still saved", err)
	}
	second.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
	second.Close()
	until(func() bool { return other.state == tabClosed })
	if len(a.tabs) != 1 || other.retryTimer != nil || other.sess.Interrupted() {
		t.Fatal("normal logout scheduled another connection")
	}
	if h, ok := a.hostByID(saved.ID); !ok || h.ConnectionCount != 4 || h.LastConnected == 0 {
		t.Fatalf("reconnected host stats %+v", h)
	}
	a.closeTab(0)
	tt.Frame()
	if !tt.HasText("Recently connected") {
		t.Fatalf("recent hosts missing: %q", tt.Texts())
	}
}

func TestGroupEditorAndHostAssignment(t *testing.T) {
	a, tt := newTestApp(t)
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	click("Groups")
	click("New group")
	tt.Type("Engineering")
	a.grouping.draft.Username = "deploy"
	a.grouping.draft.KeyPath = "~/.ssh/work"
	click("Save group")
	if len(a.groups) != 1 {
		t.Fatal(a.grouping.err)
	}
	click("New group")
	tt.Type("API")
	click(noGroup)
	click("/ Engineering")
	click("Save group")
	click("Done")
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Type("api.internal")
	click(noGroup)
	click("/ Engineering / API")
	click("Tags")
	tt.Type("Prod, database, PROD, ")
	click("Marker color")
	click("Purple")
	click("Save")
	if len(a.hosts) != 1 || a.form.open {
		t.Fatalf("hosts %+v error %s", a.hosts, a.form.err)
	}
	h := a.hosts[0]
	if h.Tags != "Prod, database" || h.Color != "Purple" || !tt.HasText(h.Tags) {
		t.Fatalf("host markers %+v, details %q", h, tt.Texts())
	}
	e, _, err := a.groups.Route(a.hosts, h)
	if err != nil {
		t.Fatal(err)
	}
	target := a.target(e)
	if h.Username != "" || h.Auth != store.AuthGroup || target.Username != "deploy" || target.KeyPath != "~/.ssh/work" {
		t.Fatalf("saved %+v effective %+v", h, e)
	}
	if !tt.HasText("Engineering / API") || !tt.HasText("deploy@api.internal") {
		t.Fatalf("host details %q", tt.Texts())
	}
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "grouped-host.png"))
	}
	a.query = "DATABASE"
	if got := a.filteredHosts(); len(got) != 1 {
		t.Fatalf("tag search %+v", got)
	}
	a.query = "engineering"
	if got := a.filteredHosts(); len(got) != 1 {
		t.Fatalf("group search %+v", got)
	}
}

func TestCredentialLibraryUI(t *testing.T) {
	a, tt := newTestApp(t)
	posted := make(chan func(), 8)
	a.postFn = func(f func()) { posted <- f }
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	finish := func() {
		t.Helper()
		click("Save credential")
		select {
		case f := <-posted:
			f()
			tt.Frame()
		case <-time.After(4 * time.Second):
			t.Fatal("save timed out")
		}
		if a.library.err != "" {
			t.Fatal(a.library.err)
		}
	}
	click("Keys & identities")
	click("Generate Ed25519")
	tt.Type("Laptop")
	finish()
	click("Copy public key")
	if len(a.credentials) != 1 || tt.Clipboard() != a.credentials[0].PublicKey || !strings.HasPrefix(tt.Clipboard(), "ssh-ed25519 ") {
		t.Fatal("clipboard did not contain generated public key")
	}
	click("New identity")
	tt.Type("Operations")
	a.library.draft.Username = "deploy"
	click("Password")
	click("Key · Laptop")
	finish()
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "credentials.png"))
	}
	click("Done")
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Type("app.internal")
	click(hostLogin)
	click("Identity · Operations")
	click("Save")
	if len(a.hosts) != 1 || a.form.open {
		t.Fatalf("host assignment: %v", a.form.err)
	}
	h := a.hosts[0]
	if h.Auth != store.AuthCredential || h.CredentialID == "" {
		t.Fatalf("host %+v", h)
	}
	target := a.target(h)
	u, p, signer, err := target.Credential(t.Context())
	if err != nil || u != "deploy" || p != "" || signer == nil {
		t.Fatal("identity did not resolve to generated key", err)
	}
}

func TestBackupDialog(t *testing.T) {
	a, tt := newTestApp(t)
	posted := make(chan func(), 4)
	a.postFn = func(f func()) { posted <- f }
	path := filepath.Join(t.TempDir(), "portable.mgtbackup")
	h, err := a.store.Save(t.Context(), store.Host{Address: "backup.test"})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	wait := func() {
		t.Helper()
		select {
		case f := <-posted:
			f()
			tt.Frame()
		case <-time.After(6 * time.Second):
			t.Fatal("backup operation timed out")
		}
	}
	click("Backups")
	a.backup.path = path
	click("Backup password")
	tt.Type("demo password")
	click("Export backup")
	if a.backup.err == "" || a.backup.busy {
		t.Fatal("mismatched passwords were accepted")
	}
	click("Confirm password")
	tt.Type("demo password")
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "backup.png"))
	}
	click("Export backup")
	wait()
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Delete(t.Context(), h.ID); err != nil {
		t.Fatal(err)
	}
	a.reload()
	click("Backups")
	click("Restore")
	a.backup.path = path
	click("Backup password")
	tt.Type("demo password")
	click("Restore backup")
	wait()
	if len(a.hosts) != 1 || a.hosts[0].ID != h.ID {
		t.Fatal("host was not restored through the dialog")
	}
}

type testTouchID struct{ match bool }

func (*testTouchID) Available() (bool, error)                     { return true, nil }
func (b *testTouchID) Authenticate(context.Context) (bool, error) { return b.match, nil }

func TestAppLock(t *testing.T) {
	a, tt := newTestApp(t)
	secrets := a.lock.secrets
	bio := &testTouchID{}
	a.lock.biometric = bio
	posted := make(chan func(), 4)
	a.postFn = func(fn func()) { posted <- fn }
	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
			tt.Frame()
		case <-time.After(4 * time.Second):
			t.Fatal("lock operation timed out")
		}
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	password := "correct sample passphrase"
	click("Settings")
	click("App lock…")
	click("Master password")
	tt.Type(password)
	click("Confirm master password")
	tt.Type(password)
	click("Allow Touch ID")
	click("Enable lock")
	wait()
	v, err := secrets.Get(lockKey)
	if err != nil || len(v) != verifierSize+1 || strings.Contains(string(v), password) {
		t.Fatal("missing or invalid lock verifier", err)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyL)
	if !tt.HasText("MyGoTerm is locked") || tt.HasText("Hosts") {
		t.Fatal(tt.Texts())
	}
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "lock-screen.png"))
	}
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Key(ui.Cmd, ui.KeyT)
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Key(ui.Cmd, ui.KeyComma)
	if a.form.open || a.launcher.open || a.settings.open {
		t.Fatal("shortcut bypassed lock")
	}
	click("Use Touch ID")
	wait()
	if !a.lock.locked {
		t.Fatal("failed biometrics unlocked window")
	}
	click("Master password")
	tt.Type("wrong")
	click("Unlock")
	wait()
	if !a.lock.locked || !tt.HasText("Incorrect master password.") {
		t.Fatal(tt.Texts())
	}
	click("Master password")
	tt.Type(password)
	click("Unlock")
	wait()
	if a.lock.locked || !tt.HasText("Hosts") {
		t.Fatal("password did not unlock")
	}
	a.lock = applicationLock{secrets: secrets, biometric: bio}
	a.readAppLock()
	wait()
	if !a.lock.locked {
		t.Fatal("fresh launch bypassed lock")
	}
	bio.match = true
	click("Use Touch ID")
	wait()
	if a.lock.locked {
		t.Fatal("successful match did not unlock")
	}
	click("Settings")
	click("App lock…")
	click("Master password")
	tt.Type("wrong")
	click("Disable lock")
	wait()
	if a.lock.verifier == nil {
		t.Fatal("disabled without master password")
	}
	click("Master password")
	tt.Type(password)
	click("Disable lock")
	wait()
	a.readAppLock()
	wait()
	if a.lock.locked || a.lock.verifier != nil {
		t.Fatal("disabled lock survived relaunch")
	}
	if err := secrets.Set(lockKey, []byte("damaged")); err != nil {
		t.Fatal(err)
	}
	a.readAppLock()
	wait()
	if !a.lock.locked || !tt.HasText("Retry Keychain") || tt.HasText("Hosts") {
		t.Fatal("corrupt verifier exposed app", tt.Texts())
	}
}

func TestFolderSyncSettings(t *testing.T) {
	dir := t.TempDir()
	source, err := store.OpenAt(t.Context(), filepath.Join(t.TempDir(), "peer.db"), memSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if _, err := source.Save(t.Context(), store.Host{Label: "From another device", Address: "peer.example"}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.SyncFolder(t.Context(), dir, "test password"); err != nil {
		t.Fatal(err)
	}
	a, tt := newTestApp(t)
	posted := make(chan func(), 2)
	a.postFn = func(f func()) { posted <- f }
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	wait := func() {
		t.Helper()
		select {
		case f := <-posted:
			f()
			tt.Frame()
		case <-time.After(5 * time.Second):
			t.Fatal("sync timed out")
		}
	}
	click("Settings")
	click("Folder sync…")
	click("Sync folder")
	tt.Type(dir)
	click("Sync password")
	tt.Type("wrong")
	click("Sync now")
	wait()
	if len(a.hosts) != 0 || a.syncing.err == "" {
		t.Fatal("bad password accepted")
	}
	click("Sync password")
	tt.Type("test password")
	click("Sync now")
	wait()
	if len(a.hosts) != 1 || a.hosts[0].Label != "From another device" || a.syncing.err != "" || a.syncing.password != "" {
		t.Fatal("sync failed", a.syncing.err)
	}
	click("Done")
	click("Settings")
	click("Folder sync…")
	if a.syncing.dir != dir || a.syncing.password != "" {
		t.Fatal("sync settings not restored correctly")
	}
}

func TestBroadcastInput(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	t.Setenv("HISTFILE", filepath.Join(dir, "history"))
	a, tt := newTestApp(t)
	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"First shell", "Unselected shell", "Third shell"} {
		click("Local shell")
		tab := a.tabs[a.active]
		defer tab.close()
		tab.title = name
	}
	tt.Key(ui.Cmd, ui.KeyK)
	tt.Type("Broadcast input")
	tt.Key(0, ui.KeyEnter)
	click("First shell")
	click("Start broadcast")
	click("Broadcast text")
	tt.Type("MGT_BROADCAST_TEST=")
	click("Send text")
	tt.Type("received")
	tt.Key(0, ui.KeyEnter)
	if a.broadcast.text != "" {
		t.Fatal("broadcast line not submitted")
	}
	for i, tab := range a.tabs {
		path := filepath.Join(dir, fmt.Sprintf("reply-%d", i))
		tab.term.Send([]byte(fmt.Sprintf("printf '%%s' \"${MGT_BROADCAST_TEST-unset}\" > '%s'\r", path)))
		var got []byte
		for deadline := time.Now().Add(3 * time.Second); len(got) == 0; time.Sleep(time.Millisecond) {
			got, _ = os.ReadFile(path)
			if time.Now().After(deadline) {
				t.Fatal("no shell reply", i, tab.term.Text())
			}
		}
		want := "received"
		if i == 1 {
			want = "unset"
		}
		if string(got) != want {
			t.Fatalf("shell %d received %q, want %q", i, got, want)
		}
	}
	if dir := os.Getenv("MGT_FRAMES"); dir != "" {
		save(t, tt.Image(), filepath.Join(dir, "broadcast.png"))
	}
	a.closeTab(2)
	tt.Frame()
	click("Broadcast text")
	tt.Type("pending")
	click("Send line")
	if a.broadcast.text != "pending" || !strings.Contains(a.broadcast.err, "disconnected") {
		t.Fatal("stale selection accepted")
	}
	click("Stop broadcast")
	if a.broadcast.enabled || tt.HasText("Send line") {
		t.Fatal("broadcast remained active")
	}
}

func TestLocalShellLogging(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("requires local PTY recording")
	}
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	t.Setenv("HISTFILE", filepath.Join(dir, "history"))
	a, tt := newTestApp(t)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	posted := make(chan func(), 64)
	a.postFn = func(f func()) { posted <- f }
	click("Local shell")
	tab := a.tabs[a.active]
	defer tab.close()
	until := func(check func() bool) {
		t.Helper()
		deadline := time.NewTimer(4 * time.Second)
		defer deadline.Stop()
		for !check() {
			select {
			case f := <-posted:
				f()
			case <-deadline.C:
				t.Fatalf("local session timed out: %q", tab.term.Text())
			case <-time.After(5 * time.Millisecond):
			}
			tt.Frame()
		}
	}
	path := filepath.Join(dir, "session.log")
	click("Log…")
	a.logging.path = path
	click("Start logging")
	until(func() bool { return tab.log.path() == path })
	cols, rows := tab.term.Size()
	tab.term.Send([]byte("stty -echo; printf 'size='; stty size\r"))
	waitForLog := func(s string) {
		t.Helper()
		until(func() bool { v, _ := os.ReadFile(path); return strings.Contains(string(v), s) })
	}
	waitForLog(fmt.Sprintf("size=%d %d", rows, cols))
	tab.term.Send([]byte("read answer; printf 'ans=%d\\n' \"${#answer}\"\r"))
	tab.term.Send([]byte("invisible-input\r"))
	waitForLog("ans=15")
	click("Stop log")
	tab.term.Send([]byte("echo outside-log\r"))
	until(func() bool { return strings.Contains(tab.term.Text(), "outside-log") })
	click("Log…")
	a.logging.path = path
	click("Start logging")
	until(func() bool { return tab.log.path() == path })
	tab.term.Send([]byte("printf '\\033[32mfinal\\033[0m\\n'; exit\r"))
	until(func() bool { return tab.state == tabClosed })
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "\x1b[32mfinal\x1b[0m") || strings.Contains(string(data), "outside-log") || strings.Contains(string(data), "invisible-input") || tab.log.path() != "" {
		t.Fatal("session log boundaries or output incorrect", string(data), err)
	}
}

func TestCastRecording(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.cast")
	file, err := openLog(path)
	if err != nil {
		t.Fatal(err)
	}
	log := &sessionLog{onError: func(err error) { t.Error(err) }}
	if err := log.start(file, 80, 24); err != nil {
		t.Fatal(err)
	}
	defer log.stop()
	ch := []byte("终")
	log.output(ch[:1])
	log.output(append(ch[1:], 27, '[', 'm'))
	log.resize(90, 32)
	log.resize(90, 32)
	log.output(ch[:2])
	if err := log.stop(); err != nil {
		t.Fatal(err)
	}
	if f, err := openLog(path); !errors.Is(err, os.ErrExist) {
		if f != nil {
			f.Close()
		}
		t.Fatalf("existing cast accepted: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var header map[string]int
	if len(lines) != 4 || json.Unmarshal([]byte(lines[0]), &header) != nil || header["version"] != 2 || header["width"] != 80 || header["height"] != 24 {
		t.Fatalf("unexpected cast: %s", data)
	}
	previous := 0.0
	for i, want := range [][2]string{{"o", "终\x1b[m"}, {"r", "90x32"}, {"o", "�"}} {
		var event []any
		if json.Unmarshal([]byte(lines[i+1]), &event) != nil || len(event) != 3 || event[1] != want[0] || event[2] != want[1] {
			t.Fatalf("bad event: %s", lines[i+1])
		}
		elapsed, ok := event[0].(float64)
		if !ok || elapsed < previous {
			t.Fatalf("bad timestamp: %v", event[0])
		}
		previous = elapsed
	}
}

func TestAgentHostForm(t *testing.T) {
	a, tt := newTestApp(t)
	h, err := a.store.Save(t.Context(), store.Host{Address: "server.example", Auth: store.AuthPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err = a.store.SetSecret(h.ID, "previous password", ""); err != nil {
		t.Fatal(err)
	}
	a.reload()
	a.editHost(h)
	tt.Frame()
	for _, label := range []string{"SSH Agent", "Save"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	if a.form.open || len(a.hosts) != 1 || a.hosts[0].Auth != store.AuthAgent || a.store.Secret(h.ID) != "" {
		t.Fatalf("agent host did not save: %+v %s", a.hosts, a.form.err)
	}
	h = a.hosts[0]
	target := a.target(h)
	if !target.RequireAgent || target.Password != "" || target.KeyPath != "" {
		t.Fatal("wrong agent target")
	}
	a.editHost(h)
	tt.Frame()
	if a.form.auth != formAgent || tt.HasText("Key file") || tt.HasText("Passphrase") {
		t.Fatal("agent mode did not reopen")
	}
}

type failingHostKeychain struct {
	memSecrets
	denyWrite bool
}

func (s *failingHostKeychain) Set(k string, v []byte) error {
	if s.denyWrite {
		return os.ErrPermission
	}
	return s.memSecrets.Set(k, v)
}

func TestRetryHostFormAfterKeychainFailure(t *testing.T) {
	a, tt := newTestApp(t)
	keys := &failingHostKeychain{memSecrets: memSecrets{}, denyWrite: true}
	db, err := store.OpenAt(t.Context(), filepath.Join(t.TempDir(), "retry.db"), keys)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a.store = db
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Type("server.example")
	a.form.secret = "fixture secret"
	if err := tt.Click("Save & Connect"); err != nil {
		t.Fatal(err)
	}
	hosts, err := db.Hosts(t.Context())
	if err != nil || len(hosts) != 0 || !a.form.open || a.form.err == "" || len(a.tabs) != 0 {
		t.Fatalf("form or connection advanced on failure: %v", err)
	}
	keys.denyWrite = false
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	hosts, err = db.Hosts(t.Context())
	if err != nil || a.form.open || len(hosts) != 1 || db.Secret(hosts[0].ID) != "fixture secret" {
		t.Fatal("retry did not create one complete host", err)
	}
}

func TestVaultGridListAndGroupDrillDown(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()
	bastion, err := a.store.Save(ctx, store.Host{Label: "bastion", Address: "1.2.3.4", Username: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	prod, err := a.store.SaveGroup(ctx, store.Group{Name: "Production", Username: "deploy", JumpID: bastion.ID})
	if err != nil {
		t.Fatal(err)
	}
	aws, err := a.store.SaveGroup(ctx, store.Group{Name: "Tokyo AWS", Parent: prod.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.Save(ctx, store.Host{Label: "api-01", Address: "10.0.0.10", GroupID: aws.ID, Auth: store.AuthGroup}); err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt.Frame()

	if a.vaultListMode {
		t.Fatal("Vault should default to Grid card mode")
	}
	if err := tt.Click("List view"); err != nil {
		t.Fatal(err)
	}
	if !a.vaultListMode {
		t.Fatal("List view button did not switch to list mode")
	}
	if err := tt.Click("Grid view"); err != nil {
		t.Fatal(err)
	}
	if a.vaultListMode {
		t.Fatal("Grid view button did not return to grid mode")
	}

	// Clicking a group in the sidebar navigates into it, showing Defaults bar, subgroup chip, and descendant hosts.
	if err := tt.Click("Group Production"); err != nil {
		t.Fatal(err)
	}
	if a.vaultSection != prod.ID || !tt.HasText("Defaults:") || !tt.HasText("Tokyo AWS") || !tt.HasText("api-01") {
		t.Fatalf("group navigation failed: section=%q texts=%q", a.vaultSection, tt.Texts())
	}

	// Clicking a subgroup chip drills into the child group.
	if err := tt.Click("Folder Tokyo AWS"); err != nil {
		t.Fatal(err)
	}
	if a.vaultSection != aws.ID {
		t.Fatalf("subgroup drill-down failed: section=%q", a.vaultSection)
	}

	// Clicking a host opens the Inspector, and Close inspector dismisses it.
	if err := tt.Click("api-01"); err != nil {
		t.Fatal(err)
	}
	if a.selected == "" || !tt.HasText("Address") {
		t.Fatalf("host inspector did not open: selected=%q texts=%q", a.selected, tt.Texts())
	}
	if err := tt.Click("Close inspector"); err != nil {
		t.Fatal(err)
	}
	if a.selected != "" {
		t.Fatalf("inspector did not close: selected=%q", a.selected)
	}

	// Clicking breadcrumb All Hosts returns to the Vault root.
	if err := tt.Click("All Hosts"); err != nil {
		t.Fatal(err)
	}
	if a.vaultSection != "" {
		t.Fatalf("breadcrumb did not return to root: section=%q", a.vaultSection)
	}
}

func TestSidebarAutoCollapseAndToggle(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	a, tt := newTestApp(t)
	tt.Frame()
	if a.sidebarHidden {
		t.Fatal("sidebar should be visible in Vault by default")
	}
	if err := tt.Click("Local shell"); err != nil {
		t.Fatal(err)
	}
	tb := a.tabs[0]
	defer tb.close()
	if !a.sidebarHidden {
		t.Fatal("sidebar should auto-collapse when opening a terminal tab")
	}
	tt.Key(ui.Cmd, ui.KeyBackslash)
	if a.sidebarHidden {
		t.Fatal("Cmd+\\ did not reveal sidebar")
	}
	tt.Key(ui.Cmd, ui.KeyBackslash)
	if !a.sidebarHidden {
		t.Fatal("Cmd+\\ did not hide sidebar again")
	}
	if err := tt.Click("Vault"); err != nil {
		t.Fatal(err)
	}
	if a.active != -1 || a.sidebarHidden {
		t.Fatalf("returning to Vault did not reopen sidebar: active=%d hidden=%v", a.active, a.sidebarHidden)
	}
}
