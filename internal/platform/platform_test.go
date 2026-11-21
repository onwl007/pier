package platform

import (
	"runtime"
	"testing"
)

func TestCurrentPlatformCapabilities(t *testing.T) {
	p := Current()
	caps := p.Caps()
	if caps.Name == "" {
		t.Fatal("platform capabilities Name must not be empty")
	}
	switch runtime.GOOS {
	case "darwin":
		if caps.Name != "macos" || caps.ModKey != "⌘" || caps.Keychain != KeychainMacOS {
			t.Fatalf("unexpected macOS capabilities: %+v", caps)
		}
		if !caps.LocalShell || !caps.SSHConfigImport || !caps.AutoUpdater || !caps.DesktopWindow || caps.TouchFirst {
			t.Fatalf("unexpected macOS feature flags: %+v", caps)
		}
		if p.LocalShell() == nil || p.Updater() == nil {
			t.Fatal("expected macOS LocalShell and Updater providers")
		}
	case "windows", "linux":
		if caps.ModKey != "Ctrl+" || caps.Keychain != KeychainSystem || !caps.LocalShell {
			t.Fatalf("unexpected desktop capabilities: %+v", caps)
		}
	}
}
