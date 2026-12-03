package app

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pier/internal/store"
)

type launcher struct {
	open     bool
	commands bool
	keyboard bool
	query    string
	err      string
}

func (a *app) quickConnect()               { a.launcher = launcher{open: true} }
func (a *app) commandPalette()             { a.launcher = launcher{open: true, commands: true} }
func (a *app) commandPaletteFrom(kbd bool) { a.launcher = launcher{open: true, commands: true, keyboard: kbd} }

// quickHost resolves a saved label or a destination. Only an exact endpoint
// match reuses credentials. Multiple profiles require an explicit choice.
func (a *app) quickHost(input string) (store.Host, error) {
	m := a.msg(nil)
	input = strings.TrimSpace(input)
	var matches []store.Host
	for _, h := range a.hosts {
		if input != "" && h.Label == input {
			matches = append(matches, h)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	ambiguous := errors.New(m.LauncherErrAmbiguous())
	if len(matches) > 1 {
		return store.Host{}, ambiguous
	}
	h := store.Host{Port: 22, Auth: store.AuthPassword}
	spec := input
	if user, address, ok := strings.Cut(input, "@"); ok {
		if user == "" || strings.ContainsAny(user, "/:[]") {
			return h, errors.New(m.LauncherErrUser())
		}
		h.Username, spec = user, address
	}
	if spec == "" || strings.ContainsAny(spec, "/@?#") || strings.ContainsFunc(input, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return h, errors.New(m.LauncherErrSpec())
	}
	switch {
	case strings.HasPrefix(spec, "[") && strings.HasSuffix(spec, "]"):
		h.Address = spec[1 : len(spec)-1]
		if ip, err := netip.ParseAddr(h.Address); err != nil || !ip.Is6() {
			return h, errors.New(m.LauncherErrIPv6())
		}
	case strings.Contains(spec, ":"):
		if _, err := netip.ParseAddr(spec); err == nil {
			h.Address = spec
			break
		}
		address, port, err := net.SplitHostPort(spec)
		if err != nil || address == "" {
			return h, errors.New(m.LauncherErrHostPort())
		}
		if strings.HasPrefix(spec, "[") {
			if ip, err := netip.ParseAddr(address); err != nil || !ip.Is6() {
				return h, errors.New(m.LauncherErrIPv6())
			}
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return h, errors.New(m.LauncherErrPortRange())
		}
		h.Address, h.Port = address, int(n)
	default:
		if strings.ContainsAny(spec, "[]") {
			return h, errors.New(m.LauncherErrHostname())
		}
		h.Address = spec
	}
	for _, saved := range a.hosts {
		if _, err := a.groups.Effective(saved); err != nil {
			continue
		}
		effective := a.effectiveHost(saved)
		if strings.EqualFold(h.Address, saved.Address) && h.Username == effective.Username && h.Port == cmp.Or(saved.Port, 22) {
			matches = append(matches, saved)
		}
	}
	switch len(matches) {
	case 0:
		return h, nil
	case 1:
		return matches[0], nil
	default:
		return h, ambiguous
	}
}

func (a *app) launchConnection() {
	h, err := a.quickHost(a.launcher.query)
	if err != nil {
		a.launcher.err = err.Error()
		return
	}
	a.launcher.open = false
	a.connect(h)
}

type launcherCommand struct {
	kind  string
	label string
	sub   string
	kbd   string
	alias string
	run   func()
}

func (a *app) launcherView(c *ui.Context) {
	d := &a.launcher
	t := c.Theme()
	p := palette(t)
	mod := a.modKey()
	caps := a.caps()
	m := a.msg(c)
	dur := 240 * time.Millisecond
	if isCompact(c) {
		dur = 380 * time.Millisecond
	} else if d.keyboard {
		dur = 170 * time.Millisecond
	}
	ui.Modal(c, &d.open, func() {
		panel := ui.Column(c.Key(d.commands)).Width(modalWidth(c, 500)).Gap(12)
		panel.Transition(ui.ElementTransition{
			Animation: new(motionAnim(dur)),
			Enter:     &ui.Motion{Y: -14, Scale: 0.96, Opacity: 0.01},
		})
		panel.Children(func() {
			if !d.commands {
				sheetHeader(c, m.LauncherQuickTitle(), m.LauncherQuickSubtitle())
				ui.Row(c).Padding(4, 10).Gap(8).Radius(8).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
					glyph(c, "terminal", iconTerminal, 15, t.Accent)
					ui.TextInput(c, &d.query).Placeholder(m.LauncherQuickPlaceholder()).AutoFocus().Grow(1).OnSubmit(a.launchConnection)
				})
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
					ui.PrimaryButton(c, m.CommonConnect()).OnClick(a.launchConnection)
				})
				return
			}

			kindAction := m.LauncherKindAction()
			kbdOf := func(key string) string {
				if mod == "" {
					return ""
				}
				return mod + key
			}
			commands := []launcherCommand{
				{kindAction, m.LauncherQuickTitle(), m.LauncherCmdQuickSub(), kbdOf("T"), "quick connect", a.quickConnect},
				{kindAction, m.LauncherCmdNewHost(), m.LauncherCmdNewHostSub(), kbdOf("N"), "new host", a.newHost},
			}
			if caps.LocalShell {
				commands = append(commands, launcherCommand{kindAction, m.SidebarLocalShell(), m.LauncherCmdLocalSub(), "", "local shell terminal", a.localShell})
			}
			commands = append(commands,
				launcherCommand{m.LauncherKindView(), m.LauncherCmdToggleSidebar(), m.LauncherCmdToggleSidebarSub(), kbdOf("\\"), "toggle sidebar", func() { a.sidebarHidden = !a.sidebarHidden }},
				launcherCommand{kindAction, m.SidebarSnippets(), m.LauncherCmdSnippetsSub(), "", "snippets", a.openSnippets},
				launcherCommand{kindAction, m.SidebarSettings(), m.LauncherCmdSettingsSub(), kbdOf(","), "settings language theme", a.openSettings},
				launcherCommand{kindAction, m.GroupsTitle(), m.LauncherCmdGroupsSub(), "", "host groups", a.openGroups},
				launcherCommand{kindAction, m.CredTitle(), m.LauncherCmdCredsSub(), "", "keys identities keychain credentials", a.openCredentials},
				launcherCommand{kindAction, m.ProxyTitle(), m.LauncherCmdProxiesSub(), "", "proxies socks5 http gateway", a.openProxies},
				launcherCommand{kindAction, m.TabPortForwards(), m.LauncherCmdForwardsSub(), "", "port forwards tunnels", a.openForwards},
				launcherCommand{kindAction, m.LauncherCmdSFTP(), m.LauncherCmdSFTPSub(), "", "sftp files", a.openFiles},
			)
			if caps.SSHConfigImport {
				commands = append(commands, launcherCommand{kindAction, m.LauncherCmdImport(), m.LauncherCmdImportSub(), "", "import ssh config", a.startImport})
			}
			commands = append(commands, launcherCommand{kindAction, m.LauncherCmdBackup(), m.LauncherCmdBackupSub(), "", "encrypted backup", a.openBackup})
			if caps.AutoUpdater {
				if upd := a.platform().Updater(); upd != nil {
					commands = append(commands, launcherCommand{kindAction, m.LauncherCmdUpdates(), m.LauncherCmdUpdatesSub(), "", "check updates", upd.CheckForUpdates})
				}
			}
			if len(a.tabs) > 1 {
				commands = append(commands, launcherCommand{kindAction, m.LauncherCmdBroadcast(), m.LauncherCmdBroadcastSub(), "", "broadcast input", a.chooseBroadcast})
			}
			if a.lock.verifier != nil {
				commands = append(commands, launcherCommand{kindAction, m.SidebarLock(), m.LauncherCmdLockSub(), mod + "⇧L", "lock app", a.lockNow})
			}
			if a.active >= 0 && a.active < len(a.tabs) {
				tb := a.tabs[a.active]
				commands = append(commands,
					launcherCommand{kindAction, m.TabSplitRight(), m.LauncherCmdSplitRightSub(), "", "split right", func() { a.splitTab(c, tb, false) }},
					launcherCommand{kindAction, m.TabSplitBelow(), m.LauncherCmdSplitBelowSub(), "", "split below", func() { a.splitTab(c, tb, true) }},
				)
				if tb.split != nil {
					commands = append(commands, launcherCommand{kindAction, m.TabUnsplit(), m.LauncherCmdUnsplitSub(), "", "unsplit", func() { tb.split.detach() }})
				}
			}
			for i := range a.tabs {
				kbd := ""
				if i < 9 {
					kbd = fmt.Sprintf("%s%d", mod, i+1)
				}
				commands = append(commands, launcherCommand{m.LauncherKindTab(), m.LauncherCmdSwitchTab(a.tabLabel(i)), m.LauncherCmdSwitchTabSub(), kbd, "tab switch", func() { a.selectTab(c, i) }})
			}
			for _, h := range a.hosts {
				host := h
				eff := a.effectiveHost(host)
				commands = append(commands, launcherCommand{m.LauncherKindHost(), host.Title(), eff.Target(), "↵", "host", func() { a.connect(host) }})
			}
			for _, g := range a.groups {
				grp := g
				commands = append(commands, launcherCommand{m.LauncherKindGroup(), a.groupPaths[grp.ID], m.LauncherCmdOpenGroupSub(a.countHostsInGroup(grp.ID)), "", "group", func() { a.selectVaultSection(grp.ID) }})
			}

			q := strings.ToLower(strings.TrimSpace(d.query))
			var filtered []launcherCommand
			for _, command := range commands {
				if q == "" || strings.Contains(strings.ToLower(command.label+" "+command.sub+" "+command.kind+" "+command.alias), q) {
					filtered = append(filtered, command)
				}
			}
			choose := func(command launcherCommand) { d.open = false; command.run() }

			ui.Row(c).Padding(4, 10).Gap(8).Radius(8).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
				glyph(c, "magnifyingglass", iconSearch, 15, t.TextMuted)
				ui.TextInput(c, &d.query).Placeholder(m.LauncherSearchPlaceholder()).AutoFocus().Grow(1).OnSubmit(func() {
					if len(filtered) > 0 {
						choose(filtered[0])
					}
				})
				pill(c, "ESC", p.elevated, p.tertiary).Transition(ui.ElementTransition{
					Animation: new(motionAnim(dur)),
					Enter:     &ui.Motion{X: 8, Opacity: 0.01},
				})
			})

			ui.Scroll(c).MaxHeight(320).Children(func() {
				ui.Column(c).Gap(3).Children(func() {
					for i, command := range filtered {
						rowKey := command.kind + "\x00" + command.label + "\x00" + command.sub
						row := ui.ButtonBase(c.Key(rowKey)).Label(command.label).Padding(7, 10).Radius(7).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
						stagger := time.Duration(min(i, 6)) * 25 * time.Millisecond
						row.Transition(ui.ElementTransition{
							Position:     true,
							Animation:    new(ui.Animation{Duration: 200 * time.Millisecond, Delay: stagger, Ease: ui.EaseInOut}),
							ExitDuration: 110 * time.Millisecond,
							ExitDelay:    -1,
							Enter:        &ui.Motion{Y: 6, Opacity: 0.01},
							Exit:         &ui.Motion{Opacity: 0},
						})
						switch {
						case i == 0 && q != "":
							row.Background(p.accentSoft)
						case row.Hovered():
							row.Background(p.hover)
						}
						row.Children(func() {
							badgeBg, badgeFg := t.Surface, t.TextMuted
							if i == 0 && q != "" {
								badgeBg, badgeFg = p.elevated, t.Accent
							}
							ui.Row(c).Width(56).Center().Padding(2, 6).Radius(5).Background(badgeBg).Shrink(0).Children(func() {
								ui.Text(c, command.kind).FontSize(10.5).FontWeight(500).TextColor(badgeFg).SingleLine()
							})
							ui.Column(c).Grow(1).Gap(1).Children(func() {
								ui.Text(c, command.label).FontSize(13).FontWeight(500).SingleLine()
								if command.sub != "" {
									ui.Text(c, command.sub).FontSize(11).TextColor(t.TextMuted).SingleLine()
								}
							})
							if command.kbd != "" {
								monoPill(c, command.kbd, t.Surface, t.TextMuted)
							}
						})
						row.OnClick(func() { choose(command) })
					}
					if len(filtered) == 0 {
						ui.Text(c, m.LauncherNoMatch()).FontSize(12.5).TextColor(t.TextMuted).Padding(12, 6)
					}
				})
			})
		})
	})
}
