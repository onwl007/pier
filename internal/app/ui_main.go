package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/store"
)

const (
	sidebarWidth = 248
	tabBarHeight = 40
)

func (a *app) view(c *ui.Context) {
	a.shortcuts(c)
	if c.Vibrancy() {
		c.Root().Background(ui.Transparent)
	}
	t := c.Theme()
	ui.Row(c).Fill().AlignItems(ui.Stretch).Children(func() {
		side := ui.Column(c.Key("sidebar")).Width(sidebarWidth)
		if !c.Vibrancy() {
			side.Background(t.Surface)
		}
		side.Children(func() { a.sidebar(c) })
		ui.Column(c.Key("main")).Grow(1).Background(t.Background).Children(func() {
			a.tabBar(c)
			a.content(c)
		})
	})
	a.hostFormView(c)
	a.deleteHostView(c)
	a.importView(c)
	if a.toast != "" {
		c.Toast(a.toast)
		a.toast = ""
	}
}

func (a *app) shortcuts(c *ui.Context) {
	c.OnShortcut(ui.Cmd, ui.KeyN, a.newHost)
	c.OnShortcut(ui.Cmd, ui.KeyW, func() {
		if a.active >= 0 {
			a.closeTab(a.active)
		}
	})
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyBracketRight, func() { a.cycleTab(1) })
	c.OnShortcut(ui.Cmd|ui.Shift, ui.KeyBracketLeft, func() { a.cycleTab(-1) })
	for i := range min(len(a.tabs), 9) {
		c.OnShortcut(ui.Cmd, ui.Key1+ui.Key(i), func() { a.active = i })
	}
}

// cycleTab moves to the next (1) or previous (-1) tab, through the home
// page.
func (a *app) cycleTab(d int) {
	n := len(a.tabs) + 1 // with home, at -1
	a.active = (a.active+1+d+n)%n - 1
}

// hostKeyView asks whether to trust a server never connected to before,
// showing its key's fingerprint.
func (a *app) hostKeyView(c *ui.Context, tb *tab) {
	t := c.Theme()
	k := tb.ask.key
	ui.Column(c.Key("hostKey")).Grow(1).Center().Gap(12).Padding(24).Children(func() {
		ui.Text(c, "New host "+k.Host).FontSize(16).Bold()
		ui.Text(c, "MyGoTerm has not connected to this server before. Check that its key's fingerprint is the "+
			"one the server's administrator gives, then trust it.").MaxWidth(520).TextAlign(ui.Center).TextColor(t.TextMuted)
		ui.Text(c, k.Type).FontSize(12).TextColor(t.TextMuted)
		ui.Text(c, k.Fingerprint).Font("monospace").Selectable()
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c.Key("distrust"), "Cancel").Clicked() {
				tb.answerHostKey(false)
			}
			if ui.PrimaryButton(c.Key("trust"), "Trust & Connect").Clicked() {
				tb.answerHostKey(true)
			}
		})
	})
}

// sidebar lists the hosts.
func (a *app) sidebar(c *ui.Context) {
	t := c.Theme()
	bar := c.TitleBar()
	ui.Column(c).Fill().Padding(max(bar.Bottom, 8)+10, 10, 10, 10).Gap(10).DragWindow().Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Hosts").FontSize(13).Bold().TextColor(t.TextMuted).Grow(1)
			ui.Button(c.Key("import"), "").Label("Import from SSH config").Tooltip("Import from ~/.ssh/config").Padding(4, 6).Children(func() {
				ui.Icon(c, iconImport)
			}).OnClick(a.startImport)
			ui.Button(c.Key("new"), "").Label("New host").Tooltip("New host (⌘N)").Padding(4, 6).Children(func() {
				ui.Icon(c, iconPlus)
			}).OnClick(a.newHost)
		})
		ui.SearchField(c.Key("search"), &a.query).Placeholder("Search hosts")
		if a.loadErr != "" {
			ui.Text(c, a.loadErr).FontSize(12).TextColor(t.Danger)
		}
		hosts := a.filteredHosts()
		ui.Scroll(c.Key("hosts")).Grow(1).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				for _, h := range hosts {
					a.hostRow(c, h)
				}
				if len(a.hosts) == 0 && a.loadErr == "" {
					ui.Text(c, "No hosts yet. Add one with + or ⌘N.").FontSize(12).TextColor(t.TextMuted).Padding(8, 4)
				} else if len(hosts) == 0 {
					ui.Text(c, "No host matches.").FontSize(12).TextColor(t.TextMuted).Padding(8, 4)
				}
			})
		})
	})
}

