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

func TestSidebarContinuityCapsuleGroupsAndReduceMotion(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "sidebar-anim.db"))
	ctx := t.Context()
	parent, err := a.store.SaveGroup(ctx, store.Group{Name: "Prod"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := a.store.SaveGroup(ctx, store.Group{Name: "US-East", Parent: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt.Frame()
	tt.Frame()

	// Downward navigation: Hosts (0) -> Proxies (5).
	if err := tt.Click("Proxies"); err != nil {
		t.Fatalf("click Proxies: %v", err)
	}
	if a.vaultSection != "proxies" || a.sidebarAnimDir != 1 {
		t.Fatalf("after clicking Proxies: section=%q dir=%d", a.vaultSection, a.sidebarAnimDir)
	}

	// Mid-flight interruption upward: Proxies (5) -> Recent (1) -> Keychain (2).
	if err := tt.Click("Recent"); err != nil {
		t.Fatalf("click Recent mid-flight: %v", err)
	}
	if a.vaultSection != "recent" || a.sidebarAnimDir != -1 {
		t.Fatalf("after clicking Recent: section=%q dir=%d", a.vaultSection, a.sidebarAnimDir)
	}
	if err := tt.Click("Keys & identities"); err != nil {
		t.Fatalf("click Keychain mid-flight: %v", err)
	}
	if a.vaultSection != "keychain" || a.sidebarAnimDir != 1 {
		t.Fatalf("after clicking Keychain: section=%q dir=%d", a.vaultSection, a.sidebarAnimDir)
	}

	// Expand parent group, select child group, then collapse parent (must hide pill safely).
	if err := tt.Click("Toggle Prod"); err != nil {
		t.Fatalf("expand Prod group: %v", err)
	}
	tt.Frame()
	if err := tt.Click("Group US-East"); err != nil {
		t.Fatalf("click child group: %v", err)
	}
	if a.vaultSection != child.ID || !a.isGroupVisibleInSidebar(child.ID) {
		t.Fatalf("expected child group active & visible: section=%q", a.vaultSection)
	}
	if err := tt.Click("Toggle Prod"); err != nil {
		t.Fatalf("collapse Prod group: %v", err)
	}
	tt.Frame()
	if a.isGroupVisibleInSidebar(child.ID) {
		t.Fatal("child group should not be reported visible when parent is collapsed")
	}

	// Reduced motion & compact mobile drawer static exemption.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click("Hosts"); err != nil {
		t.Fatalf("click Hosts under ReduceMotion: %v", err)
	}
	tt.Frame()
	if a.vaultSection != "" {
		t.Fatalf("expected Hosts section under ReduceMotion, got %q", a.vaultSection)
	}

	tt.SetSize(480, 760)
	tt.Frame()
	a.mobileDrawer = true
	tt.Frame()
	if !a.lastSidebarCompact {
		t.Fatal("expected compact sidebar state after resizing below breakpoint")
	}
	tt.SetSize(1100, 700)
	a.mobileDrawer = false
	tt.Frame()
	if a.lastSidebarCompact {
		t.Fatal("expected desktop sidebar state after resizing above breakpoint")
	}
}

func TestVaultGridListReflowAndBucketCollapse(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "reflow-anim.db"))
	ctx := t.Context()
	g, err := a.store.SaveGroup(ctx, store.Group{Name: "Edge"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []store.Host{
		{Label: "web-1", Address: "10.0.1.1", GroupID: g.ID},
		{Label: "web-2", Address: "10.0.1.2", GroupID: g.ID},
		{Label: "db-1", Address: "10.0.2.1"},
	} {
		if _, err := a.store.SaveHostWithSecret(ctx, h, nil); err != nil {
			t.Fatal(err)
		}
	}
	a.reload()
	tt.Frame()
	tt.Frame()

	// Switch Grid -> List -> Grid rapidly.
	if err := tt.Click("List view"); err != nil {
		t.Fatalf("switch to list view: %v", err)
	}
	if !a.vaultListMode || a.viewModeAnimDir != 1 {
		t.Fatalf("expected list mode dir=1, got list=%v dir=%d", a.vaultListMode, a.viewModeAnimDir)
	}
	if err := tt.Click("Grid view"); err != nil {
		t.Fatalf("switch back to grid view mid-flight: %v", err)
	}
	if a.vaultListMode || a.viewModeAnimDir != -1 {
		t.Fatalf("expected grid mode dir=-1, got list=%v dir=%d", a.vaultListMode, a.viewModeAnimDir)
	}

	// Collapse and expand group bucket.
	if err := tt.Click("Toggle Edge"); err != nil {
		t.Fatalf("collapse Edge bucket: %v", err)
	}
	if !a.collapsedBuckets[g.ID] {
		t.Fatal("expected Edge bucket collapsed")
	}
	if err := tt.Click("Toggle Edge"); err != nil {
		t.Fatalf("expand Edge bucket: %v", err)
	}
	if a.collapsedBuckets[g.ID] {
		t.Fatal("expected Edge bucket expanded")
	}

	// Static exemption on resize across column counts & ReduceMotion.
	tt.SetSize(640, 700)
	tt.Frame()
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click("List view"); err != nil {
		t.Fatalf("switch to list view under ReduceMotion: %v", err)
	}
	tt.Frame()
}

func TestHostInspectorExpansionAndSwitch(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "inspector-anim.db"))
	ctx := t.Context()
	h1, err := a.store.SaveHostWithSecret(ctx, store.Host{Label: "alpha", Address: "10.0.3.1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := a.store.SaveHostWithSecret(ctx, store.Host{Label: "beta", Address: "10.0.3.2"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt.Frame()

	// Desktop: open inspector for alpha, immediately switch to beta mid-transition, then close.
	if err := tt.Click("alpha"); err != nil {
		t.Fatalf("select alpha: %v", err)
	}
	if a.selected != h1.ID {
		t.Fatalf("expected alpha selected, got %q", a.selected)
	}
	if err := tt.Click("beta"); err != nil {
		t.Fatalf("switch to beta mid-transition: %v", err)
	}
	if a.selected != h2.ID {
		t.Fatalf("expected beta selected, got %q", a.selected)
	}
	if err := tt.Click(a.msg(nil).InspClose()); err != nil {
		t.Fatalf("close inspector: %v", err)
	}
	if a.selected != "" {
		t.Fatalf("expected inspector closed, got selected=%q", a.selected)
	}

	// Compact/mobile: tap host opens sheet modal, ReduceMotion stays functional.
	tt.SetSize(480, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if err := tt.Click("alpha"); err != nil {
		t.Fatalf("tap alpha on compact: %v", err)
	}
	if !a.mobileInspector || a.selected != h1.ID {
		t.Fatalf("expected mobile inspector open for alpha: open=%v sel=%q", a.mobileInspector, a.selected)
	}
}

func TestCommandPaletteAndSearchFiltering(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "palette-anim.db"))
	ctx := t.Context()
	for _, h := range []store.Host{
		{Label: "api-prod", Address: "10.1.0.1"},
		{Label: "db-staging", Address: "10.1.0.2"},
	} {
		if _, err := a.store.SaveHostWithSecret(ctx, h, nil); err != nil {
			t.Fatal(err)
		}
	}
	a.reload()
	tt.Frame()

	// Keyboard shortcut sets keyboard flag for faster duration.
	tt.Key(ui.Cmd, ui.KeyK)
	if !a.launcher.open || !a.launcher.commands || !a.launcher.keyboard {
		t.Fatalf("expected keyboard command palette open: %+v", a.launcher)
	}
	// Filter dynamically and clear.
	a.launcher.query = "settings"
	tt.Frame()
	a.launcher.query = "api-prod"
	tt.Frame()
	a.launcher.query = ""
	tt.Frame()
	a.launcher.open = false
	tt.Frame()

	// Pointer trigger via top bar Commands chip.
	if err := tt.Click(a.msg(nil).TabCommands()); err != nil {
		t.Fatalf("click Commands button: %v", err)
	}
	if !a.launcher.open || a.launcher.keyboard {
		t.Fatalf("expected pointer command palette open: %+v", a.launcher)
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.launcher.query = "proxy"
	tt.Frame()
}

func TestSidebarToggleAndMobileDrawerContinuity(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "drawer-anim.db"))
	tt.Frame()

	// Desktop keyboard toggle (Cmd+\) sets sidebarKeyboard and hides/shows sidebar.
	tt.Key(ui.Cmd, ui.KeyBackslash)
	if !a.sidebarHidden || !a.sidebarKeyboard {
		t.Fatalf("expected sidebar hidden via keyboard: hidden=%v kbd=%v", a.sidebarHidden, a.sidebarKeyboard)
	}
	if err := tt.Click(a.msg(nil).SidebarShow()); err != nil {
		t.Fatalf("click show sidebar: %v", err)
	}
	if a.sidebarHidden || a.sidebarKeyboard {
		t.Fatalf("expected sidebar shown via pointer: hidden=%v kbd=%v", a.sidebarHidden, a.sidebarKeyboard)
	}

	// Compact viewport mobile drawer open/close and ReduceMotion.
	tt.SetSize(480, 760)
	tt.Frame()
	if err := tt.Click(a.msg(nil).SidebarShow()); err != nil {
		t.Fatalf("open mobile drawer: %v", err)
	}
	if !a.mobileDrawer {
		t.Fatal("expected mobile drawer open")
	}
	tt.Frame()
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click(a.msg(nil).SidebarHide()); err != nil {
		t.Fatalf("close mobile drawer under ReduceMotion: %v", err)
	}
	if a.mobileDrawer {
		t.Fatal("expected mobile drawer closed")
	}
}

