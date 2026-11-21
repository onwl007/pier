package app

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/store"
)

type launcher struct {
	open     bool
	commands bool
	query    string
	err      string
}

func (a *app) quickConnect()   { a.launcher = launcher{open: true} }
func (a *app) commandPalette() { a.launcher = launcher{open: true, commands: true} }

// quickHost resolves a saved label or a destination. Only an exact endpoint
// match reuses credentials. Multiple profiles require an explicit choice.
func (a *app) quickHost(input string) (store.Host, error) {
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
	ambiguous := errors.New("Several saved hosts match. Choose the host in the sidebar.")
	if len(matches) > 1 {
		return store.Host{}, ambiguous
	}
	h := store.Host{Port: 22, Auth: store.AuthPassword}
	spec := input
	if user, address, ok := strings.Cut(input, "@"); ok {
		if user == "" || strings.ContainsAny(user, "/:[]") {
			return h, errors.New("Enter a valid username.")
		}
		h.Username, spec = user, address
	}
	if spec == "" || strings.ContainsAny(spec, "/@?#") || strings.ContainsFunc(input, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return h, errors.New("Enter a hostname or user@host:port.")
	}
	switch {
	case strings.HasPrefix(spec, "[") && strings.HasSuffix(spec, "]"):
		h.Address = spec[1 : len(spec)-1]
		if ip, err := netip.ParseAddr(h.Address); err != nil || !ip.Is6() {
			return h, errors.New("Brackets enclose an IPv6 address.")
		}
	case strings.Contains(spec, ":"):
		if _, err := netip.ParseAddr(spec); err == nil {
			h.Address = spec
			break
		}
		address, port, err := net.SplitHostPort(spec)
		if err != nil || address == "" {
			return h, errors.New("Enter host:port or [IPv6]:port.")
		}
		if strings.HasPrefix(spec, "[") {
			if ip, err := netip.ParseAddr(address); err != nil || !ip.Is6() {
				return h, errors.New("Brackets enclose an IPv6 address.")
			}
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return h, errors.New("Enter a port from 1 to 65535.")
		}
		h.Address, h.Port = address, int(n)
	default:
		if strings.ContainsAny(spec, "[]") {
			return h, errors.New("Invalid hostname.")
		}
		h.Address = spec
	}
	for _, saved := range a.hosts {
		effective, err := a.groups.Effective(saved)
		if item, ok := a.credentialByID(saved.CredentialID); ok && item.Username != "" {
			effective.Username = item.Username
		}
		if err != nil {
			continue
		}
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
	run   func()
}

func (a *app) launcherView(c *ui.Context) {
	d := &a.launcher
	t := c.Theme()
	p := palette(t)
	m := modKey()
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key(d.commands)).Width(500).Gap(12).Children(func() {
			if !d.commands {
				sheetHeader(c, "Quick connect", "Connect to a saved host name or ad-hoc user@host:port")
				ui.Row(c).Padding(4, 10).Gap(8).Radius(8).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
					glyph(c, "terminal", iconTerminal, 15, t.Accent)
					ui.TextInput(c, &d.query).Placeholder("Saved host or user@host:port").AutoFocus().Grow(1).OnSubmit(a.launchConnection)
				})
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(func() { d.open = false })
					ui.PrimaryButton(c, "Connect").OnClick(a.launchConnection)
				})
				return
			}

			commands := []launcherCommand{
				{"Action", "Quick connect", "Connect to a saved host or user@host:port", m + "T", a.quickConnect},
				{"Action", "New host", "Create a new SSH host profile", m + "N", a.newHost},
				{"Action", "Local shell", "Open a local terminal session", "", a.localShell},
				{"View", "Toggle sidebar", "Show or hide Vault navigation", m + "\\", func() { a.sidebarHidden = !a.sidebarHidden }},
				{"Action", "Snippets", "Run or edit saved command snippets", "", a.openSnippets},
				{"Action", "Settings", "Terminal theme, font, sync and app lock", m + ",", a.openSettings},
				{"Action", "Host groups", "Manage nested groups and inherited defaults", "", a.openGroups},
				{"Action", "Keys & identities", "Manage SSH keys and reusable logins", "", a.openCredentials},
				{"Action", "Port forwards", "Manage Local, Remote and SOCKS5 tunnels", "", a.openForwards},
				{"Action", "SFTP files", "Browse and transfer files on active SSH tab", "", a.openFiles},
				{"Action", "Import SSH config", "Import hosts from ~/.ssh/config", "", a.startImport},
				{"Action", "Encrypted backup", "Export or restore .mgtbackup archive", "", a.openBackup},
				{"Action", "Check for updates", "Check GitHub Releases for a newer version", "", updater.CheckForUpdates},
			}
			if len(a.tabs) > 1 {
				commands = append(commands, launcherCommand{"Action", "Broadcast input", "Send text to multiple connected terminals", "", a.chooseBroadcast})
			}
			if a.lock.verifier != nil {
				commands = append(commands, launcherCommand{"Action", "Lock app", "Require password or Touch ID to unlock", m + "⇧L", a.lockNow})
			}
			if a.active >= 0 && a.active < len(a.tabs) {
				tb := a.tabs[a.active]
				commands = append(commands,
					launcherCommand{"Action", "Split right", "Open side-by-side terminal pane", "", func() { a.splitTab(c, tb, false) }},
					launcherCommand{"Action", "Split below", "Open stacked terminal pane", "", func() { a.splitTab(c, tb, true) }},
				)
				if tb.split != nil {
					commands = append(commands, launcherCommand{"Action", "Unsplit", "Separate panes into individual tabs", "", func() { tb.split.detach() }})
				}
			}
			for i := range a.tabs {
				kbd := ""
				if i < 9 {
					kbd = fmt.Sprintf("%s%d", m, i+1)
				}
				commands = append(commands, launcherCommand{"Tab", fmt.Sprintf("Switch to %s", a.tabLabel(i)), "Jump to open session tab", kbd, func() { a.selectTab(c, i) }})
			}
			for _, h := range a.hosts {
				host := h
				eff := a.effectiveHost(host)
				commands = append(commands, launcherCommand{"Host", host.Title(), eff.Target(), "↵", func() { a.connect(host) }})
			}
			for _, g := range a.groups {
				grp := g
				commands = append(commands, launcherCommand{"Group", a.groupPaths[grp.ID], fmt.Sprintf("Open group (%d hosts)", a.countHostsInGroup(grp.ID)), "", func() { a.selectVaultSection(grp.ID) }})
			}

			q := strings.ToLower(strings.TrimSpace(d.query))
			var filtered []launcherCommand
			for _, command := range commands {
				if q == "" || strings.Contains(strings.ToLower(command.label+" "+command.sub+" "+command.kind), q) {
					filtered = append(filtered, command)
				}
			}
			choose := func(command launcherCommand) { d.open = false; command.run() }

			ui.Row(c).Padding(4, 10).Gap(8).Radius(8).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
				glyph(c, "magnifyingglass", iconSearch, 15, t.TextMuted)
				ui.TextInput(c, &d.query).Placeholder("Find a command, host, or group…").AutoFocus().Grow(1).OnSubmit(func() {
					if len(filtered) > 0 {
						choose(filtered[0])
					}
				})
				pill(c, "ESC", p.elevated, p.tertiary)
			})

			ui.Scroll(c).MaxHeight(320).Children(func() {
				ui.Column(c).Gap(3).Children(func() {
					for i, command := range filtered {
						row := ui.ButtonBase(c.Key(i)).Label(command.label).Padding(7, 10).Radius(7).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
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
						ui.Text(c, "No matching commands.").FontSize(12.5).TextColor(t.TextMuted).Padding(12, 6)
					}
				})
			})
		})
	})
}
