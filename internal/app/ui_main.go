package app

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"pier/internal/store"
)

func (a *app) view(c *ui.Context) {
	a.locale = c.Locale()
	c.SetTheme(appTheme(c.Theme().Dark))
	t := c.Theme()
	p := palette(t)

	if a.lock.locked {
		ui.Column(c.Key("locked")).Fill().Center().Background(p.canvas).Children(func() { a.lockFields(c) })
		return
	}
	a.followPaneFocus(c)
	a.shortcuts(c)
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	}
	compact := isCompact(c)
	rootRow := ui.Row(c.Key("rootShell")).Fill().AlignItems(ui.Stretch)
	bgScaleTarget := float32(1)
	if compact && a.mobileDrawer {
		bgScaleTarget = 0.94
	}
	bgScale := rootRow.AnimateTo("mobileDrawerBgScale", bgScaleTarget, motionAnim(400*time.Millisecond))
	if bgScale < 0.999 {
		rootRow.Scale(bgScale, bgScale)
	}
	rootRow.Children(func() {
		if !compact && !a.sidebarHidden {
			sideDur := 260 * time.Millisecond
			if a.sidebarKeyboard {
				sideDur = 180 * time.Millisecond
			}
			side := ui.Column(c.Key("sidebar")).Width(sidebarWidth).Shrink(0)
			if !c.Vibrancy() {
				side.Background(p.sidebarSolid)
			}
			side.Transition(ui.ElementTransition{
				Animation: new(motionAnim(sideDur)),
				Enter:     &ui.Motion{X: -28, Opacity: 0.01},
				Exit:      &ui.Motion{X: -28, Opacity: 0.01},
			})
			side.Children(func() { a.sidebar(c) })
			ui.Divider(c)
		}
		ui.Column(c.Key("main")).Grow(1).Basis(0).Background(t.Background).Children(func() {
			a.tabBar(c)
			a.content(c)
			a.broadcastBar(c)
		})
	})
	if compact && a.mobileDrawer {
		_, wh := c.Size()
		drawerH := max(320, wh-96)
		ui.Modal(c, &a.mobileDrawer, func() {
			drawer := ui.Column(c.Key("mobileDrawer")).Width(modalWidth(c, 300)).Height(drawerH).Background(p.sidebarSolid).Radius(12)
			drawer.Transition(ui.ElementTransition{
				Animation: new(motionAnim(400 * time.Millisecond)),
				Enter:     &ui.Motion{X: -36, Opacity: 0.01},
			})
			drawer.Children(func() {
				a.sidebar(c)
			})
		})
	}
	a.hostFormView(c)
	a.deleteHostView(c)
	a.logDialogView(c)
	a.duplicateHostView(c)
	a.importView(c)
	a.launcherView(c)
	a.broadcastPicker(c)
	a.backupView(c)
	a.forwardsView(c)
	a.groupsView(c)
	a.credentialsView(c)
	a.proxiesView(c)
	a.snippetsView(c)
	a.settingsView(c)
	a.syncFolderView(c)
	if a.lock.settings {
		ui.Modal(c, &a.lock.settings, func() { a.lockFields(c) })
	}
	if a.toast != "" {
		c.Toast(a.toast)
		a.toast = ""
	}
}

func (a *app) shortcuts(c *ui.Context) {
	if a.lock.verifier != nil {
		c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyL, a.lockNow)
	}
	c.OnShortcut(ui.Cmd, ui.KeyBackslash, func() { a.sidebarKeyboard = true; a.sidebarHidden = !a.sidebarHidden })
	c.OnShortcut(ui.Cmd, ui.KeyComma, a.openSettings)
	c.OnShortcut(ui.Cmd, ui.KeyT, a.quickConnect)
	c.OnShortcut(ui.Cmd, ui.KeyK, func() { a.commandPaletteFrom(true) })
	c.OnShortcut(ui.Cmd, ui.KeyN, a.newHost)
	c.OnShortcut(ui.Cmd, ui.KeyW, func() {
		if a.active >= 0 {
			a.closeTab(a.active)
		}
	})
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() { a.cycleTab(c, 1) })
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() { a.cycleTab(c, -1) })
	for i := range min(len(a.tabs), 9) {
		c.OnShortcut(ui.Cmd, ui.Key1+ui.Key(i), func() { a.selectTabFrom(c, i, true) })
	}
}