func TestTerminalBarsAndExtraKeysContinuity(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "bars-anim.db"))
	t.Setenv("SHELL", "/bin/sh")
	a.localShell()
	tb := a.tabs[0]
	defer tb.close()
	tt.Frame()

	// Cmd+F opens find bar, Done closes it.
	tt.Key(ui.Cmd, ui.KeyF)
	if !tb.finding {
		t.Fatal("expected find bar open after Cmd+F")
	}
	if err := tt.Click(a.msg(nil).CommonDone()); err != nil {
		t.Fatalf("close find bar: %v", err)
	}
	if tb.finding {
		t.Fatal("expected find bar closed")
	}

	// Extra keys bar toggle and Ctrl combo expansion + sibling shift.
	a.toggleExtraKeys(nil)
	tt.Frame()
	if err := tt.Click("Key Ctrl"); err != nil {
		t.Fatalf("toggle Ctrl in extra keys bar: %v", err)
	}
	if !a.extraCtrl {
		t.Fatal("expected extraCtrl active")
	}
	var sent []byte
	a.extraKeysSendFn = func(_ *tab, data []byte) { sent = append([]byte(nil), data...) }
	if err := tt.Click("Key ^C"); err != nil {
		t.Fatalf("click ^C combo chip: %v", err)
	}
	if len(sent) != 1 || sent[0] != 0x03 || a.extraCtrl {
		t.Fatalf("unexpected ^C delivery: sent=%x extraCtrl=%v", sent, a.extraCtrl)
	}

	// Broadcast bar enter/exit under ReduceMotion.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.broadcast.enabled = true
	tt.Frame()
	a.broadcast.enabled = false
	tt.Frame()
}

