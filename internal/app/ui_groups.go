package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"mygoterm/internal/store"
)

const noGroup = "(No group)"
const inheritJump = "Group default"

type groupDialog struct {
	open, editing, deleting bool
	draft                   store.Group
	parent, jump, err       string
}

func (a *app) groupOptions(exclude string) ([]string, map[string]string) {
	ids := map[string]string{noGroup: ""}
	var labels []string
	for id := range a.groups {
		path := a.groups.Path(id)
		if exclude != "" && (id == exclude || strings.HasPrefix(path, a.groups.Path(exclude)+" / ")) {
			continue
		}
		label := "/ " + path
		ids[label] = id
		labels = append(labels, label)
	}
	slices.Sort(labels)
	return append([]string{noGroup}, labels...), ids
}

func (a *app) groupLabel(id string) string {
	if id == "" {
		return noGroup
	}
	return "/ " + a.groups.Path(id)
}

func (a *app) openGroups() {
	if a.store == nil {
		a.toast = "The database is not open."
		return
	}
	a.grouping = groupDialog{open: true}
}
func (a *app) editGroup(g store.Group) {
	labels, ids := a.jumpOptions(store.Host{})
	jump := inheritJump
	if g.JumpID == store.DirectJump {
		jump = noJump
	} else if i := slices.Index(ids, g.JumpID); i > 0 {
		jump = labels[i]
	}
	a.grouping = groupDialog{open: true, editing: true, draft: g, parent: a.groupLabel(g.Parent), jump: jump}
}

func (a *app) groupsView(c *ui.Context) {
	d := &a.grouping
	t := c.Theme()
	p := palette(t)
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(470).Gap(14).Children(func() {
			if d.editing {
				title := "New host group"
				if d.draft.ID != "" {
					title = "Edit group · " + d.draft.Name
				}
				sheetHeader(c, title, "Hosts and subgroups inherit default username, key file and jump host.")
			} else {
				sheetHeader(c, "Host groups", "Organize hosts into nested folders with shared connection defaults.")
			}
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			switch {
			case d.deleting:
				ui.Text(c, "Delete “"+d.draft.Name+"”?").FontSize(14).FontWeight(500)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(a.openGroups)
					ui.Button(c, "Delete group").OnClick(func() {
						if err := a.store.DeleteGroup(context.Background(), d.draft.ID); err != nil {
							d.err = err.Error()
							return
						}
						a.reload()
						a.openGroups()
					})
				})
			case d.editing:
				parents, parentIDs := a.groupOptions(d.draft.ID)
				jumps, jumpIDs := a.jumpOptions(store.Host{})
				insetCard(c, "GROUP", func() {
					ui.Form(c, func() {
						ui.Field(c, "Name", func() { ui.TextInput(c, &d.draft.Name).AutoFocus() })
						ui.Field(c, "Parent group", func() { ui.Select(c, &d.parent, parents) })
					})
				})
				insetCard(c, "INHERITED DEFAULTS", func() {
					ui.Form(c, func() {
						ui.Field(c, "Default username", func() { ui.TextInput(c, &d.draft.Username).Placeholder("Inherit") })
						ui.Field(c, "Default key file", func() { ui.TextInput(c, &d.draft.KeyPath).Placeholder("Inherit") })
						ui.Field(c, "Default jump host", func() { ui.Select(c, &d.jump, append([]string{inheritJump}, jumps...)) })
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(a.openGroups)
					ui.PrimaryButton(c, "Save group").OnClick(func() {
						g := d.draft
						g.Parent = parentIDs[d.parent]
						g.JumpID = ""
						if i := slices.Index(jumps, d.jump); i == 0 {
							g.JumpID = store.DirectJump
						} else if i > 0 {
							g.JumpID = jumpIDs[i]
						}
						g.Username = strings.TrimSpace(g.Username)
						g.KeyPath = strings.TrimSpace(g.KeyPath)
						if g.ID != "" {
							candidate := maps.Clone(a.groups)
							candidate[g.ID] = g
							for _, h := range a.hosts {
								if _, _, err := candidate.Route(a.hosts, h); err != nil {
									if _, _, oldErr := a.groups.Route(a.hosts, h); oldErr == nil {
										d.err = h.Title() + ": " + err.Error()
										return
									}
								}
							}
						}
						if _, err := a.store.SaveGroup(context.Background(), g); err != nil {
							d.err = err.Error()
							return
						}
						a.reload()
						a.openGroups()
					})
				})
			default:
				labels, ids := a.groupOptions("")
				ui.Scroll(c).MaxHeight(300).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						if len(labels) <= 1 {
							ui.Text(c, "No host groups yet. Create one to share defaults across hosts.").FontSize(12.5).TextColor(t.TextMuted).Padding(8, 4)
						}
						for _, label := range labels[1:] {
							g := a.groups[ids[label]]
							ui.Row(c.Key(g.ID)).Padding(8, 10).Gap(8).Radius(8).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
								glyph(c, "folder", iconFolder, 14, t.Accent)
								ui.Text(c, a.groups.Path(g.ID)).FontSize(13).FontWeight(500).Grow(1).SingleLine()
								ui.Button(c, "Edit").OnClick(func() { a.editGroup(g) })
								ui.Button(c, "Delete").OnClick(func() { d.draft = g; d.deleting = true })
							})
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
					ui.Button(c, "New group").OnClick(func() { a.editGroup(store.Group{}) })
					ui.PrimaryButton(c, "Done").OnClick(func() { d.open = false })
				})
			}
		})
	})
}