// cycleTab moves to the next (1) or previous (-1) tab, through the Vault home page.
func (a *app) cycleTab(c *ui.Context, d int) {
	n := len(a.tabs) + 1 // with home, at -1
	a.selectTabFrom(c, (a.active+1+d+n)%n-1, true)
}

type sessionCardMatch struct{ tabID int }

func sessionTransitionDuration(c *ui.Context) time.Duration {
	if isCompact(c) {
		return 400 * time.Millisecond
	}
	return 260 * time.Millisecond
}

// hostKeyView asks whether to trust a server never connected to before,
// showing its key's fingerprint.
func (a *app) hostKeyView(c *ui.Context, tb *tab) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	k := tb.ask.key
	dur := sessionTransitionDuration(c)
	ui.Column(c.Key("hostKey")).Grow(1).Center().Padding(24).Background(p.canvas).Children(func() {
		ui.Column(c.Key("hostKeyCard")).Width(480).Padding(24).Gap(14).Radius(12).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Transition(ui.ElementTransition{
			Position:  true,
			Size:      true,
			Match:     sessionCardMatch{tabID: tb.id},
			Animation: new(motionAnim(dur)),
			Enter:     &ui.Motion{Scale: 0.96, Opacity: 0.01},
		}).Children(func() {
			ui.Box(c).Size(44, 44).Radius(12).Background(p.accentSoft).Center().Children(func() {
				glyph(c, "checkmark.shield", iconShield, 22, t.Accent)
			})
			ui.Text(c, m.SessNewHostTitle(k.Host)).FontSize(17).FontWeight(600)
			ui.Text(c, m.SessNewHostBody()).TextAlign(ui.Center).TextColor(t.TextMuted)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Radius(8).Background(t.Surface).AlignItems(ui.Center).Children(func() {
				ui.Text(c, k.Type).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, k.Fingerprint).Font("monospace").FontSize(12).Selectable()
			})
			ui.Row(c).Gap(8).Padding(4, 0, 0, 0).Children(func() {
				if ui.Button(c.Key("distrust"), m.CommonCancel()).Clicked() {
					tb.answerHostKey(false)
				}
				if ui.PrimaryButton(c.Key("trust"), m.SessTrustConnect()).Clicked() {
					tb.answerHostKey(true)
				}
			})
		})
	})
}

func (a *app) filteredHosts() []store.Host {
	q := strings.ToLower(strings.TrimSpace(a.query))

	var out []store.Host
	for _, h := range a.hosts {
		if strings.Contains(strings.ToLower(h.Label+" "+h.Target()+" "+a.groupPaths[h.GroupID]+" "+h.Tags), q) {
			out = append(out, h)
		}
	}
	slices.SortStableFunc(out, func(x, y store.Host) int { return cmp.Compare(a.groupPaths[x.GroupID], a.groupPaths[y.GroupID]) })
	return out
}

type draggedHost string

