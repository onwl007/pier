package app

import (
	"cmp"
	"context"
	"os/exec"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"pier/internal/store"
	"pier/locales"
)

const systemTheme = "Follow system"

type settingsDialog struct {
	open            bool
	draft           store.TerminalSettings
	language        string
	cursorLabel     string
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
	m := a.msg(nil)
	if a.store == nil {
		a.toast = m.CommonDbNotOpen()
		return
	}
	p := a.preferences
	follow := m.SettingsFollowSystem()
	p.Theme = cmp.Or(p.Theme, follow)
	a.settings = settingsDialog{
		open:        true,
		draft:       p,
		language:    languageLabel(m, a.currentLocale()),
		cursorLabel: cursorLabel(m, p.Cursor),
		size:        float64(p.Size),
		keepAlive:   float64(p.KeepAliveSeconds),
		themes:      append([]string{follow}, terminal.GhosttyThemes()...),
	}
}

func (a *app) saveSettings() {
	m := a.msg(nil)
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
	if p.Theme == systemTheme || p.Theme == m.SettingsFollowSystem() {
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
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("settingsModal")).Width(modalWidth(c, 500)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
			sheetHeader(c, m.SettingsTitle(), m.SettingsSubtitle())
			insetCard(c, m.SettingsSecAppearance(), func() {
				ui.Form(c, func() {
					ui.Field(c, m.SettingsLanguage(), func() {
						ui.Select(c.Key("language"), &d.language, languageOptions(m)).OnChange(func() {
							tag := languageTagFromLabel(m, d.language)
							a.applyLocale(tag)
							next := locales.In(tag)
							d.language = languageLabel(next, tag)
							d.cursorLabel = cursorLabel(next, d.draft.Cursor)
							if d.draft.Theme == m.SettingsFollowSystem() || d.draft.Theme == systemTheme {
								d.draft.Theme = next.SettingsFollowSystem()
							}
							if len(d.themes) > 0 {
								d.themes[0] = next.SettingsFollowSystem()
							}
						})
					})
					ui.Field(c, m.SettingsTheme(), func() { ui.Combobox(c.Key("theme"), &d.draft.Theme, d.themes) })
					ui.Field(c, m.SettingsFontFamily(), func() { ui.TextInput(c.Key("font"), &d.draft.Family).Placeholder(m.SettingsFontPlaceholder()) })
					ui.Field(c, m.SettingsFontSize(), func() { ui.NumberInput(c.Key("size"), &d.size, 6, 96, 1) })
					ui.Field(c, m.SettingsCursor(), func() {
						ui.Select(c.Key("cursor"), &d.cursorLabel, cursorLabels(m)).OnChange(func() {
							d.draft.Cursor = cursorFromLabel(m, d.cursorLabel)
						})
					})
				})
			})
			caps := a.caps()
			insetCard(c, m.SettingsSecSession(), func() {
				ui.Form(c, func() {
					if caps.LocalShell {
						ui.Field(c, m.SettingsLocalShell(), func() { ui.TextInput(c.Key("shell"), &d.draft.Shell).Placeholder(m.SettingsShellPlaceholder()) })
					}
					ui.Field(c, m.SettingsKeepAlive(), func() { ui.NumberInput(c.Key("keepAlive"), &d.keepAlive, 0, 86400, 1) }).Description(m.SettingsKeepAliveDesc())
				})
			})
			insetCard(c, m.SettingsSecSecurity(), func() {
				ui.Row(c).Gap(8).Wrap().Children(func() {
					if caps.FolderSync {
						ui.Button(c, m.SettingsFolderSync()).OnClick(a.openFolderSync)
					}
					ui.Button(c, m.SettingsAppLock()).Disabled(a.lock.busy).OnClick(func() {
						d.open = false
						a.lock.settings = true
						a.lock.useTouchID = false
						a.lock.password, a.lock.confirmation, a.lock.err = "", "", ""
					})
					ui.Button(c, m.SettingsBackup()).OnClick(func() {
						d.open = false
						a.openBackup()
					})
				})
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
				ui.PrimaryButton(c, m.SettingsSave()).OnClick(a.saveSettings)
			})
		})
	})
}
