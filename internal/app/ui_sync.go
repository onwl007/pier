package app

import (
	"context"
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
	title := a.msg(nil).SyncChooseFolderTitle()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Directory: true, CreateDirectories: true, DefaultPath: dir, Title: title})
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
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("syncModal")).Width(modalWidth(c, 470)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
			sheetHeader(c, m.SyncTitle(), m.SyncSub())
			insetCard(c, m.SyncSecLocation(), func() {
				ui.Row(c).Gap(6).Children(func() {
					ui.TextInput(c, &d.dir).Label(m.SyncFolderLabel()).Placeholder(m.SyncFolderPlaceholder()).Grow(1).Disabled(d.busy)
					ui.Button(c, m.CommonChooseEllipsis()).Disabled(d.busy).OnClick(func() { a.chooseSyncFolder(d) })
				})
				ui.TextInput(c, &d.password).Label(m.SyncPasswordLabel()).Placeholder(m.SyncPasswordLabel()).Password().Disabled(d.busy)
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			if d.status != "" {
				ui.Text(c, d.status).FontSize(12).TextColor(t.Success)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, m.CommonDone()).OnClick(func() { d.password = ""; d.open = false })
				ui.PrimaryButton(c, m.SyncNow()).Disabled(d.busy || d.dir == "" || d.password == "").OnClick(func() {
					if !filepath.IsAbs(d.dir) {
						d.err = m.SyncErrAbsDir()
						return
					}
					dir, password := d.dir, d.password
					d.busy = true
					d.password, d.err, d.status = "", "", m.SyncingStatus()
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
							d.status = m.SyncComplete(n)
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