// tabBar shows the unified title bar with Vault + session tabs and contextual toolbar.
// It dynamically clears native window controls on macOS (left), Windows (right), and Linux (left/right/none).
func (a *app) tabBar(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	compact := isCompact(c)
	bar := c.TitleBar()
	h := max(bar.Height, tabBarHeight)
	leftPad := float32(10)
	if (a.sidebarHidden || compact) && bar.Left > 0 {
		leftPad = bar.Left + 8
	}
	rightPad := max(bar.Right+8, 10)

	barEl := ui.Row(c.Key("tabbar")).Bind(&a.tabBarHandle).Height(h).Padding(0, rightPad, 0, leftPad).Gap(4).AlignItems(ui.Center).
		DragWindow()

	barRect := a.tabBarHandle.Bounds(c)
	var activeHandle *ui.Handle
	if a.active < 0 || a.active >= len(a.tabs) {
		activeHandle = &a.homeTabHandle
	} else {
		activeHandle = &a.tabs[a.active].tabBtn
	}
	targetRect := activeHandle.Bounds(c)
	pillReady := barRect.W > 0 && targetRect.W > 0
	resized := a.lastTabBarW > 0 && (barRect.W != a.lastTabBarW || compact != a.lastTabBarCompact)
	if barRect.W > 0 {
		a.lastTabBarW = barRect.W
		a.lastTabBarCompact = compact
	}
	dur := capsuleDuration(c, a.tabAnimKeyboard)

	barEl.Children(func() {
		if pillReady {
			targetLeft := targetRect.X - barRect.X
			targetRight := targetRect.X + targetRect.W - barRect.X
			targetTop := targetRect.Y - barRect.Y
			targetH := targetRect.H

			var curLeft, curRight float32
			if resized {
				curLeft = barEl.Jump("tabPillLeft", targetLeft)
				curRight = barEl.Jump("tabPillRight", targetRight)
			} else {
				leftAnim, rightAnim := capsuleEdgeAnims(dur, a.tabAnimDir)
				curLeft = barEl.AnimateTo("tabPillLeft", targetLeft, leftAnim)
				curRight = barEl.AnimateTo("tabPillRight", targetRight, rightAnim)
			}
			curW := max(float32(0), curRight-curLeft)
			stretch := float32(0)
			if curW > targetRect.W && targetRect.W > 0 {
				stretch = min(1, (curW-targetRect.W)/max(targetRect.W*0.6, 24))
			}
			scaleY := float32(1) - 0.15*stretch

			ui.Box(c.Key("tabActivePill")).
				Absolute().
				Left(curLeft).
				Top(targetTop).
				Size(curW, targetH).
				Radius(6).
				Background(p.active).
				Scale(1, scaleY).
				ZIndex(-1).
				HitTest(func(x, y float32, r ui.Rect) bool { return false })
		}

		caps := a.caps()
		if compact {
			ghostIconButton(c, "showSidebar", m.SidebarShow(), m.SidebarShowTip(a.modKey()),
				"sidebar.leading", iconSidebar, a.mobileDrawer, ui.Transparent, func() { a.mobileDrawer = !a.mobileDrawer })
		} else if a.sidebarHidden {
			ghostIconButton(c, "showSidebar", m.SidebarShow(), m.SidebarShowTip(a.modKey()),
				"sidebar.leading", iconSidebar, false, t.TextMuted, func() { a.sidebarKeyboard = false; a.sidebarHidden = false })
		}

		a.tabButton(c, -1, "home", "house", iconHome, m.TabVault(), tabConnected, pillReady, dur)

		if a.sidebarHidden && !compact && caps.LocalShell {
			ghostIconButton(c, "tabLocal", m.SidebarLocalShell(), m.SidebarNewLocalShellTip(),
				"terminal", iconTerminal, false, t.TextMuted, a.localShell)
		}

		if len(a.tabs) > 0 {
			ui.Box(c).Size(1, 16).Background(p.border).Margin(0, 2)
		}

		ui.ScrollHorizontal(c.Key("tabStrip")).Grow(1).Shrink(1).Scrollbars(false).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				for i, tb := range a.tabs {
					sfName, fb := "terminal", iconTerminal
					if tb.files != nil && tb.files.visible {
						sfName, fb = "folder", iconFolder
					}
					a.tabButton(c, i, tb.id, sfName, fb, a.tabLabel(i), tb.state, pillReady, dur)
				}

				ghostIconButton(c, "tabQuick", m.TabQuickConnect(), m.TabQuickConnectTip(a.modKey()),
					"plus", iconPlus, false, t.TextMuted, a.quickConnect)
			})
		})

		// Contextual right toolbar
		if a.active >= 0 && a.active < len(a.tabs) {
			tb := a.tabs[a.active]
			if tb.state == tabConnected {
				inFiles := tb.files != nil && tb.files.visible
				if !compact {
					toolbarChip(c, "tabSnippets", m.SidebarSnippets(), m.SidebarSnippets(), m.TabSnippetsTip(),
						"chevron.left.forwardslash.chevron.right", iconCode, false, t.TextMuted, a.openSnippets)
				}
				if a.canSFTP(tb) {
					if inFiles {
						toolbarChip(c, "tabTerm", m.TabTerminal(), m.TabTerminal(), m.TabTerminalTip(),
							"terminal", iconTerminal, true, t.Accent, func() { tb.files.visible = false })
					} else {
						toolbarChip(c, "tabSFTP", m.TabSFTP(), m.TabSFTP(), m.TabSFTPTip(),
							"folder", iconFolder, false, t.TextMuted, a.openFiles)
					}
				}
				if !inFiles {
					keysOn := a.showExtraKeys(c)
					ghostIconButton(c, "tabKeys", m.TabKeys(), m.TabKeysTip(),
						"keyboard", iconKeyboard, keysOn, ui.Transparent, func() { a.toggleExtraKeys(c) })
				}
				if tb.sess != nil && !compact {
					activeCount := a.tabActiveForwardCount(tb)
					fwdCaption := m.TabForwards()
					fwdTint := t.TextMuted
					fwdActive := false
					if activeCount > 0 {
						fwdCaption = m.TabForwardsCount(activeCount)
						fwdTint = t.Success
						fwdActive = true
					}
					toolbarChip(c, "forwards", m.TabPortForwards(), fwdCaption, m.TabPortForwards(),
						"arrow.up.right", iconForward, fwdActive, fwdTint, a.openForwards)
				}
				if !compact {
					ghostIconButton(c, "tabSplit", m.TabSplitRight(), m.TabSplitRightTip(),
						"rectangle.split.2x1", iconSplitRight, tb.split != nil, ui.Transparent, func() { a.splitTab(c, tb, false) })
					if tb.log != nil {
						a.logControls(c, tb)
					}
				}
			}
		} else {
			caption := ""
			if !compact && a.modKey() != "" {
				caption = a.modKey() + "K"
			}
			toolbarChip(c, "tabPalette", m.TabCommands(), caption, m.TabCommandsTip(a.modKey()),
				"magnifyingglass", iconSearch, false, t.TextMuted, a.commandPalette)
		}
	})
	ui.Divider(c)
}

