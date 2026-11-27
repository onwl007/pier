package app

import (
	"context"
	"strings"

	"github.com/egoist/mygo/ui"

	"pier/internal/sshconfig"
	"pier/internal/store"
)

// importItem is a host of ~/.ssh/config offered for import.
type importItem struct {
	entry sshconfig.Entry
	host  store.Host // what importing it saves
	pick  bool
	note  string // why it is not picked, or what it lacks
}

// importDialog lists the hosts of ~/.ssh/config to import.
type importDialog struct {
	open    bool
	loading bool
	items   []importItem
	err     string
}

// startImport reads ~/.ssh/config off the main thread and opens the
// dialog with its hosts.
func (a *app) startImport() {
	a.importing = importDialog{open: true, loading: true}
	go func() {
		entries, err := sshconfig.LoadDefault()
		a.post(func() {
			if !a.importing.open {
				return
			}
			a.importing.loading = false
			if err != nil {
				a.importing.err = err.Error()
				return
			}
			a.importing.items = a.planImport(entries)
		})
	}()
}

// planImport turns entries into hosts, picking those not saved already
// and that Pier can reach.
func (a *app) planImport(entries []sshconfig.Entry) []importItem {
	m := a.msg(nil)
	items := make([]importItem, 0, len(entries))
	for _, e := range entries {
		h := hostOf(e)
		it := importItem{entry: e, host: h, pick: true}
		switch {
		case a.findHost(h) != nil:
			it.pick, it.note = false, m.ImportAlreadyAdded()
		case e.ProxyCommand != "":
			it.pick, it.note = false, m.ImportProxyCommandNote()
		}
		items = append(items, it)
	}
	return items
}

// hostOf is the host an entry describes, without its jump hosts.
func hostOf(e sshconfig.Entry) store.Host {
	h := store.Host{
		Label:    e.Alias,
		Address:  e.Address(),
		Port:     e.Port,
		Username: e.User,
		Auth:     store.AuthPassword,
	}
	if h.Label == h.Address {
		h.Label = ""
	}
	if e.IdentityFile != "" {
		h.Auth, h.KeyPath = store.AuthKey, e.IdentityFile
	}
	return h
}

// findHost returns the saved host that h duplicates: one of the same
// label, or of the same address, port and user. Nil when none.
func (a *app) findHost(h store.Host) *store.Host {
	port := h.Port
	if port == 0 {
		port = 22
	}
	for i, x := range a.hosts {
		if h.Label != "" && strings.EqualFold(x.Label, h.Label) ||
			x.Address == h.Address && x.Port == port && x.Username == h.Username {
			return &a.hosts[i]
		}
	}
	return nil
}

// importPicked saves the hosts picked, then links each to its jump hosts:
// other hosts by alias or address, saving any that are not there yet.
func (a *app) importPicked() {
	m := a.msg(nil)
	if a.store == nil {
		a.importing.err = m.CommonDbNotOpen()
		return
	}
	ctx := context.Background()
	saved := map[string]store.Host{} // by alias
	var count int
	var failed []string
	for _, it := range a.importing.items {
		if !it.pick {
			continue
		}
		h, err := a.store.Save(ctx, it.host)
		if err != nil {
			failed = append(failed, it.entry.Alias+": "+err.Error())
			continue
		}
		saved[it.entry.Alias] = h
		count++
	}
	a.reload()
	for _, it := range a.importing.items {
		h, ok := saved[it.entry.Alias]
		if !ok || it.entry.ProxyJump == "" {
			continue
		}
		if err := a.linkJumps(ctx, h, sshconfig.Jumps(it.entry.ProxyJump), saved); err != nil {
			failed = append(failed, it.entry.Alias+": "+err.Error())
		}
	}
	a.reload()
	a.importing = importDialog{}
	switch {
	case len(failed) > 0:
		a.toast = m.ImportToastFailed(count, len(failed), strings.Join(failed, "; "))
	case count == 1:
		a.toast = m.ImportToastOne()
	default:
		a.toast = m.ImportToastMany(count)
	}
}