func TestSessionCardMorphAndSFTPSwitch(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "session-anim.db"))
	tb := &tab{
		id:    1,
		host:  store.Host{Label: "prod", Address: "10.2.0.1"},
		state: tabConnecting,
	}
	a.tabs = []*tab{tb}
	a.active = 0
	tt.Frame()

	// Morph from connecting spinner card -> failed card -> connected SFTP -> terminal.
	tb.state = tabFailed
	tb.err = "connection refused"
	tt.Frame()

	tb.state = tabConnected
	tb.files = &fileBrowser{visible: true}
	tt.Frame()
	tb.files.visible = false
	tt.Frame()

	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tb.files.visible = true
	tt.Frame()
}

func TestGroupDrillDownBreadcrumbContinuity(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "group-nav-anim.db"))
	ctx := t.Context()
	rootGrp, err := a.store.SaveGroup(ctx, store.Group{Name: "Cloud"})
	if err != nil {
		t.Fatal(err)
	}
	subGrp, err := a.store.SaveGroup(ctx, store.Group{Name: "Tokyo", Parent: rootGrp.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.SaveHostWithSecret(ctx, store.Host{Label: "edge-tyo", Address: "10.3.0.1", GroupID: subGrp.ID}, nil); err != nil {
		t.Fatal(err)
	}
	a.reload()
	tt.Frame()

	// Drill into Cloud -> Tokyo via subgroup chip -> back to Cloud via breadcrumb -> All hosts.
	if err := tt.Click("Group Cloud"); err != nil {
		t.Fatalf("open Cloud group: %v", err)
	}
	if a.vaultSection != rootGrp.ID {
		t.Fatalf("expected Cloud section, got %q", a.vaultSection)
	}
	if err := tt.Click("Folder Tokyo"); err != nil {
		t.Fatalf("drill into Tokyo subgroup chip: %v", err)
	}
	if a.vaultSection != subGrp.ID {
		t.Fatalf("expected Tokyo section, got %q", a.vaultSection)
	}
	if err := tt.Click("Cloud"); err != nil {
		t.Fatalf("navigate back to Cloud breadcrumb: %v", err)
	}
	if a.vaultSection != rootGrp.ID {
		t.Fatalf("expected back in Cloud section, got %q", a.vaultSection)
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	if err := tt.Click(a.msg(nil).VaultAllHosts()); err != nil {
		t.Fatalf("navigate back to All hosts under ReduceMotion: %v", err)
	}
	if a.vaultSection != "" {
		t.Fatalf("expected All hosts section, got %q", a.vaultSection)
	}
}

func TestModalSheetsAndDynamicFormFields(t *testing.T) {
	a, tt := testAppAt(t, filepath.Join(t.TempDir(), "modal-anim.db"))
	tt.Frame()

	// Open New Host modal via shortcut, switch auth segmented modes rapidly, then close.
	tt.Key(ui.Cmd, ui.KeyN)
	if !a.form.open {
		t.Fatal("expected host form modal open")
	}
	a.form.auth = formKey
	tt.Frame()
	a.form.auth = formAgent
	tt.Frame()
	a.form.auth = formPassword
	tt.Frame()
	if err := tt.Click(a.msg(nil).CommonCancel()); err != nil {
		t.Fatalf("cancel host form: %v", err)
	}
	if a.form.open {
		t.Fatal("expected host form closed")
	}

	// Open Settings modal under ReduceMotion and compact viewport.
	tt.SetSize(480, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Key(ui.Cmd, ui.KeyComma)
	if !a.settings.open {
		t.Fatal("expected settings modal open")
	}
	tt.Frame()
}