func (a *app) tabActiveForwardCount(tb *tab) int {
	n := 0
	for _, r := range tb.rules {
		if f := a.forwardRuns[r.ID]; f != nil && f.cancel != nil {
			n++
		}
	}
	return n
}

func (a *app) tabButton(c *ui.Context, i int, key any, sfName string, ic *ui.SVG, label string, state tabState, pillReady bool, dur time.Duration) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	active := a.active == i
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(28).Padding(0, 9).Radius(6).Gap(6).AlignItems(ui.Center).MaxWidth(210).Shrink(0)
	if i < 0 {
		b.Bind(&a.homeTabHandle)
	} else {
		b.Bind(&a.tabs[i].tabBtn)
		b.Transition(ui.ElementTransition{
			Position:  true,
			Animation: new(motionAnim(dur)),
			Enter:     &ui.Motion{X: -8, Scale: 0.92, Opacity: 0},
			Exit:      &ui.Motion{X: -8, Scale: 0.92, Opacity: 0},
		})
	}
	switch {
	case active && !pillReady:
		b.Background(p.active)
	case !active && b.Hovered():
		b.Background(p.hover)
	}
	if i >= 0 {
		tb := a.tabs[i]
		b.ContextMenu(func(menu *ui.Menu) {
			if tb.split == nil && a.active >= 0 && a.active != i && a.tabs[a.active].split == nil {
				if menu.Item(m.TabSplitWithCurrent()).Chosen() {
					a.pairTabs(c, a.tabs[a.active], tb, false)
				}
			}
			if menu.Item(m.TabSplitRight()).Chosen() {
				a.splitTab(c, tb, false)
			}
			if menu.Item(m.TabSplitBelow()).Chosen() {
				a.splitTab(c, tb, true)
			}
			if tb.split != nil && menu.Item(m.TabUnsplit()).Chosen() {
				tb.split.detach()
				a.selectTab(c, i)
			}
		})
	}
	if b.Clicked() {
		a.selectTab(c, i)
	}
	textCol := t.TextMuted
	weight := 400
	if active {
		textCol = t.Text
		weight = 500
	}
	fg := b.AnimateColor("tabFg", textCol, fadeNonMotionAnim)
	b.Children(func() {
		if i < 0 {
			glyph(c, sfName, ic, 13, fg)
		} else {
			statusCol := t.Success
			switch state {
			case tabConnecting:
				statusCol = t.Warning
			case tabFailed, tabClosed:
				statusCol = t.Danger
			}
			dot(c, 6, statusCol)
		}
		ui.Text(c, label).FontSize(12).FontWeight(weight).TextColor(fg).SingleLine().Shrink(1)
		if i >= 0 {
			x := ui.ButtonBase(c.Key("close")).Label(m.TabClose()).Size(16, 16).Center().Radius(4)
			if x.Hovered() {
				x.Background(p.hover)
			}
			x.Children(func() { glyph(c, "xmark", iconClose, 9, p.tertiary) })
			x.OnClick(func() { a.closeTab(i) })
		}
	})
}

