package app

import (
	"testing"

	"mygoterm/internal/platform"
	"mygoterm/internal/store"
)

type fakePlatform struct {
	caps    platform.Capabilities
	updater platform.Updater
}

func (f fakePlatform) Caps() platform.Capabilities                 { return f.caps }
func (f fakePlatform) Biometric() (platform.BiometricAuth, error)  { return nil, nil }
func (f fakePlatform) LocalShell() platform.LocalShellProvider     { return nil }
func (f fakePlatform) Updater() platform.Updater                   { return f.updater }

func TestPlatformCapabilitiesMobileVsDesktop(t *testing.T) {
	a, tt := newTestApp(t)

	// Simulate iOS/Android mobile capabilities on the same test host!
	a.plat = fakePlatform{
		caps: platform.Capabilities{
			Name:            "ios",
			LocalShell:      false,
			SSHConfigImport: false,
			AutoUpdater:     false,
			FolderSync:      false,
			DesktopWindow:   false,
			TouchFirst:      true,
			ModKey:          "",
			Keychain:        platform.KeychainSystem,
		},
	}
	tt.SetSize(1100, 700)
	tt.Frame()

	// Mobile hides desktop-only affordances: Local shell, Import ~/.ssh/config…, Folder sync.
	for _, hidden := range []string{"Local shell", "Import ~/.ssh/config…", "Folder sync"} {
		if tt.HasText(hidden) {
			t.Fatalf("mobile capability should hide %q, found in %q", hidden, tt.Texts())
		}
	}

	// Command palette omits desktop-only commands (Local shell, Import SSH config, Check for updates).
	a.commandPalette()
	tt.Frame()
	for _, hidden := range []string{"Local shell", "Import SSH config", "Check for updates"} {
		if tt.HasText(hidden) {
			t.Fatalf("mobile command palette should hide %q, found in %q", hidden, tt.Texts())
		}
	}
	a.launcher.open = false

	// Settings omits Local shell and Folder sync on mobile.
	a.openSettings()
	tt.Frame()
	if tt.HasText("Local shell") || tt.HasText("Folder sync…") {
		t.Fatalf("mobile settings should hide Local shell and Folder sync: %q", tt.Texts())
	}
	a.settings.open = false

	// TouchFirst enables terminal extra-keys bar automatically even on wide tablet screen!
	tb := a.newTab()
	tb.host = store.Host{Label: "prod", Address: "10.0.0.2"}
	tb.state = tabConnected
	tt.Frame()
	if !tt.HasText("ESC") || !tt.HasText("TAB") || !tt.HasText("Ctrl") {
		t.Fatalf("expected extra keys bar auto-enabled on TouchFirst platform: %q", tt.Texts())
	}
	a.closeTab(0)

	// Guard: localShell() is a safe no-op when LocalShell capability is false.
	a.localShell()
	if len(a.tabs) != 0 {
		t.Fatalf("localShell should not open a tab when capability is false, got %d tabs", len(a.tabs))
	}

	// Simulate Windows desktop capabilities: Ctrl+ shortcuts and "system keychain" copy.
	a.plat = fakePlatform{
		caps: platform.Capabilities{
			Name:            "windows",
			LocalShell:      true,
			SSHConfigImport: true,
			AutoUpdater:     true,
			FolderSync:      true,
			DesktopWindow:   true,
			TouchFirst:      false,
			ModKey:          "Ctrl+",
			Keychain:        platform.KeychainSystem,
		},
	}
	tt.Frame()
	if !tt.HasText("Ctrl+K") {
		t.Fatalf("expected Windows Ctrl+K command palette shortcut, got %q", tt.Texts())
	}
	a.openCredentials()
	tt.Frame()
	if !tt.HasText("Manage SSH private keys and reusable login profiles in the system keychain.") {
		t.Fatalf("expected system keychain copy on Windows: %q", tt.Texts())
	}
}
