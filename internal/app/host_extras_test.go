package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mygoterm/internal/store"
)

func TestHostExtrasFormInspectorProbeAndSSHConfigExport(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()

	posted := make(chan func(), 16)
	a.postFn = func(fn func()) { posted <- fn }
	drain := func() {
		t.Helper()
		deadline := time.NewTimer(2 * time.Second)
		defer deadline.Stop()
		select {
		case fn := <-posted:
			fn()
			tt.Frame()
		case <-deadline.C:
			t.Fatal("timed out waiting for probe callback")
		}
	}

	bastion, err := a.store.Save(ctx, store.Host{Label: "jump-01", Address: "203.0.113.10", Username: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	// Create a new host with StartupCommand, Env, Notes, and JumpID.
	a.newHost()
	a.form.label = "api-edge"
	a.form.address = "10.0.5.12"
	a.form.port = "2222"
	a.form.username = "deploy"
	a.form.auth = formKey
	a.form.keyPath = "~/.ssh/prod_ed25519"
	a.form.startupCommand = "cd /srv/api && tmux attach || tmux"
	a.form.env = "APP_ENV=prod\nLANG=en_US.UTF-8"
	a.form.notes = "Main API gateway. Maintenance window Sunday 02:00 UTC."
	if !a.saveHost() {
		t.Fatalf("saveHost failed: %s", a.form.err)
	}
	a.form.open = false

	// Attach jump host so SSH config export includes ProxyJump.
	h, ok := a.hostByID(a.selected)
	if !ok {
		t.Fatal("saved host not selected")
	}
	h.JumpID = bastion.ID
	if _, err := a.store.Save(ctx, h); err != nil {
		t.Fatal(err)
	}
	a.reload()
	a.selected = h.ID
	tt.Frame()

	// Inspector renders StartupCommand, Env count, and Notes.
	for _, want := range []string{"cd /srv/api && tmux attach || tmux", "2 variables", "Main API gateway. Maintenance window Sunday 02:00 UTC."} {
		if !tt.HasText(want) {
			t.Fatalf("Inspector missing %q in %q", want, tt.Texts())
		}
	}

	// Copy OpenSSH config snippet.
	if err := tt.Click("Copy SSH config"); err != nil {
		t.Fatal(err)
	}
	clip := tt.Clipboard()
	for _, want := range []string{
		"Host api-edge",
		"HostName 10.0.5.12",
		"Port 2222",
		"User deploy",
		"IdentityFile ~/.ssh/prod_ed25519",
		"ProxyJump ops@203.0.113.10",
	} {
		if !strings.Contains(clip, want) {
			t.Fatalf("SSH config snippet missing %q:\n%s", want, clip)
		}
	}

	// Probe host latency (reachable case -> green 18 ms pill).
	var probedAddr string
	a.probeFn = func(_ context.Context, addr string, _ int, _ string) (time.Duration, error) {
		probedAddr = addr
		return 18 * time.Millisecond, nil
	}
	if err := tt.Click("Ping"); err != nil {
		t.Fatal(err)
	}
	drain()
	// Because api-edge routes through bastion, probe targets bastion's address!
	if probedAddr != "203.0.113.10" {
		t.Fatalf("expected probe to target first-hop jump 203.0.113.10, got %q", probedAddr)
	}
	if !tt.HasText("18 ms") {
		t.Fatalf("expected 18 ms latency badge: %q", tt.Texts())
	}

	// Probe unreachable case in Chinese locale -> "不可达".
	tt.SetLocale("zh-Hans")
	a.locale = "zh-Hans"
	a.probeFn = func(_ context.Context, _ string, _ int, _ string) (time.Duration, error) {
		return 0, errors.New("connection refused")
	}
	tt.Frame()
	if err := tt.Click("测速"); err != nil {
		t.Fatal(err)
	}
	drain()
	if !tt.HasText("不可达") || !tt.HasText("2 个环境变量") || !tt.HasText("主机备注") {
		t.Fatalf("expected Chinese unreachable & extras in Inspector: %q", tt.Texts())
	}
}