// content shows the active tab, or the Vault home page.
func (a *app) content(c *ui.Context) {
	var contentKey any = "content-vault"
	var tb *tab
	if a.active >= 0 && a.active < len(a.tabs) {
		tb = a.tabs[a.active]
		if tb.split != nil {
			contentKey = tb.split
		} else {
			contentKey = tb.id
		}
	}
	pane := ui.Column(c.Key(contentKey)).Grow(1).Basis(0)
	if a.tabAnimDir != 0 {
		enterX := float32(a.tabAnimDir) * 20
		if isCompact(c) {
			enterX = float32(a.tabAnimDir) * 32
		}
		pane.Transition(ui.ElementTransition{
			Animation: new(motionAnim(capsuleDuration(c, a.tabAnimKeyboard))),
			Enter:     &ui.Motion{X: enterX, Opacity: 0.01},
		})
	}
	pane.Children(func() {
		if tb == nil {
			a.home(c)
			return
		}
		if layout := tb.split; layout != nil {
			split := ui.SplitPercent
			if layout.stacked {
				split = ui.SplitVerticalPercent
			}
			split(c.Key(layout), &layout.percent, func() { a.sessionPane(c, layout.first) }, func() { a.sessionPane(c, layout.second) }).SplitReset(50).Grow(1)
			return
		}
		a.sessionPane(c, tb)
	})
}

type terminalSplit struct {
	first, second *tab
	lastFocus     *tab
	stacked       bool
	percent       float32
}

func (s *terminalSplit) detach() { s.first.split = nil; s.second.split = nil }

func (a *app) selectTab(c *ui.Context, i int) {
	a.selectTabFrom(c, i, false)
}

func (a *app) selectTabFrom(c *ui.Context, i int, keyboard bool) {
	prev := a.active
	switch {
	case i > prev:
		a.tabAnimDir = 1
	case i < prev:
		a.tabAnimDir = -1
	default:
		a.tabAnimDir = 0
	}
	a.tabAnimKeyboard = keyboard

	wasVault := a.active < 0
	a.active = i
	if i < 0 {
		a.sidebarHidden = false
		return
	}
	if wasVault {
		a.sidebarHidden = true
	}
	tb := a.tabs[i]
	if tb.split != nil && tb.term != nil && (tb.files == nil || !tb.files.visible) {
		tb.terminalField.Focus(c)
	}
}

func (a *app) followPaneFocus(c *ui.Context) {
	if a.active < 0 || a.active >= len(a.tabs) {
		return
	}
	s := a.tabs[a.active].split
	if s == nil {
		return
	}
	for _, pane := range []*tab{s.first, s.second} {
		if pane.pane.FocusWithin(c) {
			if s.lastFocus != pane {
				s.lastFocus = pane
				a.active = slices.Index(a.tabs, pane)
			}
			return
		}
	}
	s.lastFocus = nil
}