func (a *app) filteredHosts() []store.Host {
	q := strings.ToLower(strings.TrimSpace(a.query))
	if q == "" {
		return a.hosts
	}
	var out []store.Host
	for _, h := range a.hosts {
		if strings.Contains(strings.ToLower(h.Label+" "+h.Target()), q) {
			out = append(out, h)
		}
	}
	return out
}

// hostRow is a host in the sidebar: a click chooses it, a double click
// connects, and its menu edits and deletes it.
func (a *app) hostRow(c *ui.Context, h store.Host) {
	t := c.Theme()
	sel := a.selected == h.ID
	row := ui.ButtonBase(c.Key(h.ID)).Label(h.Title()).Padding(7, 8).Radius(7).Gap(10).AlignItems(ui.Center)
	switch {
	case sel:
		row.Background(t.Accent.Alpha(0.22))
	case row.Hovered():
		row.Background(t.Text.Alpha(0.06))
	}
	if row.Clicked() {
		a.selected = h.ID
	}
	if row.DoubleClicked() {
		a.connect(h)
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("Connect").Chosen() {
			a.connect(h)
		}
		m.Separator()
		if m.Item("Edit…").Chosen() {
			a.editHost(h)
		}
		if m.Item("Delete…").Danger().Chosen() {
			a.deleting = deleteDialog{open: true, host: h}
		}
	})
	row.Children(func() {
		ui.Icon(c, iconServer).FontSize(18).TextColor(t.TextMuted)
		ui.Column(c).Grow(1).Gap(1).Children(func() {
			ui.Text(c, h.Title()).FontSize(13).FontWeight(500).SingleLine()
			ui.Text(c, h.Target()).FontSize(11).TextColor(t.TextMuted).SingleLine()
		})
	})
}

// tabBar shows the sessions' tabs, and drags the window.
func (a *app) tabBar(c *ui.Context) {
	ui.Row(c.Key("tabbar")).Height(tabBarHeight).Padding(0, 8).Gap(4).AlignItems(ui.Center).
		DragWindow().Children(func() {
		a.tabButton(c, -1, "home", iconHome, "Hosts", tabConnected)
		for i, tb := range a.tabs {
			a.tabButton(c, i, tb.id, iconTerminal, a.tabLabel(i), tb.state)
		}
	})
	ui.Divider(c)
}

func (a *app) tabButton(c *ui.Context, i int, key any, ic *ui.SVG, label string, state tabState) {
	t := c.Theme()
	active := a.active == i
	b := ui.ButtonBase(c.Key(key)).Label(label).Padding(5, 8).Radius(6).Gap(6).AlignItems(ui.Center).MaxWidth(220)
	switch {
	case active:
		b.Background(t.Text.Alpha(0.10))
	case b.Hovered():
		b.Background(t.Text.Alpha(0.05))
	}
	if b.Clicked() {
		a.active = i
	}
	b.Children(func() {
		color := t.TextMuted
		switch state {
		case tabConnecting:
			color = t.Warning
		case tabFailed, tabClosed:
			color = t.Danger
		}
		if i < 0 {
			color = t.TextMuted
		}
		ui.Icon(c, ic).FontSize(14).TextColor(color)
		ui.Text(c, label).FontSize(12).SingleLine().Shrink(1)
		if i >= 0 {
			x := ui.ButtonBase(c.Key("close")).Label("Close tab").Padding(2).Radius(4)
			if x.Hovered() {
				x.Background(t.Text.Alpha(0.12))
			}
			x.Children(func() { ui.Icon(c, iconClose).FontSize(11).TextColor(t.TextMuted) })
			x.OnClick(func() { a.closeTab(i) })
		}
	})
}

