package app

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type folderSyncDialog struct {
	open, busy                 bool
	dir, password, status, err string
}

func (a *app) openFolderSync() {
	a.settings.open = false
	if a.syncing != nil && a.syncing.busy {
		a.syncing.open = true
		return
	}
	dir, err := a.store.SyncDirectory(context.Background())
	d := &folderSyncDialog{open: true, dir: dir}
	if err != nil {
		d.err = err.Error()
	}
	a.syncing = d
}

func (a *app) chooseSyncFolder(d *folderSyncDialog) {
	win, dir := a.win, d.dir
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, CreateDirectories: true, DefaultPath: dir, Title: "Choose an encrypted sync folder"})
		a.post(func() {
			if a.syncing != d || !d.open || d.busy {
				return
			}
			if err != nil {
				d.err = err.Error()
			} else if len(paths) > 0 {
				d.dir = paths[0]
			}
		})
	}()
}

func (a *app) syncFolderView(c *ui.Context) {
	d := a.syncing
	if d == nil {
		return
	}
	t := c.Theme()
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(470).Gap(14).Children(func() {
			sheetHeader(c, "Encrypted folder sync", "Choose the same shared folder and password on each device. All vault data is encrypted before writing.")
			insetCard(c, "SYNC LOCATION", func() {
				ui.Row(c).Gap(6).Children(func() {
					ui.TextInput(c, &d.dir).Label("Sync folder").Placeholder("Shared folder or iCloud Drive folder").Grow(1).Disabled(d.busy)
					ui.Button(c, "Choose…").Disabled(d.busy).OnClick(func() { a.chooseSyncFolder(d) })
				})
				ui.TextInput(c, &d.password).Label("Sync password").Placeholder("Sync password").Password().Disabled(d.busy)
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			if d.status != "" {
				ui.Text(c, d.status).FontSize(12).TextColor(t.Success)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "Done").OnClick(func() { d.password = ""; d.open = false })
				ui.PrimaryButton(c, "Sync now").Disabled(d.busy || d.dir == "" || d.password == "").OnClick(func() {
					if !filepath.IsAbs(d.dir) {
						d.err = "Enter an absolute folder path."
						return
					}
					dir, password := d.dir, d.password
					d.busy = true
					d.password, d.err, d.status = "", "", "Syncing…"
					go func() {
						n, err := a.store.SyncFolder(context.Background(), dir, password)
						a.post(func() {
							d.busy = false
							d.status = ""
							a.reload()
							if err != nil {
								d.err = err.Error()
								if !d.open {
									a.toast = d.err
								}
								return
							}
							d.status = fmt.Sprintf("Sync complete. Applied %d changes on this device.", n)
							if !d.open {
								a.toast = d.status
							}
						})
					}()
				})
			})
		})
	})
}