func (a *app) pairTabs(c *ui.Context, first, second *tab, stacked bool) {
	layout := &terminalSplit{first: first, second: second, stacked: stacked, percent: 50}
	first.split, second.split = layout, layout
	a.selectTab(c, slices.Index(a.tabs, second))
}

func (a *app) splitTab(c *ui.Context, tb *tab, stacked bool) {
	if tb.split != nil {
		tb.split.stacked = stacked
		a.selectTab(c, slices.Index(a.tabs, tb))
		return
	}
	if tb.local {
		a.localShell()
	} else {
		a.connect(tb.host)
	}
	a.pairTabs(c, tb, a.tabs[a.active], stacked)
}

func (a *app) sessionPane(c *ui.Context, tb *tab) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	dur := sessionTransitionDuration(c)
	cardTrans := ui.ElementTransition{
		Position:  true,
		Size:      true,
		Match:     sessionCardMatch{tabID: tb.id},
		Animation: new(motionAnim(dur)),
		Enter:     &ui.Motion{Scale: 0.96, Opacity: 0.01},
	}
	ui.Column(c.Key(tb.id)).Bind(&tb.pane).Grow(1).Children(func() {
		if tb.hopStatus != "" && (tb.state == tabConnecting || tb.state == tabFailed) {
			ui.Row(c).Padding(6, 14).Background(t.Surface).AlignItems(ui.Center).Gap(8).Children(func() {
				dot(c, 6, t.Warning)
				ui.Text(c, tb.hopStatus).FontSize(12).TextColor(t.TextMuted)
			})
			ui.Divider(c)
		}
		switch tb.state {
		case tabConnecting:
			if ch := tb.challenge; ch != nil {
				ui.Column(c.Key(ch)).Grow(1).Center().Padding(24).Background(p.canvas).Children(func() {
					ui.Column(c.Key("challengeCard")).Width(420).Padding(22).Gap(12).Radius(12).Background(p.elevated).Border(1, p.border).Transition(cardTrans).Children(func() {
						sheetHeader(c, m.SessAuthTo(ch.host), ch.instruction)
						ui.Scroll(c).MaxHeight(260).Children(func() {
							ui.Column(c).Gap(8).Children(func() {
								for i, question := range ch.questions {
									ui.Text(c, question).FontSize(12.5).FontWeight(500)
									input := ui.TextInput(c.Key(i), &ch.answers[i]).Label(question)
									if !ch.echo[i] {
										input.Password()
									}
									if i == 0 {
										input.AutoFocus()
									}
								}
							})
						})
						ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
							ui.Button(c, m.CommonCancel()).OnClick(func() { tb.close(); tb.state, tb.err = tabFailed, m.SessCanceled() })
							ui.PrimaryButton(c, m.CommonContinue()).OnClick(func() { tb.challenge = nil; ch.reply <- ch.answers })
						})
					})
				})
				break
			}
			if tb.ask != nil {
				a.hostKeyView(c, tb)
				break
			}
			ui.Column(c).Grow(1).Center().Gap(12).Background(p.canvas).Children(func() {
				ui.Column(c.Key("connectingCard")).Padding(20, 28).Gap(12).Radius(12).AlignItems(ui.Center).Transition(cardTrans).Children(func() {
					ui.Spinner(c)
					ui.Text(c, m.SessConnectingTo(tb.host.Target())).FontSize(13.5).FontWeight(500)
					if r := a.route(tb.host); r != "" {
						ui.Text(c, m.InspViaRoute(r)).FontSize(12).TextColor(t.TextMuted)
					}
					if ui.Button(c.Key("cancel"), m.CommonCancel()).Clicked() {
						tb.close()
						tb.state, tb.err = tabFailed, m.SessCanceled()
					}
				})
			})
		case tabFailed:
			ui.Column(c).Grow(1).Center().Padding(24).Background(p.canvas).Children(func() {
				ui.Column(c.Key("failedCard")).Width(500).Padding(24).Gap(12).Radius(12).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Transition(cardTrans).Children(func() {
					ui.Box(c).Size(44, 44).Radius(12).Background(t.Danger.Alpha(0.14)).Center().Children(func() {
						glyph(c, "exclamationmark.triangle", iconWarning, 22, t.Danger)
					})
					if tb.keyChanged {
						endpoint := tb.host.Target()
						if tb.hopEndpoint != "" {
							endpoint = tb.hopEndpoint
						}
						ui.Text(c, m.SessKeyChanged(endpoint)).FontSize(17).FontWeight(600).TextColor(t.Danger)
					} else {
						message := m.SessCouldNotConnect(tb.host.Target())
						if tb.local {
							message = m.SessCouldNotOpenLocal()
						}
						ui.Text(c, message).FontSize(16).FontWeight(600)
					}
					ui.Text(c, tb.err).FontSize(12.5).TextColor(t.Danger).TextAlign(ui.Center)
					ui.Row(c).Gap(8).Padding(4, 0, 0, 0).Children(func() {
						if tb.host.ID != "" && ui.Button(c.Key("edit"), m.SessEditHost()).Clicked() {
							if h, ok := a.hostByID(tb.host.ID); ok {
								a.editHost(h)
								a.form.retry = tb
							}
						}
						a.pendingRetry(c, tb)
						if ui.PrimaryButton(c.Key("retry"), m.CommonRetry()).Clicked() {
							tb.attempts = 0
							a.reconnect(tb)
						}
					})
				})
			})
		default:
			if tb.files != nil && tb.files.visible && tb.state == tabConnected {
				ui.Column(c.Key("pane-sftp")).Grow(1).Basis(0).Transition(ui.ElementTransition{
					Animation: new(motionAnim(dur)),
					Enter:     &ui.Motion{X: 20, Opacity: 0.01},
				}).Children(func() {
					a.filesView(c, tb)
				})
				return
			}
			termWrap := ui.Column(c.Key("pane-term")).Grow(1).Basis(0)
			if tb.files != nil {
				termWrap.Transition(ui.ElementTransition{
					Animation: new(motionAnim(dur)),
					Enter:     &ui.Motion{X: -20, Opacity: 0.01},
				})
			}
			termWrap.Children(func() {
				if tb.term != nil {
					c.OnShortcut(ui.Cmd, ui.KeyF, func() { tb.finding = true; tb.findField.SelectAll(c) })
					if tb.finding {
						closeFind := func() { tb.finding = false; tb.findText = ""; tb.term.EndSearch(); tb.terminalField.Focus(c) }
						findDur := 160 * time.Millisecond
						if isCompact(c) {
							findDur = 300 * time.Millisecond
						}
						ui.Row(c.Key("find")).AlignItems(ui.Center).Padding(6, 12).Gap(6).Background(t.Surface).Transition(ui.ElementTransition{
							Animation: new(motionAnim(findDur)),
							Enter:     &ui.Motion{Y: -12, Opacity: 0.01},
							Exit:      &ui.Motion{Y: -10, Opacity: 0},
						}).Children(func() {
							glyph(c, "magnifyingglass", iconSearch, 13, t.TextMuted)
							ui.TextInput(c, &tb.findText).Bind(&tb.findField).Placeholder(m.SessFindPlaceholder()).Grow(1).OnChange(func() { tb.term.Search(tb.findText) }).OnSubmit(tb.term.SearchNext)
							status := tb.term.SearchStatus()
							monoPill(c, fmt.Sprintf("%d / %d", status.Selected, status.Total), p.elevated, t.TextMuted)
							ui.Button(c, m.CommonPrevious()).OnClick(tb.term.SearchPrevious)
							ui.Button(c, m.CommonNext()).OnClick(tb.term.SearchNext)
							ui.Button(c, m.CommonDone()).OnClick(closeFind)
							c.OnShortcut(0, ui.KeyEscape, closeFind)
						})
						ui.Divider(c)
					}
					view := terminal.View(c.Key("term"), tb.term).Label(m.TabTerminal() + " " + a.tabLabel(slices.Index(a.tabs, tb))).Bind(&tb.terminalField).Grow(1)
					if tb == a.tabs[a.active] {
						view.AutoFocus()
					}
					if tb.state == tabConnected {
						if a.showExtraKeys(c) {
							a.terminalExtraKeysBar(c, tb)
						}
						a.terminalStatusBar(c, tb)
					}
				} else if tb.state == tabConnected && a.showExtraKeys(c) {
					ui.Spacer(c)
					a.terminalExtraKeysBar(c, tb)
				}
				if tb.state == tabClosed {
					ui.Divider(c)
					ui.Row(c).Padding(8, 14).Gap(10).AlignItems(ui.Center).Background(t.Danger.Alpha(0.11)).Children(func() {
						dot(c, 7, t.Danger)
						message := m.SessDisconnected(tb.host.Target())
						if tb.local {
							message = m.SessLocalExited()
						}
						ui.Text(c, message).FontSize(12.5).FontWeight(500).Grow(1)
						a.pendingRetry(c, tb)
						if ui.PrimaryButton(c.Key("reconnect"), m.SessReconnect()).Clicked() {
							tb.attempts = 0
							a.reconnect(tb)
						}
					})
				}
			})
		}
	})
}

