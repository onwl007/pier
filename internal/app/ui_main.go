package app

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/store"
)

func (a *app) view(c *ui.Context) {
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
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		if !a.sidebarHidden {
			side := ui.Column(c.Key("sidebar")).Width(sidebarWidth).Shrink(0)
			if !c.Vibrancy() {
				side.Background(p.sidebarSolid)
			}
			side.Children(func() { a.sidebar(c) })
			ui.Divider(c)
		}
		ui.Column(c.Key("main")).Grow(1).Basis(0).Background(t.Background).Children(func() {
			a.tabBar(c)
			a.content(c)
			a.broadcastBar(c)
		})
	})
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
	c.OnShortcut(ui.Cmd, ui.KeyBackslash, func() { a.sidebarHidden = !a.sidebarHidden })
	c.OnShortcut(ui.Cmd, ui.KeyComma, a.openSettings)
	c.OnShortcut(ui.Cmd, ui.KeyT, a.quickConnect)
	c.OnShortcut(ui.Cmd, ui.KeyK, a.commandPalette)
	c.OnShortcut(ui.Cmd, ui.KeyN, a.newHost)
	c.OnShortcut(ui.Cmd, ui.KeyW, func() {
		if a.active >= 0 {
			a.closeTab(a.active)
		}
	})
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() { a.cycleTab(c, 1) })
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() { a.cycleTab(c, -1) })
	for i := range min(len(a.tabs), 9) {
		c.OnShortcut(ui.Cmd, ui.Key1+ui.Key(i), func() { a.selectTab(c, i) })
	}
}

// cycleTab moves to the next (1) or previous (-1) tab, through the Vault home page.
func (a *app) cycleTab(c *ui.Context, d int) {
	n := len(a.tabs) + 1 // with home, at -1
	a.selectTab(c, (a.active+1+d+n)%n-1)
}