// linkJumps makes h go through jumps, the first dialed first: h jumps
// through the last, and each through the one before unless it has a jump
// host of its own.
func (a *app) linkJumps(ctx context.Context, h store.Host, jumps []sshconfig.Jump, saved map[string]store.Host) error {
	ids := make([]string, 0, len(jumps))
	for _, j := range jumps {
		jh, err := a.jumpHost(ctx, j, saved)
		if err != nil {
			return err
		}
		ids = append(ids, jh.ID)
	}
	// If any intermediate hop already has a conflicting jump route of its own,
	// keep that shared hop untouched and store the explicit ordered chain on h.
	conflict := false
	for i := len(ids) - 1; i > 0; i-- {
		if via, ok := a.hostByID(ids[i]); ok && via.JumpID != "" && via.JumpID != ids[i-1] {
			conflict = true
			break
		}
	}
	if conflict {
		h.JumpID = store.JoinJumpIDs(ids)
		if _, err := a.store.Save(ctx, h); err != nil {
			return err
		}
		a.reload()
	} else {
		for i := len(ids) - 1; i >= 0; i-- {
			via, _ := a.hostByID(ids[i])
			if i == len(ids)-1 {
				h.JumpID = ids[i]
				if _, err := a.store.Save(ctx, h); err != nil {
					return err
				}
			}
			if i > 0 && via.JumpID == "" {
				via.JumpID = ids[i-1]
				if _, err := a.store.Save(ctx, via); err != nil {
					return err
				}
			}
			a.reload()
		}
	}
	if _, _, err := a.groups.Route(a.hosts, h); err != nil {
		h.JumpID = ""
		a.store.Save(ctx, h)
		a.reload()
		return err
	}
	return nil
}

// jumpHost finds the host a ProxyJump hop names, saving it when it is
// no host yet.
func (a *app) jumpHost(ctx context.Context, j sshconfig.Jump, saved map[string]store.Host) (store.Host, error) {
	if j.User == "" && j.Port == 0 {
		if h, ok := saved[j.Host]; ok {
			return h, nil
		}
	}
	want := store.Host{Address: j.Host, Port: j.Port, Username: j.User}
	if j.User == "" && j.Port == 0 {
		want.Label = j.Host
	}
	if h := a.findHost(want); h != nil {
		return *h, nil
	}
	want.Label = ""
	h, err := a.store.Save(ctx, want)
	if err == nil {
		a.reload()
	}
	return h, err
}

func (a *app) importView(c *ui.Context) {
	d := &a.importing
	if !d.open {
		return
	}
	t := c.Theme()
	m := a.msg(c)
	n := 0
	for _, it := range d.items {
		if it.pick {
			n++
		}
	}
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(490).Gap(14).Children(func() {
			sheetHeader(c, m.ImportTitle(), m.ImportSub())
			switch {
			case d.loading:
				ui.Row(c).Padding(16).Center().Children(func() { ui.Spinner(c) })
			case d.err != "":
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			case len(d.items) == 0:
				ui.Text(c, m.ImportEmpty()).FontSize(12.5).TextColor(t.TextMuted)
			default:
				p := palette(t)
				ui.Scroll(c.Key("importList")).MaxHeight(350).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						for i := range d.items {
							ui.Column(c.Key("impWrap:"+d.items[i].entry.Alias)).Padding(8, 10).Radius(8).Background(p.elevated).Border(1, p.border).Children(func() {
								a.importRow(c, &d.items[i])
							})
						}
					})
				})
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c.Key("importCancel"), m.CommonCancel()).Clicked() {
					d.open = false
				}
				b := ui.PrimaryButton(c.Key("importOK"), m.ImportAction(n)).Disabled(n == 0)
				if b.Clicked() {
					a.importPicked()
				}
			})
		})
	})
}

func (a *app) importRow(c *ui.Context, it *importItem) {
	t := c.Theme()
	m := a.msg(c)
	ui.Column(c.Key("import:" + it.entry.Alias)).Gap(2).Children(func() {
		ui.Checkbox(c.Key("pick"), &it.pick, it.entry.Alias)
		detail := it.host.Target()
		if it.host.KeyPath != "" {
			detail += " · " + m.ImportDetailKey(it.host.KeyPath)
		}
		if it.entry.ProxyJump != "" {
			detail += " · " + m.ImportDetailVia(it.entry.ProxyJump)
		}
		ui.Text(c, detail).FontSize(12).TextColor(t.TextMuted).Padding(0, 0, 0, 24)
		if it.note != "" {
			ui.Text(c, it.note).FontSize(12).TextColor(t.Warning).Padding(0, 0, 0, 24)
		}
	})
}