// terminalStatusBar shows an ultra-slim 26px bar only when forwards, logging, or jump info is active.
func (a *app) terminalStatusBar(c *ui.Context, tb *tab) {
	t := c.Theme()
	m := a.msg(c)
	var activeForwards []string
	for _, r := range tb.rules {
		if f := a.forwardRuns[r.ID]; f != nil && f.cancel != nil {
			addr := r.Listen
			if f.handle != nil {
				addr = f.handle.Address
			}
			if r.Direction == "Dynamic" {
				activeForwards = append(activeForwards, "D "+addr)
			} else {
				activeForwards = append(activeForwards, r.Direction[:1]+" "+addr+" → "+r.Destination)
			}
		}
	}
	logPath := ""
	if tb.log != nil {
		logPath = tb.log.path()
	}
	route := ""
	if !tb.local {
		route = a.route(tb.host)
	}
	if len(activeForwards) == 0 && logPath == "" && route == "" {
		return
	}
	ui.Divider(c)
	ui.Row(c.Key("termStatus")).Height(26).Padding(0, 12).Gap(12).AlignItems(ui.Center).Background(t.Surface).Children(func() {
		if len(activeForwards) > 0 {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				dot(c, 6, t.Success)
				ui.Text(c, strings.Join(activeForwards, " · ")).Font("monospace").FontSize(11).TextColor(t.TextMuted).SingleLine()
			})
		}
		if logPath != "" {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				dot(c, 6, t.Danger)
				ui.Text(c, m.SessRecPrefix(filepath.Base(logPath))).FontSize(11).FontWeight(500).TextColor(t.Danger).SingleLine()
			})
		}
		if route != "" {
			ui.Text(c, m.InspViaRoute(route)).FontSize(11).TextColor(t.TextMuted).SingleLine()
		}
		ui.Spacer(c)
		cols, rows := tb.term.Size()
		ui.Text(c, fmt.Sprintf("%d×%d", cols, rows)).Font("monospace").FontSize(11).TextColor(t.TextMuted).SingleLine()
	})
}

func (a *app) pendingRetry(c *ui.Context, t *tab) {
	if t.retryTimer != nil {
		m := a.msg(c)
		ui.Text(c, m.SessRetryPending(t.attempts)).FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Button(c.Key("stopRetry"), m.SessStopRetry()).OnClick(func() { t.stopRetry(); t.attempts = 0 })
	}
}

func homeSSH() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ssh")
}

// tabLabel is the label of the tab at i, numbered after the first of
// tabs labeled the same, as "web (2)".
func (a *app) tabLabel(i int) string {
	label := a.tabs[i].label(a.msg(nil).SidebarLocalShell())
	n := 1
	for _, t := range a.tabs[:i] {
		if t.label(a.msg(nil).SidebarLocalShell()) == label {
			n++
		}
	}
	if n > 1 {
		return fmt.Sprintf("%s (%d)", label, n)
	}
	return label
}
