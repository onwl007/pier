package app

import (
	"context"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type backupDialog struct {
	open, busy                        bool
	mode                              int
	path, password, confirmation, err string
}

func (a *app) openBackup() {
	if a.backup != nil && a.backup.busy {
		a.backup.open = true
		return
	}
	if a.store == nil {
		a.toast = a.msg(nil).CommonDbNotOpen()
		return
	}
	a.backup = &backupDialog{open: true}
}

func (a *app) chooseBackup(d *backupDialog) {
	mode := d.mode
	win := a.win
	m := a.msg(nil)
	filterName := m.BackupFileFilter()
	saveTitle := m.BackupSaveDialogTitle()
	openTitle := m.BackupOpenDialogTitle()
	go func() {
		var path string
		var err error
		filters := []mygo.FileFilter{{Name: filterName, Extensions: []string{"pierbackup"}}}
		if mode == 0 {
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: saveTitle, DefaultPath: "Pier.pierbackup", Filters: filters})
		} else {
			var paths []string
			paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: openTitle, Filters: filters})
			if len(paths) > 0 {
				path = paths[0]
			}
		}
		a.post(func() {
			if a.backup != d || !d.open || d.mode != mode {
				return
			}
			if err != nil {
				d.err = err.Error()
			} else if path != "" {
				d.path = path
				d.err = ""
			}
		})
	}()
}

func (a *app) runBackup(d *backupDialog) {
	if d.busy {
		return
	}
	m := a.msg(nil)
	if d.path == "" {
		d.err = m.BackupErrChoose()
		return
	}
	if d.password == "" {
		d.err = m.BackupErrPassword()
		return
	}
	if d.mode == 0 && d.password != d.confirmation {
		d.err = m.BackupErrMismatch()
		return
	}
	path, password, mode := d.path, d.password, d.mode
	d.busy = true
	d.err = ""
	d.password = ""
	d.confirmation = ""
	go func() {
		var err error
		message := m.BackupSavedToast()
		if mode == 0 {
			err = a.store.ExportBackup(context.Background(), path, password)
		} else {
			var n int
			n, err = a.store.ImportBackup(context.Background(), path, password)
			message = m.BackupRestoredToast(n)
		}
		a.post(func() {
			if err == nil && mode != 0 {
				a.reload()
			}
			d.busy = false
			if err != nil {
				if a.backup == d && d.open {
					d.err = err.Error()
				} else {
					a.toast = err.Error()
				}
				return
			}
			d.open = false
			a.toast = message
		})
	}()
}

func (a *app) backupView(c *ui.Context) {
	d := a.backup
	if d == nil {
		return
	}
	t := c.Theme()
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("backupModal")).Width(modalWidth(c, 470)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
			sheetHeader(c, m.BackupTitle(), m.BackupSub())
			if d.busy {
				ui.Row(c).Padding(16).Center().Children(func() { ui.Spinner(c) })
				return
			}
			ui.Segmented(c, &d.mode, m.BackupExport(), m.BackupRestore()).OnChange(func() { d.path = ""; d.password = ""; d.confirmation = ""; d.err = "" })
			desc := m.BackupExportDesc()
			if d.mode != 0 {
				desc = m.BackupRestoreDesc()
			}
			ui.Text(c, desc).FontSize(12).TextColor(t.TextMuted)
			insetCard(c, m.BackupSecArchive(), func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Button(c, m.BackupChooseFile()).OnClick(func() { a.chooseBackup(d) })
					if d.path != "" {
						ui.Text(c, filepath.Base(d.path)).Font("monospace").FontSize(12).Tooltip(d.path).SingleLine()
					}
				})
				ui.TextInput(c, &d.password).Password().Label(m.BackupPassword()).Placeholder(m.BackupPassword()).OnChange(func() { d.err = "" })
				if d.mode == 0 {
					ui.TextInput(c, &d.confirmation).Password().Label(m.BackupConfirmPassword()).Placeholder(m.BackupConfirmPassword()).OnChange(func() { d.err = "" })
				}
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
				label := m.BackupExportAction()
				if d.mode != 0 {
					label = m.BackupRestoreAction()
				}
				ui.PrimaryButton(c, label).OnClick(func() { a.runBackup(d) })
			})
		})
	})
	if !d.open && !d.busy && a.backup == d {
		a.backup = nil
	}
}
