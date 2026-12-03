package app

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"pier/internal/store"
)

func TestTabCapsuleMotionParameters(t *testing.T) {
	// Desktop pointer vs keyboard vs compact durations.
	var desktopMouse, desktopKbd, mobileDur time.Duration
	desktopTester := ui.NewTester(func(c *ui.Context) {
		desktopMouse = capsuleDuration(c, false)
		desktopKbd = capsuleDuration(c, true)
	}, 1100, 700)
	desktopTester.Frame()

	compactTester := ui.NewTester(func(c *ui.Context) {
		mobileDur = capsuleDuration(c, false)
	}, 420, 760)
	compactTester.Frame()

	if mobileDur < 400*time.Millisecond || mobileDur > 450*time.Millisecond {
		t.Fatalf("mobile capsule duration = %v, want 400-450ms", mobileDur)
	}
	if desktopMouse >= mobileDur || desktopMouse < 250*time.Millisecond {
		t.Fatalf("desktop pointer duration = %v, want ~2/3 of mobile (%v)", desktopMouse, mobileDur)
	}
	if desktopKbd >= desktopMouse || desktopKbd < 150*time.Millisecond {
		t.Fatalf("desktop keyboard duration = %v, want shorter than pointer (%v)", desktopKbd, desktopMouse)
	}

	// Leading edge moves faster with 0 delay; trailing edge follows with delay.
	lRight, rRight := capsuleEdgeAnims(desktopMouse, 1)
	if rRight.Delay != 0 || lRight.Delay <= 0 || rRight.Duration >= lRight.Duration+lRight.Delay {
		t.Fatalf("rightward edge anims not staggered: left=%+v right=%+v", lRight, rRight)
	}
	lLeft, rLeft := capsuleEdgeAnims(desktopMouse, -1)
	if lLeft.Delay != 0 || rLeft.Delay <= 0 || lLeft.Duration >= rLeft.Duration+rLeft.Delay {
		t.Fatalf("leftward edge anims not staggered: left=%+v right=%+v", lLeft, rLeft)
	}
}

func TestTabBarContinuitySwitchInterruptAndReduceMotion(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "anim.db"))
	a.tabs = []*tab{
		{id: 1, host: store.Host{Label: "a", Address: "10.0.0.1"}, state: tabConnected},
		{id: 2, host: store.Host{Label: "very-long-production-cluster-gateway-hostname-01", Address: "10.0.0.2"}, state: tabConnected},
		{id: 3, host: store.Host{Label: "db", Address: "10.0.0.3"}, state: tabConnected},
	}
	a.active = -1
	tt.Frame()
	tt.Frame()

	// Click first session tab (rightward move).
	if err := tt.Click("a"); err != nil {
		t.Fatalf("click first tab: %v", err)
	}
	if a.active != 0 || a.tabAnimDir != 1 || a.tabAnimKeyboard {
		t.Fatalf("after clicking tab 0: active=%d dir=%d kbd=%v", a.active, a.tabAnimDir, a.tabAnimKeyboard)
	}

	// Rapidly interrupt mid-flight to last tab, then back to Vault.
	if err := tt.Click("db"); err != nil {
		t.Fatalf("click last tab mid-animation: %v", err)
	}
	if a.active != 2 || a.tabAnimDir != 1 {
		t.Fatalf("after clicking tab 2: active=%d dir=%d", a.active, a.tabAnimDir)
	}
	if err := tt.Click("Vault"); err != nil {
		t.Fatalf("click Vault mid-animation: %v", err)
	}
	if a.active != -1 || a.tabAnimDir != -1 {
		t.Fatalf("after clicking Vault: active=%d dir=%d", a.active, a.tabAnimDir)
	}

	// Keyboard shortcut switch shortens duration and sets keyboard flag.
	tt.Key(ui.Cmd, ui.Key2)
	if a.active != 1 || !a.tabAnimKeyboard || a.tabAnimDir != 1 {
		t.Fatalf("after Cmd+2: active=%d dir=%d kbd=%v", a.active, a.tabAnimDir, a.tabAnimKeyboard)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.KeyBracketLeft)
	if a.active != 0 || !a.tabAnimKeyboard || a.tabAnimDir != -1 {
		t.Fatalf("after Cmd+Shift+[: active=%d dir=%d kbd=%v", a.active, a.tabAnimDir, a.tabAnimKeyboard)
	}

	// Reduced motion mode: switching remains functional and renders cleanly.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click("db"); err != nil {
		t.Fatalf("click tab under ReduceMotion: %v", err)
	}
	tt.Frame()
	if a.active != 2 {
		t.Fatalf("active=%d under ReduceMotion, want 2", a.active)
	}

	// Close last tab and first tab cleanly.
	a.closeTab(2)
	tt.Frame()
	a.closeTab(0)
	tt.Frame()
	if len(a.tabs) != 1 {
		t.Fatalf("expected 1 remaining tab, got %d", len(a.tabs))
	}

	// Resize across desktop/compact breakpoint (static exemption).
	tt.SetSize(480, 760)
	tt.Frame()
	if !a.lastTabBarCompact {
		t.Fatal("expected compact tabbar state after resizing below breakpoint")
	}
	tt.SetSize(1100, 700)
	tt.Frame()
	if a.lastTabBarCompact {
		t.Fatal("expected desktop tabbar state after resizing above breakpoint")
	}
}
