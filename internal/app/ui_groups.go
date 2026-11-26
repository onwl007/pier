package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"pier/internal/store"
)

const noGroup = "(No group)"
const inheritJump = "Group default"

type groupDialog struct {
	open, editing, deleting    bool
	draft                      store.Group
	parent, credential, jump   string
	err                        string
}

func (a *app) groupCredentialOptions() ([]string, map[string]string) {
	m := a.msg(nil)
	inherit := m.GroupsInheritCredential()
	labels := []string{inherit}
	ids := map[string]string{inherit: ""}
	for _, item := range a.credentials {
		lbl := a.credentialLabelFor(m, item)
		labels = append(labels, lbl)
		ids[lbl] = item.ID
	}
	return labels, ids
}

func (a *app) groupOptions(exclude string) ([]string, map[string]string) {
	none := a.msg(nil).GroupsNoGroup()
	ids := map[string]string{none: "", noGroup: ""}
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
	return append([]string{none}, labels...), ids
}

func (a *app) groupLabel(id string) string {
	if id == "" {
		return a.msg(nil).GroupsNoGroup()
	}
	return "/ " + a.groups.Path(id)
}

func (a *app) openGroups() {
	if a.store == nil {
		a.toast = a.msg(nil).CommonDbNotOpen()
		return
	}
	a.grouping = groupDialog{open: true}
}

func (a *app) editGroup(g store.Group) {
	m := a.msg(nil)
	labels, ids := a.jumpOptions(store.Host{})
	jump := m.GroupsInheritJump()
	if g.JumpID == store.DirectJump {
		jump = m.HostFormNoJump()
	} else if i := slices.Index(ids, g.JumpID); i > 0 {
		jump = labels[i]
	}
	cred := m.GroupsInheritCredential()
	if item, ok := a.credentialByID(g.CredentialID); ok {
		cred = a.credentialLabelFor(m, item)
	}
	a.grouping = groupDialog{open: true, editing: true, draft: g, parent: a.groupLabel(g.Parent), credential: cred, jump: jump}
}

func (a *app) groupsView(c *ui.Context) {
	d := &a.grouping
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(modalWidth(c, 470)).Gap(14).Children(func() {
			if d.editing {
				title := m.GroupsNewTitle()
				if d.draft.ID != "" {
					title = m.GroupsEditTitle(d.draft.Name)
				}
				sheetHeader(c, title, m.GroupsEditSubtitle())
			} else {
				sheetHeader(c, m.GroupsTitle(), m.GroupsSubtitle())
			}
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			switch {
			case d.deleting:
				ui.Text(c, m.GroupsDeleteConfirm(d.draft.Name)).FontSize(14).FontWeight(500)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(a.openGroups)
					ui.Button(c, m.GroupsDeleteBtn()).OnClick(func() {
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
				credLabels, credIDs := a.groupCredentialOptions()
				jumps, jumpIDs := a.jumpOptions(store.Host{})
				insetCard(c, m.GroupsSecGroup(), func() {
					ui.Form(c, func() {
						ui.Field(c, m.GroupsName(), func() { ui.TextInput(c, &d.draft.Name).AutoFocus() })
						ui.Field(c, m.GroupsParent(), func() { ui.Select(c, &d.parent, parents) })
					})
				})
				insetCard(c, m.GroupsSecDefaults(), func() {
					ui.Form(c, func() {
						ui.Field(c, m.GroupsDefaultUser(), func() { ui.TextInput(c, &d.draft.Username).Placeholder(m.GroupsInheritPlaceholder()) })
						if len(a.credentials) > 0 || d.draft.CredentialID != "" {
							ui.Field(c, m.GroupsDefaultCredential(), func() { ui.Select(c.Key("grpCred"), &d.credential, credLabels) })
						}
						if credIDs[d.credential] == "" {
							ui.Field(c, m.GroupsDefaultKey(), func() { ui.TextInput(c, &d.draft.KeyPath).Placeholder(m.GroupsInheritPlaceholder()) })
						}
						ui.Field(c, m.GroupsDefaultJump(), func() { ui.Select(c, &d.jump, append([]string{m.GroupsInheritJump()}, jumps...)) })
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(a.openGroups)
					ui.PrimaryButton(c, m.GroupsSaveBtn()).OnClick(func() {
						g := d.draft
						g.Parent = parentIDs[d.parent]
						g.CredentialID = credIDs[d.credential]
						g.JumpID = ""
						if i := slices.Index(jumps, d.jump); i == 0 {
							g.JumpID = store.DirectJump
						} else if i > 0 {
							g.JumpID = jumpIDs[i]
						}
						g.Username = strings.TrimSpace(g.Username)
						g.KeyPath = strings.TrimSpace(g.KeyPath)
						if g.CredentialID != "" {
							g.KeyPath = ""
						}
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
							ui.Text(c, m.GroupsEmpty()).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 4)
						}
						for _, label := range labels[1:] {
							g := a.groups[ids[label]]
							ui.Row(c.Key(g.ID)).Padding(8, 10).Gap(8).Radius(8).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
								glyph(c, "folder", iconFolder, 14, t.Accent)
								ui.Text(c, a.groups.Path(g.ID)).FontSize(13).FontWeight(500).Grow(1).SingleLine()
								ui.Button(c, m.CommonEdit()).OnClick(func() { a.editGroup(g) })
								ui.Button(c, m.CommonDelete()).OnClick(func() { d.draft = g; d.deleting = true })
							})
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
					ui.Button(c, m.GroupsNewBtn()).OnClick(func() { a.editGroup(store.Group{}) })
					ui.PrimaryButton(c, m.CommonDone()).OnClick(func() { d.open = false })
				})
			}
		})
	})
}
