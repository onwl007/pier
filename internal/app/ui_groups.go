package app

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	"pier/internal/sshx"
	"pier/internal/store"
)

const noGroup = "(No group)"
const inheritJump = "Group default"

type groupDialog struct {
	open, editing, deleting bool
	draft                   store.Group
	parent, credential      string
	jump                    string
	chainMode               bool
	chain                   []string
	nextStep                string
	proxyChoice             string
	proxyURL                string
	err                     string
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

func (a *app) groupProxyOptions() ([]string, map[string]string) {
	m := a.msg(nil)
	inh := m.GroupsInheritProxy()
	none := m.HostFormProxyNone()
	custom := m.HostFormProxyCustom()
	labels := []string{inh, none}
	modes := map[string]string{inh: "", none: store.DirectProxy}
	for _, p := range a.proxies {
		lbl := a.proxyLabelFor(m, p)
		for slices.Contains(labels, lbl) {
			lbl += " "
		}
		labels = append(labels, lbl)
		modes[lbl] = "id:" + p.ID
	}
	labels = append(labels, custom)
	modes[custom] = "custom"
	return labels, modes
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
	var chainMode bool
	var chain []string
	steps := store.SplitJumpIDs(g.JumpID)
	if len(steps) >= 2 {
		chainMode = true
		chain = steps
	} else if g.JumpID == store.DirectJump {
		jump = m.HostFormNoJump()
	} else if len(steps) == 1 {
		if i := slices.Index(ids, steps[0]); i > 0 {
			jump = labels[i]
		}
	}

	cred := m.GroupsInheritCredential()
	if item, ok := a.credentialByID(g.CredentialID); ok {
		cred = a.credentialLabelFor(m, item)
	}

	proxyChoice := m.GroupsInheritProxy()
	proxyURL := g.ProxyURL
	if g.ProxyURL == store.DirectProxy {
		proxyChoice = m.HostFormProxyNone()
		proxyURL = ""
	} else if p, ok := a.proxyByID(g.ProxyID); ok {
		proxyChoice = a.proxyLabelFor(m, p)
		proxyURL = ""
	} else if g.ProxyURL != "" {
		proxyChoice = m.HostFormProxyCustom()
	}

	a.grouping = groupDialog{
		open:        true,
		editing:     true,
		draft:       g,
		parent:      a.groupLabel(g.Parent),
		credential:  cred,
		jump:        jump,
		chainMode:   chainMode,
		chain:       chain,
		proxyChoice: proxyChoice,
		proxyURL:    proxyURL,
	}
}

func (a *app) groupsView(c *ui.Context) {
	d := &a.grouping
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("groupsModal")).Width(modalWidth(c, 480)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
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
				proxyLabels, proxyModes := a.groupProxyOptions()
				jumps, jumpIDs := a.jumpOptions(store.Host{})
				ui.Scroll(c).MaxHeight(420).Children(func() {
					ui.Column(c).Gap(12).Children(func() {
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
								if d.chainMode {
									ui.Field(c, m.HostFormChainSteps(), func() {
										a.chainEditor(c, "grp", "", &d.chain, &d.nextStep, func() {
											d.chainMode = false
											d.chain = nil
											d.jump = m.GroupsInheritJump()
										})
									})
								} else {
									selectLabels := append([]string{m.GroupsInheritJump()}, jumps...)
									selectedHopID := ""
									if i := slices.Index(jumps, d.jump); i > 0 {
										selectedHopID = jumpIDs[i]
									}
									ui.Field(c, m.GroupsDefaultJump(), func() {
										ui.Row(c).Gap(6).Children(func() {
											ui.Select(c.Key("grpJump"), &d.jump, selectLabels).Grow(1)
											if selectedHopID != "" && len(jumps) > 2 {
												ui.Button(c.Key("grpAddHop"), m.HostFormAddHop()).OnClick(func() {
													d.chainMode = true
													d.chain = []string{selectedHopID}
												})
											}
										})
									})
								}

								if !slices.Contains(proxyLabels, d.proxyChoice) {
									d.proxyChoice = proxyLabels[0]
								}
								pMode := proxyModes[d.proxyChoice]
								ui.Field(c, m.GroupsDefaultProxy(), func() {
									ui.Select(c.Key("grpProxy"), &d.proxyChoice, proxyLabels).OnChange(func() {
										if proxyModes[d.proxyChoice] != "custom" {
											d.proxyURL = ""
										}
									})
								})
								if pMode == "custom" || strings.TrimSpace(d.proxyURL) != "" {
									ui.Field(c, m.HostFormProxyURL(), func() {
										ui.TextInput(c.Key("grpProxyURL"), &d.proxyURL).Placeholder(m.HostFormProxyPlaceholder())
									})
								}
							})
						})
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(a.openGroups)
					ui.PrimaryButton(c, m.GroupsSaveBtn()).OnClick(func() {
						g := d.draft
						g.Parent = parentIDs[d.parent]
						g.CredentialID = credIDs[d.credential]
						g.JumpID = ""
						if d.chainMode && len(d.chain) > 0 {
							g.JumpID = store.JoinJumpIDs(d.chain)
						} else if i := slices.Index(jumps, d.jump); i == 0 {
							g.JumpID = store.DirectJump
						} else if i > 0 {
							g.JumpID = jumpIDs[i]
						}

						pMode := proxyModes[d.proxyChoice]
						rawURL := strings.TrimSpace(d.proxyURL)
						g.ProxyID, g.ProxyURL = "", ""
						switch {
						case strings.HasPrefix(pMode, "id:"):
							g.ProxyID = strings.TrimPrefix(pMode, "id:")
						case pMode == "custom" || rawURL != "":
							if rawURL != "" {
								if _, err := sshx.ParseProxy(rawURL); err != nil {
									d.err = err.Error()
									return
								}
							}
							g.ProxyURL = rawURL
						case pMode == store.DirectProxy:
							g.ProxyURL = store.DirectProxy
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
