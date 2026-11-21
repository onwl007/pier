package app

import (
	"bytes"
	"testing"

	"mygoterm/internal/store"
)

func TestResponsiveCompactVaultDrawerInspectorAndSFTP(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()

	prod, err := a.store.SaveGroup(ctx, store.Group{Name: "Prod"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := a.store.Save(ctx, store.Host{Label: "edge-01", Address: "10.0.0.1", GroupID: prod.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	// Switch to phone-sized viewport (390x844).
	tt.SetSize(390, 844)
	tt.Frame()

	// Sidebar is NOT docked inline on compact viewport; clicking Show sidebar opens mobile drawer.
	if a.mobileDrawer {
		t.Fatal("mobile drawer should start closed")
	}
	if err := tt.Click("Show sidebar"); err != nil {
		t.Fatalf("expected Show sidebar button in compact mode: %v", err)
	}
	if !a.mobileDrawer {
		t.Fatal("expected mobile drawer opened")
	}
	// Clicking a navigation item inside the drawer auto-closes it.
	if err := tt.Click("Recent"); err != nil {
		t.Fatalf("clicking Recent in mobile drawer failed: %v", err)
	}
	if a.mobileDrawer {
		t.Fatal("expected mobile drawer auto-closed after navigation")
	}
	a.selectVaultSection("")
	tt.Frame()

	// Clicking a host opens the mobile Inspector modal instead of splitting narrow width.
	if err := tt.Click("edge-01"); err != nil {
		t.Fatalf("clicking host card failed: %v", err)
	}
	if !a.mobileInspector || !tt.HasText("Connect") {
		t.Fatalf("expected mobile inspector modal open: open=%v texts=%q", a.mobileInspector, tt.Texts())
	}
	if err := tt.Click("Close inspector"); err != nil {
		t.Fatalf("closing mobile inspector failed: %v", err)
	}
	if a.mobileInspector || a.selected != "" {
		t.Fatalf("expected inspector closed and selection cleared: open=%v sel=%q", a.mobileInspector, a.selected)
	}

	// Compact SFTP switches to single-pane segmented Local / Remote view.
	tb := a.newTab()
	tb.host = h
	tb.state = tabConnected
	tb.files = &fileBrowser{
		visible: true,
		local:   filePane{dir: "/local", input: "/local", entries: []fileEntry{{name: "local.txt", size: 12, mode: 0o644}}},
		remote:  filePane{dir: "/remote", input: "/remote", entries: []fileEntry{{name: "remote.txt", size: 24, mode: 0o644}}},
	}
	tt.Frame()
	if !tt.HasText("local.txt") || tt.HasText("remote.txt") {
		t.Fatalf("compact SFTP should show only Local pane initially: %q", tt.Texts())
	}
	if err := tt.Click("Remote"); err != nil {
		t.Fatalf("switching compact SFTP to Remote failed: %v", err)
	}
	if !tt.HasText("remote.txt") || tt.HasText("local.txt") {
		t.Fatalf("compact SFTP should show only Remote pane after switch: %q", tt.Texts())
	}
}

func TestTerminalExtraKeysAccessoryBar(t *testing.T) {
	a, tt := newTestApp(t)
	var sent [][]byte
	a.extraKeysSendFn = func(_ *tab, data []byte) {
		sent = append(sent, bytes.Clone(data))
	}

	tb := a.newTab()
	tb.host = store.Host{Label: "web", Address: "10.0.0.5"}
	tb.state = tabConnected

	// Wide desktop: extra keys hidden by default, toggleable via Keys toolbar button.
	tt.SetSize(1100, 720)
	tt.Frame()
	if tt.HasText("ESC") {
		t.Fatal("extra keys bar should be hidden by default on wide desktop")
	}
	if err := tt.Click("Keys"); err != nil {
		t.Fatalf("clicking Keys toggle failed: %v", err)
	}
	if !tt.HasText("ESC") || !tt.HasText("TAB") || !tt.HasText("Ctrl") {
		t.Fatalf("expected extra keys bar visible after toggle: %q", tt.Texts())
	}

	// Click ESC, TAB, Up arrow, and Ctrl -> ^C.
	for _, label := range []string{"Key ESC", "Key TAB", "Key ↑"} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q failed: %v", label, err)
		}
	}
	if err := tt.Click("Key Ctrl"); err != nil {
		t.Fatal(err)
	}
	if !a.extraCtrl || !tt.HasText("^C") {
		t.Fatalf("expected sticky Ctrl active and ^C chip shown: ctrl=%v texts=%q", a.extraCtrl, tt.Texts())
	}
	if err := tt.Click("Key ^C"); err != nil {
		t.Fatal(err)
	}
	if a.extraCtrl {
		t.Fatal("expected sticky Ctrl auto-cleared after sending ^C")
	}

	want := [][]byte{{0x1b}, {'\t'}, []byte("\x1b[A"), {0x03}}
	if len(sent) != len(want) {
		t.Fatalf("sent %d sequences (%x), want %d (%x)", len(sent), sent, len(want), want)
	}
	for i := range want {
		if !bytes.Equal(sent[i], want[i]) {
			t.Fatalf("seq[%d] = %x, want %x", i, sent[i], want[i])
		}
	}

	// Sticky Alt + pipe symbol sends ESC + '|'.
	sent = nil
	if err := tt.Click("Key Alt"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Key |"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || !bytes.Equal(sent[0], []byte{0x1b, '|'}) || a.extraAlt {
		t.Fatalf("expected ESC+| and Alt cleared, got %x alt=%v", sent, a.extraAlt)
	}

	// Auto-shown on compact mobile width when override is cleared.
	a.extraKeysOverride = nil
	tt.SetSize(390, 844)
	tt.Frame()
	if !tt.HasText("ESC") {
		t.Fatal("expected extra keys bar auto-shown on compact mobile viewport")
	}
}