// content shows the active tab, or the home page.
func (a *app) content(c *ui.Context) {
	if a.active < 0 || a.active >= len(a.tabs) {
		a.home(c)
		return
	}
	tb := a.tabs[a.active]
	t := c.Theme()
	ui.Column(c.Key(tb.id)).Grow(1).Children(func() {
		switch tb.state {
		case tabConnecting:
			if tb.ask != nil {
				a.hostKeyView(c, tb)
				break
			}
			ui.Column(c).Grow(1).Center().Gap(12).Children(func() {
				ui.Spinner(c)
				ui.Text(c, "Connecting to "+tb.host.Target()+"…").TextColor(t.TextMuted)
				if r := a.route(tb.host); r != "" {
					ui.Text(c, "Via "+r).FontSize(12).TextColor(t.TextMuted)
				}
				if ui.Button(c.Key("cancel"), "Cancel").Clicked() {
					tb.close()
					tb.state, tb.err = tabFailed, "Canceled."
				}
			})
		case tabFailed:
			ui.Column(c).Grow(1).Center().Gap(12).Padding(24).Children(func() {
				if tb.keyChanged {
					ui.Text(c, "⚠ Host key changed for "+tb.host.Target()).FontSize(18).Bold().TextColor(t.Danger)
				} else {
					ui.Text(c, "Could not connect to "+tb.host.Target()).FontSize(16).Bold()
				}
				ui.Text(c, tb.err).TextColor(t.Danger).MaxWidth(560).TextAlign(ui.Center)
				ui.Row(c).Gap(8).Children(func() {
					if ui.Button(c.Key("edit"), "Edit Host…").Clicked() {
						if h, ok := a.hostByID(tb.host.ID); ok {
							a.editHost(h)
							a.form.retry = tb
						}
					}
					if ui.PrimaryButton(c.Key("retry"), "Retry").Clicked() {
						a.reconnect(tb)
					}
				})
			})
		default:
			if tb.term != nil {
				terminal.View(c.Key("term"), tb.term).Grow(1).AutoFocus()
			}
			if tb.state == tabClosed {
				ui.Row(c).Padding(8, 12).Gap(10).AlignItems(ui.Center).Background(t.Danger.Alpha(0.12)).Children(func() {
					ui.Text(c, "Disconnected from "+tb.host.Target()).Grow(1)
					if ui.PrimaryButton(c.Key("reconnect"), "Reconnect").Clicked() {
						a.reconnect(tb)
					}
				})
			}
		}
	})
}

// home is the page without a session: the chosen host, or a welcome.
func (a *app) home(c *ui.Context) {
	t := c.Theme()
	ui.Column(c.Key("home")).Grow(1).Center().Gap(14).Padding(32).Children(func() {
		h, ok := a.hostByID(a.selected)
		if !ok {
			ui.Icon(c, iconTerminal).FontSize(44).TextColor(t.TextMuted)
			ui.Text(c, "MyGoTerm").FontSize(24).Bold()
			ui.Text(c, "Choose a host on the left and double-click it to connect.").TextColor(t.TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c.Key("importHome"), "Import ~/.ssh/config…").Clicked() {
					a.startImport()
				}
				if ui.PrimaryButton(c, "New Host").Clicked() {
					a.newHost()
				}
			})
			return
		}
		ui.Icon(c, iconServer).FontSize(44).TextColor(t.TextMuted)
		ui.Text(c, h.Title()).FontSize(24).Bold()
		ui.Text(c, h.Target()).TextColor(t.TextMuted)
		auth := "Password"
		if h.Auth == store.AuthKey {
			auth = "Key " + h.KeyPath
		}
		ui.Text(c, auth).FontSize(12).TextColor(t.TextMuted)
		if r := a.route(h); r != "" {
			ui.Text(c, "Via "+r).FontSize(12).TextColor(t.TextMuted)
		}
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c.Key("delete"), "Delete…").Clicked() {
				a.deleting = deleteDialog{open: true, host: h}
			}
			if ui.Button(c.Key("edit"), "Edit…").Clicked() {
				a.editHost(h)
			}
			if ui.PrimaryButton(c.Key("connect"), "Connect").Clicked() {
				a.connect(h)
			}
		})
	})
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
