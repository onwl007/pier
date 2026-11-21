package app

import (
	"context"
	"testing"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

func TestVaultStandalonePortForwardsManager(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()

	dbHost, err := a.store.Save(ctx, store.Host{Label: "prod-db", Address: "10.0.1.20", Username: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	webHost, err := a.store.Save(ctx, store.Host{Label: "prod-web", Address: "10.0.1.10", Username: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	// Navigate to Vault Port Forwards section.
	a.selectVaultSection("forwards")
	tt.Frame()
	if !tt.HasText("No saved port-forwarding rules yet.") {
		t.Fatalf("expected empty vault forwards state: %q", tt.Texts())
	}

	// Create a new Local (-L) forward directly from Vault without opening any terminal tab!
	if err := tt.Click("New forward"); err != nil {
		t.Fatal(err)
	}
	if !a.forwarding.open || !a.forwarding.standalone {
		t.Fatal("expected standalone forward modal open")
	}
	a.forwarding.draft.Listen = "127.0.0.1:15432"
	a.forwarding.draft.Destination = "127.0.0.1:5432"
	a.forwarding.draft.AutoStart = true
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	if a.forwarding.open {
		t.Fatalf("expected forward modal closed after save, err=%q", a.forwarding.err)
	}
	if len(a.savedForwards) != 1 || a.savedForwards[0].HostID != dbHost.ID || a.savedForwards[0].Listen != "127.0.0.1:15432" {
		t.Fatalf("unexpected saved forward: %+v", a.savedForwards)
	}

	// Create a second SOCKS5 (-D) forward on prod-web via Chinese UI to verify canonical direction save!
	tt.SetLocale("zh-Hans")
	a.locale = "zh-Hans"
	tt.Frame()
	if err := tt.Click("新建转发"); err != nil {
		t.Fatal(err)
	}
	a.forwarding.hostLabel = a.forwardHostLabel(webHost.ID)
	a.forwarding.directionLabel = "动态 SOCKS5 (-D)"
	a.forwarding.draft.Direction = "Dynamic"
	a.forwarding.draft.Listen = "127.0.0.1:1080"
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	if len(a.savedForwards) != 2 {
		t.Fatalf("expected 2 saved forwards, got %+v", a.savedForwards)
	}
	var socksRule store.ForwardRule
	for _, r := range a.savedForwards {
		if r.HostID == webHost.ID {
			socksRule = r
		}
	}
	if socksRule.Direction != "Dynamic" || socksRule.Destination != "" {
		t.Fatalf("expected canonical Dynamic rule, got %+v", socksRule)
	}

	// Filter by SOCKS5 (-D): only prod-web rule shows.
	if err := tt.Click("Filter 动态 SOCKS5 (-D)"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("127.0.0.1:1080 (SOCKS5)") || tt.HasText("127.0.0.1:15432 → 127.0.0.1:5432") {
		t.Fatalf("direction filter failed: %q", tt.Texts())
	}

	// Simulate an active running tunnel and verify Active badge, Copy address, and Stop all!
	canceled := false
	a.forwardRuns = map[string]*activeForward{
		socksRule.ID: {
			cancel: context.CancelFunc(func() { canceled = true }),
			handle: &sshx.Forward{Address: "127.0.0.1:1080"},
		},
	}
	tt.Frame()
	if !tt.HasText("1 运行中") || !tt.HasText("监听中 · 127.0.0.1:1080") {
		t.Fatalf("expected active tunnel indicator: %q", tt.Texts())
	}
	if err := tt.Click("复制地址"); err != nil {
		t.Fatal(err)
	}
	if got := tt.Clipboard(); got != "127.0.0.1:1080" {
		t.Fatalf("expected copied address 127.0.0.1:1080, got %q", got)
	}
	if err := tt.Click("全部停止"); err != nil {
		t.Fatal(err)
	}
	if !canceled {
		t.Fatal("expected Stop all to cancel active forward")
	}

	// Edit SOCKS5 rule listen port directly from Vault.
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	a.forwarding.draft.Listen = "127.0.0.1:1081"
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("127.0.0.1:1081 (SOCKS5)") {
		t.Fatalf("expected edited listen address 127.0.0.1:1081: %q", tt.Texts())
	}

	// Delete rule directly from Vault.
	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	if len(a.savedForwards) != 1 {
		t.Fatalf("expected 1 forward remaining after delete, got %d", len(a.savedForwards))
	}
}