// hostKeyView asks whether to trust a server never connected to before,
// showing its key's fingerprint.
func (a *app) hostKeyView(c *ui.Context, tb *tab) {
	t := c.Theme()
	p := palette(t)
	k := tb.ask.key
	ui.Column(c.Key("hostKey")).Grow(1).Center().Padding(24).Background(p.canvas).Children(func() {
		ui.Column(c).Width(480).Padding(24).Gap(14).Radius(12).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(44, 44).Radius(12).Background(p.accentSoft).Center().Children(func() {
				glyph(c, "checkmark.shield", iconShield, 22, t.Accent)
			})
			ui.Text(c, "New host "+k.Host).FontSize(17).FontWeight(600)
			ui.Text(c, "MyGoTerm has not connected to this server before. Check that its key's fingerprint is the "+
				"one the server's administrator gives, then trust it.").TextAlign(ui.Center).TextColor(t.TextMuted)
			ui.Column(c).FillWidth().Padding(10, 12).Gap(4).Radius(8).Background(t.Surface).AlignItems(ui.Center).Children(func() {
				ui.Text(c, k.Type).FontSize(11).TextColor(t.TextMuted)
				ui.Text(c, k.Fingerprint).Font("monospace").FontSize(12).Selectable()
			})
			ui.Row(c).Gap(8).Padding(4, 0, 0, 0).Children(func() {
				if ui.Button(c.Key("distrust"), "Cancel").Clicked() {
					tb.answerHostKey(false)
				}
				if ui.PrimaryButton(c.Key("trust"), "Trust & Connect").Clicked() {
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
	bar := c.TitleBar()
	h := max(bar.Height, tabBarHeight)
	leftPad := float32(10)
	if a.sidebarHidden && bar.Left > 0 {
		leftPad = bar.Left + 8
	}
	rightPad := max(bar.Right+8, 10)

	ui.Row(c.Key("tabbar")).Height(h).Padding(0, rightPad, 0, leftPad).Gap(4).AlignItems(ui.Center).
		DragWindow().Children(func() {
		if a.sidebarHidden {
			ghostIconButton(c, "showSidebar", "Show sidebar", "Show sidebar ("+modKey()+"\\)",
				"sidebar.leading", iconSidebar, false, t.TextMuted, func() { a.sidebarHidden = false })
		}

		a.tabButton(c, -1, "home", "house", iconHome, "Vault", tabConnected)

		if a.sidebarHidden {
			ghostIconButton(c, "tabLocal", "Local shell", "New local shell",
				"terminal", iconTerminal, false, t.TextMuted, a.localShell)
		}

		if len(a.tabs) > 0 {
			ui.Box(c).Size(1, 16).Background(p.border).Margin(0, 2)
		}

		for i, tb := range a.tabs {
			sfName, fb := "terminal", iconTerminal
			if tb.files != nil && tb.files.visible {
				sfName, fb = "folder", iconFolder
			}
			a.tabButton(c, i, tb.id, sfName, fb, a.tabLabel(i), tb.state)
		}

		ghostIconButton(c, "tabQuick", "Quick connect", "Quick connect ("+modKey()+"T)",
			"plus", iconPlus, false, t.TextMuted, a.quickConnect)

		ui.Spacer(c)

		// Contextual right toolbar
		if a.active >= 0 && a.active < len(a.tabs) {
			tb := a.tabs[a.active]
			if tb.state == tabConnected {
				toolbarChip(c, "tabSnippets", "Snippets", "Snippets", "Run snippet",
					"chevron.left.forwardslash.chevron.right", iconCode, false, t.TextMuted, a.openSnippets)
				if tb.sess != nil {
					if tb.files != nil && tb.files.visible {
						toolbarChip(c, "tabTerm", "Terminal", "Terminal", "Back to terminal",
							"terminal", iconTerminal, true, t.Accent, func() { tb.files.visible = false })
					} else {
						toolbarChip(c, "tabSFTP", "SFTP", "SFTP", "Browse SFTP files",
							"folder", iconFolder, false, t.TextMuted, a.openFiles)
					}
					activeCount := a.tabActiveForwardCount(tb)
					fwdCaption := "Forwards"
					fwdTint := t.TextMuted
					fwdActive := false
					if activeCount > 0 {
						fwdCaption = fmt.Sprintf("Forwards (%d)", activeCount)
						fwdTint = t.Success
						fwdActive = true
					}
					toolbarChip(c, "forwards", "Port forwards", fwdCaption, "Port forwards",
						"arrow.up.right", iconForward, fwdActive, fwdTint, a.openForwards)
				}
				ghostIconButton(c, "tabSplit", "Split right", "Split terminal right",
					"rectangle.split.2x1", iconSplitRight, tb.split != nil, ui.Transparent, func() { a.splitTab(c, tb, false) })
				if tb.log != nil {
					a.logControls(c, tb)
				}
			}
		} else {
			toolbarChip(c, "tabPalette", "Commands", modKey()+"K", "Command palette ("+modKey()+"K)",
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

func (a *app) tabButton(c *ui.Context, i int, key any, sfName string, ic *ui.SVG, label string, state tabState) {
	t := c.Theme()
	p := palette(t)
	active := a.active == i
	b := ui.ButtonBase(c.Key(key)).Label(label).Height(28).Padding(0, 9).Radius(6).Gap(6).AlignItems(ui.Center).MaxWidth(210).Shrink(0)
	switch {
	case active:
		b.Background(p.active)
	case b.Hovered():
		b.Background(p.hover)
	}
	if i >= 0 {
		tb := a.tabs[i]
		b.ContextMenu(func(m *ui.Menu) {
			if tb.split == nil && a.active >= 0 && a.active != i && a.tabs[a.active].split == nil {
				if m.Item("Split with current tab").Chosen() {
					a.pairTabs(c, a.tabs[a.active], tb, false)
				}
			}
			if m.Item("Split right").Chosen() {
				a.splitTab(c, tb, false)
			}
			if m.Item("Split below").Chosen() {
				a.splitTab(c, tb, true)
			}
			if tb.split != nil && m.Item("Unsplit").Chosen() {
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
	b.Children(func() {
		if i < 0 {
			glyph(c, sfName, ic, 13, textCol)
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
		ui.Text(c, label).FontSize(12).FontWeight(weight).TextColor(textCol).SingleLine().Shrink(1)
		if i >= 0 {
			x := ui.ButtonBase(c.Key("close")).Label("Close tab").Size(16, 16).Center().Radius(4)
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
	if a.active < 0 || a.active >= len(a.tabs) {
		a.home(c)
		return
	}
	tb := a.tabs[a.active]
	if layout := tb.split; layout != nil {
		split := ui.SplitPercent
		if layout.stacked {
			split = ui.SplitVerticalPercent
		}
		split(c.Key(layout), &layout.percent, func() { a.sessionPane(c, layout.first) }, func() { a.sessionPane(c, layout.second) }).SplitReset(50).Grow(1)
		return
	}
	a.sessionPane(c, tb)
}

type terminalSplit struct {
	first, second *tab
	lastFocus     *tab
	stacked       bool
	percent       float32
}

func (s *terminalSplit) detach() { s.first.split = nil; s.second.split = nil }

func (a *app) selectTab(c *ui.Context, i int) {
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
					ui.Column(c).Width(420).Padding(22).Gap(12).Radius(12).Background(p.elevated).Border(1, p.border).Children(func() {
						sheetHeader(c, "Authenticate to "+ch.host, ch.instruction)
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
							ui.Button(c, "Cancel").OnClick(func() { tb.close(); tb.state, tb.err = tabFailed, "Canceled." })
							ui.PrimaryButton(c, "Continue").OnClick(func() { tb.challenge = nil; ch.reply <- ch.answers })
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
				ui.Spinner(c)
				ui.Text(c, "Connecting to "+tb.host.Target()+"…").FontSize(13.5).FontWeight(500)
				if r := a.route(tb.host); r != "" {
					ui.Text(c, "Via "+r).FontSize(12).TextColor(t.TextMuted)
				}
				if ui.Button(c.Key("cancel"), "Cancel").Clicked() {
					tb.close()
					tb.state, tb.err = tabFailed, "Canceled."
				}
			})
		case tabFailed:
			ui.Column(c).Grow(1).Center().Padding(24).Background(p.canvas).Children(func() {
				ui.Column(c).Width(500).Padding(24).Gap(12).Radius(12).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(12).Background(t.Danger.Alpha(0.14)).Center().Children(func() {
						glyph(c, "exclamationmark.triangle", iconWarning, 22, t.Danger)
					})
					if tb.keyChanged {
						endpoint := tb.host.Target()
						if tb.hopEndpoint != "" {
							endpoint = tb.hopEndpoint
						}
						ui.Text(c, "⚠ Host key changed for "+endpoint).FontSize(17).FontWeight(600).TextColor(t.Danger)
					} else {
						message := "Could not connect to " + tb.host.Target()
						if tb.local {
							message = "Could not open local shell"
						}
						ui.Text(c, message).FontSize(16).FontWeight(600)
					}
					ui.Text(c, tb.err).FontSize(12.5).TextColor(t.Danger).TextAlign(ui.Center)
					ui.Row(c).Gap(8).Padding(4, 0, 0, 0).Children(func() {
						if tb.host.ID != "" && ui.Button(c.Key("edit"), "Edit Host…").Clicked() {
							if h, ok := a.hostByID(tb.host.ID); ok {
								a.editHost(h)
								a.form.retry = tb
							}
						}
						a.pendingRetry(c, tb)
						if ui.PrimaryButton(c.Key("retry"), "Retry").Clicked() {
							tb.attempts = 0
							a.reconnect(tb)
						}
					})
				})
			})
		default:
			if tb.files != nil && tb.files.visible && tb.state == tabConnected {
				a.filesView(c, tb)
				return
			}
			if tb.term != nil {
				c.OnShortcut(ui.Cmd, ui.KeyF, func() { tb.finding = true; tb.findField.SelectAll(c) })
				if tb.finding {
					closeFind := func() { tb.finding = false; tb.findText = ""; tb.term.EndSearch(); tb.terminalField.Focus(c) }
					ui.Row(c.Key("find")).AlignItems(ui.Center).Padding(6, 12).Gap(6).Background(t.Surface).Children(func() {
						glyph(c, "magnifyingglass", iconSearch, 13, t.TextMuted)
						ui.TextInput(c, &tb.findText).Bind(&tb.findField).Placeholder("Find in terminal").Grow(1).OnChange(func() { tb.term.Search(tb.findText) }).OnSubmit(tb.term.SearchNext)
						status := tb.term.SearchStatus()
						monoPill(c, fmt.Sprintf("%d / %d", status.Selected, status.Total), p.elevated, t.TextMuted)
						ui.Button(c, "Previous").OnClick(tb.term.SearchPrevious)
						ui.Button(c, "Next").OnClick(tb.term.SearchNext)
						ui.Button(c, "Done").OnClick(closeFind)
						c.OnShortcut(0, ui.KeyEscape, closeFind)
					})
					ui.Divider(c)
				}
				view := terminal.View(c.Key("term"), tb.term).Label("Terminal " + a.tabLabel(slices.Index(a.tabs, tb))).Bind(&tb.terminalField).Grow(1)
				if tb == a.tabs[a.active] {
					view.AutoFocus()
				}
				if tb.state == tabConnected {
					a.terminalStatusBar(c, tb)
				}
			}
			if tb.state == tabClosed {
				ui.Divider(c)
				ui.Row(c).Padding(8, 14).Gap(10).AlignItems(ui.Center).Background(t.Danger.Alpha(0.11)).Children(func() {
					dot(c, 7, t.Danger)
					message := "Disconnected from " + tb.host.Target()
					if tb.local {
						message = "Local shell exited"
					}
					ui.Text(c, message).FontSize(12.5).FontWeight(500).Grow(1)
					a.pendingRetry(c, tb)
					if ui.PrimaryButton(c.Key("reconnect"), "Reconnect").Clicked() {
						tb.attempts = 0
						a.reconnect(tb)
					}
				})
			}
		}
	})
}

// terminalStatusBar shows an ultra-slim 26px bar only when forwards, logging, or jump info is active.
func (a *app) terminalStatusBar(c *ui.Context, tb *tab) {
	t := c.Theme()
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
				ui.Text(c, "REC · "+filepath.Base(logPath)).FontSize(11).FontWeight(500).TextColor(t.Danger).SingleLine()
			})
		}
		if route != "" {
			ui.Text(c, "Via "+route).FontSize(11).TextColor(t.TextMuted).SingleLine()
		}
		ui.Spacer(c)
		cols, rows := tb.term.Size()
		ui.Text(c, fmt.Sprintf("%d×%d", cols, rows)).Font("monospace").FontSize(11).TextColor(t.TextMuted).SingleLine()
	})
}

func (a *app) pendingRetry(c *ui.Context, t *tab) {
	if t.retryTimer != nil {
		ui.Text(c, fmt.Sprintf("Reconnect attempt %d of 4 pending", t.attempts)).FontSize(12).TextColor(c.Theme().TextMuted)
		ui.Button(c.Key("stopRetry"), "Stop retrying").OnClick(func() { t.stopRetry(); t.attempts = 0 })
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
	label := a.tabs[i].label()
	n := 1
	for _, t := range a.tabs[:i] {
		if t.label() == label {
			n++
		}
	}
	if n > 1 {
		return fmt.Sprintf("%s (%d)", label, n)
	}
	return label
}
