package app

import (
	"cmp"
	"context"
	"os/exec"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/store"
)

const systemTheme = "Follow system"

type settingsDialog struct {
	open            bool
	draft           store.TerminalSettings
	size, keepAlive float64
	themes          []string
	err             string
}

func (a *app) loadSettings() {
	p, err := a.store.TerminalSettings(context.Background())
	if err != nil {
		a.toast = err.Error()
		return
	}
	a.preferences = p
	if p.Theme != "" {
		a.terminalTheme, err = terminal.GhosttyTheme(p.Theme)
		if err != nil {
			a.toast = err.Error()
		}
	}
}

func (a *app) openSettings() {
	if a.store == nil {
		a.toast = "The database is not open."
		return
	}
	p := a.preferences
	p.Theme = cmp.Or(p.Theme, systemTheme)
	a.settings = settingsDialog{open: true, draft: p, size: float64(p.Size), keepAlive: float64(p.KeepAliveSeconds), themes: append([]string{systemTheme}, terminal.GhosttyThemes()...)}
}

func (a *app) saveSettings() {
	d := &a.settings
	p := d.draft
	p.Size, p.KeepAliveSeconds = int(d.size), int(d.keepAlive)
	p.Family, p.Shell = strings.TrimSpace(p.Family), strings.TrimSpace(p.Shell)
	if p.Shell != "" {
		if _, err := exec.LookPath(p.Shell); err != nil {
			d.err = err.Error()
			return
		}
	}
	var theme *terminal.Theme
	if p.Theme == systemTheme {
		p.Theme = ""
	}
	if p.Theme != "" {
		var err error
		theme, err = terminal.GhosttyTheme(p.Theme)
		if err != nil {
			d.err = err.Error()
			return
		}
	}
	if err := a.store.SaveTerminalSettings(context.Background(), p); err != nil {
		d.err = err.Error()
		return
	}
	for _, t := range a.tabs {
		if t.term == nil {
			continue
		}
		if a.preferences.Theme != p.Theme {
			t.term.SetTheme(theme, nil)
		}
		if a.preferences.Size != p.Size || a.preferences.Family != p.Family {
			t.term.SetFont(terminal.Font{Family: p.Family, Size: float32(p.Size)})
		}
	}
	a.preferences, a.terminalTheme = p, theme
	d.open = false
}

func (a *app) settingsView(c *ui.Context) {
	d := &a.settings
	t := c.Theme()
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(500).Gap(14).Children(func() {
			sheetHeader(c, "Settings", "Terminal appearance applies immediately; cursor, shell and keep-alive apply to new sessions.")
			insetCard(c, "APPEARANCE & FONT", func() {
				ui.Form(c, func() {
					ui.Field(c, "Theme", func() { ui.Combobox(c.Key("theme"), &d.draft.Theme, d.themes) })
					ui.Field(c, "Font family", func() { ui.TextInput(c.Key("font"), &d.draft.Family).Placeholder("System monospace") })
					ui.Field(c, "Font size", func() { ui.NumberInput(c.Key("size"), &d.size, 6, 96, 1) })
					ui.Field(c, "Cursor", func() { ui.Select(c.Key("cursor"), &d.draft.Cursor, []string{"Block", "Bar", "Underline"}) })
				})
			})
			insetCard(c, "SESSION & NETWORK", func() {
				ui.Form(c, func() {
					ui.Field(c, "Local shell", func() { ui.TextInput(c.Key("shell"), &d.draft.Shell).Placeholder("System login shell") })
					ui.Field(c, "SSH keep-alive (seconds)", func() { ui.NumberInput(c.Key("keepAlive"), &d.keepAlive, 0, 86400, 1) }).Description("Set to 0 to disable heartbeat packets.")
				})
			})
			insetCard(c, "SECURITY & SYNC", func() {
				ui.Row(c).Gap(8).Wrap().Children(func() {
					ui.Button(c, "Folder sync…").OnClick(a.openFolderSync)
					ui.Button(c, "App lock…").Disabled(a.lock.busy).OnClick(func() {
						d.open = false
						a.lock.settings = true
						a.lock.useTouchID = false
						a.lock.password, a.lock.confirmation, a.lock.err = "", "", ""
					})
					ui.Button(c, "Encrypted backup…").OnClick(func() {
						d.open = false
						a.openBackup()
					})
				})
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, "Cancel").OnClick(func() { d.open = false })
				ui.PrimaryButton(c, "Save settings").OnClick(a.saveSettings)
			})
		})
	})
}
