package app

import (
	"context"
	"fmt"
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
		a.toast = "The database is not open."
		return
	}
	a.backup = &backupDialog{open: true}
}

func (a *app) chooseBackup(d *backupDialog) {
	mode := d.mode
	win := a.win
	go func() {
		var path string
		var err error
		filters := []mygo.FileFilter{{Name: "MyGoTerm encrypted backup", Extensions: []string{"mgtbackup"}}}
		if mode == 0 {
			path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "Save encrypted backup", DefaultPath: "MyGoTerm.mgtbackup", Filters: filters})
		} else {
			var paths []string
			paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "Open encrypted backup", Filters: filters})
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
	if d.path == "" {
		d.err = "Choose a backup file."
		return
	}
	if d.password == "" {
		d.err = "Enter the backup password."
		return
	}
	if d.mode == 0 && d.password != d.confirmation {
		d.err = "The passwords do not match."
		return
	}
	path, password, mode := d.path, d.password, d.mode
	d.busy = true
	d.err = ""
	d.password = ""
	d.confirmation = ""
	go func() {
		var err error
		message := "Encrypted backup saved."
		if mode == 0 {
			err = a.store.ExportBackup(context.Background(), path, password)
		} else {
			var n int
			n, err = a.store.ImportBackup(context.Background(), path, password)
			message = fmt.Sprintf("Restored %d records.", n)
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
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(470).Gap(14).Children(func() {
			sheetHeader(c, "Encrypted backup", "Argon2id + secretbox encrypted portable .mgtbackup archive.")
			if d.busy {
				ui.Row(c).Padding(16).Center().Children(func() { ui.Spinner(c) })
				return
			}
			ui.Segmented(c, &d.mode, "Export", "Restore").OnChange(func() { d.path = ""; d.password = ""; d.confirmation = ""; d.err = "" })
			desc := "Includes saved hosts, groups, snippets, forwards, passwords and library keys. External key files are referenced by path."
			if d.mode != 0 {
				desc = "Restore missing records. Records already present keep their current values."
			}
			ui.Text(c, desc).FontSize(12).TextColor(t.TextMuted)
			insetCard(c, "ARCHIVE & PASSWORD", func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Button(c, "Choose file…").OnClick(func() { a.chooseBackup(d) })
					if d.path != "" {
						ui.Text(c, filepath.Base(d.path)).Font("monospace").FontSize(12).Tooltip(d.path).SingleLine()
					}
				})
				ui.TextInput(c, &d.password).Password().Label("Backup password").Placeholder("Backup password").OnChange(func() { d.err = "" })
				if d.mode == 0 {
					ui.TextInput(c, &d.confirmation).Password().Label("Confirm password").Placeholder("Confirm password").OnChange(func() { d.err = "" })
				}
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "Cancel").OnClick(func() { d.open = false })
				label := "Export backup"
				if d.mode != 0 {
					label = "Restore backup"
				}
				ui.PrimaryButton(c, label).OnClick(func() { a.runBackup(d) })
			})
		})
	})
	if !d.open && !d.busy && a.backup == d {
		a.backup = nil
	}
}
