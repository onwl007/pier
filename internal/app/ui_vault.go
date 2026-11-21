package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"mygoterm/internal/store"
)

const (
	sidebarWidth   = 224
	inspectorWidth = 280
	tabBarHeight   = 42
)

type groupDefaults struct {
	user, userFrom string
	key, keyFrom   string
	jump, jumpFrom string
}

func (a *app) groupLineage(id string) []store.Group {
	var chain []store.Group
	seen := make(map[string]bool)
	for id != "" && !seen[id] {
		g, ok := a.groups[id]
		if !ok {
			break
		}
		seen[id] = true
		chain = append(chain, g)
		id = g.Parent
	}
	slices.Reverse(chain)
	return chain
}

func (a *app) childGroups(parentID string) []store.Group {
	var out []store.Group
	for _, g := range a.groups {
		if g.Parent == parentID {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(x, y store.Group) int {
		return cmp.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	return out
}

func (a *app) isGroupOrDescendant(groupID, ancestorID string) bool {
	if ancestorID == "" {
		return true
	}
	return slices.ContainsFunc(a.groupLineage(groupID), func(g store.Group) bool { return g.ID == ancestorID })
}

func (a *app) countHostsInGroup(groupID string) int {
	n := 0
	for _, h := range a.hosts {
		if a.isGroupOrDescendant(h.GroupID, groupID) {
			n++
		}
	}
	return n
}

func (a *app) resolveGroupDefaults(groupID string) groupDefaults {
	chain := a.groupLineage(groupID)
	slices.Reverse(chain)
	var d groupDefaults
	for _, g := range chain {
		if d.user == "" && g.Username != "" {
			d.user, d.userFrom = g.Username, g.Name
		}
		if d.key == "" && g.KeyPath != "" {
			d.key, d.keyFrom = g.KeyPath, g.Name
		}
		if d.jump == "" && g.JumpID != "" {
			if g.JumpID == store.DirectJump {
				d.jump, d.jumpFrom = "Direct", g.Name
			} else if j, ok := a.hostByID(g.JumpID); ok {
				d.jump, d.jumpFrom = j.Title(), g.Name
			}
		}
	}
	return d
}

func (a *app) selectVaultSection(sec string) {
	a.active = -1
	a.sidebarHidden = false
	a.vaultSection = sec
	a.inspectGroup = ""
	if _, ok := a.groups[sec]; ok {
		if a.expandedGroups == nil {
			a.expandedGroups = make(map[string]bool)
		}
		for _, g := range a.groupLineage(sec) {
			a.expandedGroups[g.ID] = true
		}
		// Keep selected host only if it belongs to this group; otherwise clear so canvas stays wide.
		if a.selected != "" {
			if h, ok := a.hostByID(a.selected); !ok || !a.isGroupOrDescendant(h.GroupID, sec) {
				a.selected = ""
			}
		}
		return
	}
	if sec == "keychain" {
		if a.library == nil {
			a.library = &credentialDialog{}
		}
		if a.store != nil {
			if err := a.store.RetryCredentialCleanup(context.Background()); err != nil {
				a.library.err = err.Error()
			}
		}
	}
	if sec == "snippets" {
		a.snippets.open = false
		if a.store != nil {
			a.loadSnippets()
		}
	}
}

func (a *app) activeForwardCount() int {
	n := 0
	for _, f := range a.forwardRuns {
		if f != nil && f.cancel != nil {
			n++
		}
	}
	return n
}

func (a *app) recentHostCount() int {
	n := 0
	for _, h := range a.hosts {
		if h.LastConnected > 0 {
			n++
		}
	}
	return n
}

// sidebar renders a calm, uncluttered macOS / Win11 / Linux source list.
// Navigation lives here; open sessions live exclusively in the top tab bar.
func (a *app) sidebar(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	bar := c.TitleBar()

	ui.Column(c).Fill().Children(func() {
		topH := max(bar.Height, tabBarHeight)
		topLeftPad := max(bar.Left+6, 12)
		ui.Row(c.Key("sidebarTop")).Height(topH).Padding(0, 8, 0, topLeftPad).AlignItems(ui.Center).DragWindow().Children(func() {
			if bar.Left == 0 {
				ui.Text(c, "MyGoTerm").FontSize(12.5).FontWeight(600).TextColor(t.TextMuted).SingleLine()
			}
			ui.Spacer(c)
			ghostIconButton(c, "hideSidebar", "Hide sidebar", "Hide sidebar ("+modKey()+"\\)",
				"sidebar.leading", iconSidebar, false, t.TextMuted, func() { a.sidebarHidden = true })
		})

		ui.Row(c.Key("searchRow")).Padding(0, 10, 10, 10).Children(func() {
			ui.SearchField(c.Key("search"), &a.query).Placeholder("Search…").Grow(1)
		})

		if a.loadErr != "" {
			ui.Text(c, a.loadErr).FontSize(11.5).TextColor(t.Danger).Padding(0, 12, 6, 12)
		}

		ui.Scroll(c.Key("sourceList")).Grow(1).Padding(0, 8, 8, 8).Children(func() {
			ui.Column(c).Gap(18).Children(func() {
				// Primary Vault navigation
				ui.Column(c.Key("secVault")).Gap(2).Children(func() {
					a.sidebarNavRow(c, "navHosts", "Hosts", "Hosts", "server.rack", iconServer,
						a.active == -1 && a.vaultSection == "", fmt.Sprintf("%d", len(a.hosts)), ui.Transparent,
						func() { a.selectVaultSection("") })
					a.sidebarNavRow(c, "navRecent", "Recent", "Recent", "clock", iconClock,
						a.active == -1 && a.vaultSection == "recent", fmt.Sprintf("%d", a.recentHostCount()), ui.Transparent,
						func() { a.selectVaultSection("recent") })
					a.sidebarNavRow(c, "navKeychain", "Keys & identities", "Keychain", "key", iconKey,
						a.active == -1 && a.vaultSection == "keychain", fmt.Sprintf("%d", len(a.credentials)), ui.Transparent,
						func() { a.selectVaultSection("keychain") })
					a.sidebarNavRow(c, "navSnippets", "Snippets", "Snippets", "chevron.left.forwardslash.chevron.right", iconCode,
						a.active == -1 && a.vaultSection == "snippets", fmt.Sprintf("%d", len(a.savedSnippets)), ui.Transparent,
						func() { a.selectVaultSection("snippets") })
					activeFwd := a.activeForwardCount()
					fwdBadge := fmt.Sprintf("%d", len(a.savedForwards))
					fwdBg := ui.Transparent
					if activeFwd > 0 {
						fwdBadge = fmt.Sprintf("%d", activeFwd)
						fwdBg = t.Success.Alpha(0.18)
					}
					a.sidebarNavRow(c, "navForwards", "Vault port forwards", "Port Forwards", "arrow.up.right", iconForward,
						a.active == -1 && a.vaultSection == "forwards", fwdBadge, fwdBg,
						func() { a.selectVaultSection("forwards") })
				})

				// Nested Groups Tree (the single source of truth for group navigation)
				ui.Column(c.Key("secGroups")).Gap(2).Children(func() {
					ui.Row(c).Padding(0, 4, 2, 4).AlignItems(ui.Center).Children(func() {
						grpHdr := ui.ButtonBase(c.Key("groups")).Label("Groups").Tooltip("Manage host groups").Padding(2, 4).Radius(5).Grow(1).Justify(ui.Start)
						if grpHdr.Hovered() {
							grpHdr.Background(p.hover)
						}
						grpHdr.Children(func() { sectionCaption(c, "GROUPS") })
						grpHdr.OnClick(a.openGroups)

						addGrp := ui.ButtonBase(c.Key("addGroupQuick")).Label("Add host group").Tooltip("New host group").Size(22, 22).Center().Radius(5).Margin(0, 2, 0, 0)
						if addGrp.Hovered() {
							addGrp.Background(p.hover)
						}
						addGrp.Children(func() { glyph(c, "plus", iconPlus, 12, t.TextMuted) })
						addGrp.OnClick(func() { a.editGroup(store.Group{}) })
					})
					if len(a.childGroups("")) == 0 {
						ui.Text(c, "No groups yet").FontSize(11.5).TextColor(p.tertiary).Padding(2, 8)
					} else {
						a.sidebarGroupTree(c, "", 0)
					}
				})
			})
		})

		// Minimal footer utility strip
		ui.Divider(c)
		ui.Row(c.Key("sidebarFooter")).Height(38).Padding(0, 8).Gap(2).AlignItems(ui.Center).Children(func() {
			localBtn := ui.ButtonBase(c.Key("local")).Label("Local shell").Tooltip("Open local shell").Height(28).Padding(0, 8).Gap(6).Radius(6).AlignItems(ui.Center)
			if localBtn.Hovered() {
				localBtn.Background(p.hover)
			}
			localBtn.Children(func() {
				glyph(c, "terminal", iconTerminal, 13, t.TextMuted)
				ui.Text(c, "Local shell").FontSize(12).TextColor(t.TextMuted).SingleLine()
			})
			localBtn.OnClick(a.localShell)

			ui.Spacer(c)

			ghostIconButton(c, "backups", "Backups", "Encrypted backups", "archivebox", iconArchive, false, t.TextMuted, a.openBackup)
			ghostIconButton(c, "sync", "Folder sync", "Encrypted folder sync", "icloud", iconCloud, false, t.TextMuted, a.openFolderSync)
			if a.lock.verifier != nil {
				ghostIconButton(c, "lockNow", "Lock app", "Lock app ("+modKey()+"⇧L)", "lock", iconLock, false, t.TextMuted, a.lockNow)
			}
			ghostIconButton(c, "settings", "Settings", "Settings ("+modKey()+",)", "gearshape", iconSettings, false, t.TextMuted, a.openSettings)
		})
	})
}

func (a *app) sidebarNavRow(c *ui.Context, key, label, text, sfName string, fallback *ui.SVG, active bool, badge string, badgeBg ui.Color, onClick func()) {
	t := c.Theme()
	p := palette(t)
	row := ui.ButtonBase(c.Key(key)).Label(label).Height(30).Padding(0, 8).Gap(8).Radius(6).AlignItems(ui.Center).Justify(ui.Start)
	switch {
	case active:
		row.Background(p.accentSoft)
	case row.Hovered():
		row.Background(p.hover)
	}
	fg := t.Text
	icColor := t.TextMuted
	weight := 400
	if active {
		fg = t.Accent
		icColor = t.Accent
		weight = 500
	}
	row.Children(func() {
		glyph(c, sfName, fallback, 14, icColor)
		ui.Text(c, text).FontSize(13).FontWeight(weight).TextColor(fg).Grow(1).SingleLine()
		if badge != "" && badge != "0" {
			if badgeBg != ui.Transparent {
				pill(c, badge, badgeBg, t.Success)
			} else {
				ui.Text(c, badge).FontSize(11).TextColor(p.tertiary).SingleLine()
			}
		}
	})
	row.OnClick(onClick)
}

func (a *app) sidebarGroupTree(c *ui.Context, parentID string, depth int) {
	t := c.Theme()
	p := palette(t)
	for _, g := range a.childGroups(parentID) {
		kids := a.childGroups(g.ID)
		expanded := a.expandedGroups[g.ID]
		active := a.active == -1 && a.vaultSection == g.ID
		leftPad := float32(6 + min(depth, 4)*14)

		row := ui.Row(c.Key("grpRow-"+g.ID)).Height(29).Padding(0, 8, 0, leftPad).Gap(4).Radius(6).AlignItems(ui.Center)
		switch {
		case active:
			row.Background(p.accentSoft)
		case row.Hovered():
			row.Background(p.hover)
		}
		row.ContextMenu(func(m *ui.Menu) {
			if m.Item("Open group").Chosen() {
				a.selectVaultSection(g.ID)
			}
			if m.Item("Edit group…").Chosen() {
				a.editGroup(g)
			}
			if m.Item("New subgroup…").Chosen() {
				a.editGroup(store.Group{Parent: g.ID})
			}
			m.Separator()
			if m.Item("Delete group…").Danger().Chosen() {
				a.grouping = groupDialog{open: true, deleting: true, draft: g}
			}
		})
		row.Children(func() {
			if len(kids) > 0 {
				chev := ui.ButtonBase(c.Key("exp-"+g.ID)).Label("Toggle " + g.Name).Size(16, 18).Center().Radius(4)
				if chev.Hovered() {
					chev.Background(p.hover)
				}
				chev.Children(func() {
					if expanded {
						glyph(c, "chevron.down", iconChevronDown, 10, p.tertiary)
					} else {
						glyph(c, "chevron.right", iconChevronNext, 10, p.tertiary)
					}
				})
				chev.OnClick(func() {
					if a.expandedGroups == nil {
						a.expandedGroups = make(map[string]bool)
					}
					a.expandedGroups[g.ID] = !a.expandedGroups[g.ID]
				})
			} else {
				ui.Box(c).Size(16, 1)
			}

			hit := ui.ButtonBase(c.Key("openGrp-"+g.ID)).Label("Group " + g.Name).Grow(1).Height(28).Gap(6).AlignItems(ui.Center).Justify(ui.Start)
			fg := t.Text
			ic := t.TextMuted
			weight := 400
			if active {
				fg = t.Accent
				ic = t.Accent
				weight = 500
			}
			hit.Children(func() {
				glyph(c, "folder", iconFolder, 13, ic)
				ui.Text(c, g.Name).FontSize(12.5).FontWeight(weight).TextColor(fg).Grow(1).SingleLine()
				if n := a.countHostsInGroup(g.ID); n > 0 {
					ui.Text(c, fmt.Sprintf("%d", n)).FontSize(11).TextColor(p.tertiary).SingleLine()
				}
			})
			hit.OnClick(func() { a.selectVaultSection(g.ID) })
		})

		if len(kids) > 0 && expanded {
			a.sidebarGroupTree(c, g.ID, depth+1)
		}
	}
}

// home renders the Vault workspace.
func (a *app) home(c *ui.Context) {
	t := c.Theme()
	p := palette(t)

	switch a.vaultSection {
	case "keychain":
		a.vaultKeychainView(c)
		return
	case "snippets":
		a.vaultSnippetsView(c)
		return
	case "forwards":
		a.vaultForwardsView(c)
		return
	}

	showInspector := false
	if a.inspectGroup != "" {
		_, showInspector = a.groups[a.inspectGroup]
	}
	if !showInspector && a.selected != "" {
		_, showInspector = a.hostByID(a.selected)
	}

	ui.Row(c.Key("vaultShell")).Grow(1).AlignItems(ui.Stretch).Children(func() {
		ui.Column(c.Key("vaultCanvas")).Grow(1).Basis(0).Background(p.canvas).Children(func() {
			a.vaultHeader(c)
			a.vaultHostsBody(c, showInspector)
		})
		if showInspector {
			ui.Divider(c)
			ui.Column(c.Key("vaultInspector")).Width(inspectorWidth).Background(t.Background).Children(func() {
				a.inspectorView(c)
			})
		}
	})
}

// vaultHeader is a single crisp 50px bar: Breadcrumb/Title + count on the left,
// icon-only Grid/List switch, Import, and + New Host on the right.
func (a *app) vaultHeader(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	g, inGroup := a.groups[a.vaultSection]
	visibleCount := len(a.vaultVisibleHosts())

	ui.Row(c.Key("vaultHeader")).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
		// Left: Breadcrumb / Title + inline count
		ui.Row(c).Grow(1).Gap(6).AlignItems(ui.Center).Children(func() {
			if inGroup {
				lineage := a.groupLineage(g.ID)
				rootBtn := ui.ButtonBase(c.Key("bcRoot")).Label("All Hosts").Padding(2, 4).Radius(4).Justify(ui.Start)
				if rootBtn.Hovered() {
					rootBtn.Background(p.hover)
				}
				rootBtn.Children(func() {
					ui.Text(c, "All Hosts").FontSize(15).FontWeight(500).TextColor(t.TextMuted).SingleLine()
				})
				rootBtn.OnClick(func() { a.selectVaultSection("") })

				for i, node := range lineage {
					ui.Text(c, "›").FontSize(14).TextColor(p.tertiary).SingleLine()
					if i == len(lineage)-1 {
						ui.Text(c, node.Name).FontSize(15.5).FontWeight(600).SingleLine().Shrink(1)
					} else {
						crumb := ui.ButtonBase(c.Key("bc-"+node.ID)).Label(node.Name).Padding(2, 4).Radius(4).Justify(ui.Start)
						if crumb.Hovered() {
							crumb.Background(p.hover)
						}
						crumb.Children(func() {
							ui.Text(c, node.Name).FontSize(15).FontWeight(500).TextColor(t.TextMuted).SingleLine()
						})
						crumb.OnClick(func() { a.selectVaultSection(node.ID) })
					}
				}
			} else if a.vaultSection == "recent" {
				ui.Text(c, "Recent").FontSize(16).FontWeight(600).SingleLine()
			} else {
				ui.Text(c, "All Hosts").FontSize(16).FontWeight(600).SingleLine()
			}
			if visibleCount > 0 {
				pill(c, fmt.Sprintf("%d", visibleCount), t.Surface, t.TextMuted)
			}
		})

		// Right: compact icon view switch + Import + primary New Host
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			ui.Row(c.Key("viewMode")).Padding(2).Gap(2).Radius(7).Background(t.Surface).Border(1, p.border).Children(func() {
				gridBtn := ui.ButtonBase(c.Key("modeGrid")).Label("Grid view").Tooltip("Card grid").Size(26, 22).Center().Radius(5)
				if !a.vaultListMode {
					gridBtn.Background(p.elevated)
				} else if gridBtn.Hovered() {
					gridBtn.Background(p.hover)
				}
				gridBtn.Children(func() {
					ic := t.TextMuted
					if !a.vaultListMode {
						ic = t.Text
					}
					glyph(c, "square.grid.2x2", iconGrid, 12, ic)
				})
				gridBtn.OnClick(func() { a.vaultListMode = false })

				listBtn := ui.ButtonBase(c.Key("modeList")).Label("List view").Tooltip("Compact list").Size(26, 22).Center().Radius(5)
				if a.vaultListMode {
					listBtn.Background(p.elevated)
				} else if listBtn.Hovered() {
					listBtn.Background(p.hover)
				}
				listBtn.Children(func() {
					ic := t.TextMuted
					if a.vaultListMode {
						ic = t.Text
					}
					glyph(c, "list.bullet", iconList, 12, ic)
				})
				listBtn.OnClick(func() { a.vaultListMode = true })
			})

			ghostIconButton(c, "importBtn", "Import ~/.ssh/config…", "Import from ~/.ssh/config",
				"square.and.arrow.down", iconImport, false, t.TextMuted, a.startImport)

			ui.PrimaryButton(c.Key("newHostBtn"), "+ New Host").Tooltip("New host (" + modKey() + "N)").OnClick(func() {
				a.newHost()
				if inGroup {
					a.form.group = a.groupLabel(g.ID)
				}
			})
		})
	})
}

func (a *app) vaultVisibleHosts() []store.Host {
	hosts := a.filteredHosts()
	switch a.vaultSection {
	case "":
		return hosts
	case "recent":
		var out []store.Host
		for _, h := range hosts {
			if h.LastConnected > 0 {
				out = append(out, h)
			}
		}
		slices.SortStableFunc(out, func(x, y store.Host) int { return cmp.Compare(y.LastConnected, x.LastConnected) })
		return out
	default:
		var out []store.Host
		for _, h := range hosts {
			if a.isGroupOrDescendant(h.GroupID, a.vaultSection) {
				out = append(out, h)
			}
		}
		return out
	}
}

func (a *app) gridColumns(c *ui.Context, showInspector bool) int {
	w, _ := c.Size()
	avail := w
	if !a.sidebarHidden {
		avail -= sidebarWidth
	}
	if showInspector {
		avail -= inspectorWidth
	}
	switch {
	case avail >= 900:
		return 3
	case avail >= 560:
		return 2
	default:
		return 1
	}
}

func (a *app) vaultHostsBody(c *ui.Context, showInspector bool) {
	t := c.Theme()
	p := palette(t)
	q := strings.TrimSpace(a.query)
	g, inGroup := a.groups[a.vaultSection]
	cols := a.gridColumns(c, showInspector)

	if len(a.hosts) == 0 && len(a.groups) == 0 && a.loadErr == "" {
		ui.Column(c.Key("vaultEmpty")).Grow(1).Center().Gap(12).Padding(32).Children(func() {
			ui.Box(c).Size(52, 52).Radius(14).Background(t.Surface).Border(1, p.border).Center().Children(func() {
				glyph(c, "terminal", iconTerminal, 24, t.Accent)
			})
			ui.Text(c, "Welcome to MyGoTerm").FontSize(20).FontWeight(600)
			ui.Text(c, "Add your first SSH host or import existing profiles from ~/.ssh/config.").FontSize(13).TextColor(t.TextMuted).MaxWidth(420).TextAlign(ui.Center)
			ui.Row(c).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				ui.Button(c.Key("importEmpty"), "Import ~/.ssh/config…").OnClick(a.startImport)
				ui.PrimaryButton(c.Key("newEmpty"), "New Host").OnClick(a.newHost)
			})
		})
		return
	}

	ui.Scroll(c.Key("vaultScroll")).Grow(1).Padding(0, 20, 20, 20).Children(func() {
		ui.Column(c).Gap(20).Children(func() {
			// Inside a specific group: compact 1-line inherited defaults bar + compact subgroup chips (if any)
			if inGroup && q == "" {
				a.groupDefaultsBar(c, g)
				if subs := a.childGroups(g.ID); len(subs) > 0 {
					ui.Row(c.Key("subChips")).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						sectionCaption(c, "SUBGROUPS")
						for _, sub := range subs {
							a.subgroupChip(c, sub)
						}
					})
				}
			}

			// On All Hosts root: ultra-compact single-line Recently connected bar (no big duplicate cards!)
			if a.vaultSection == "" && q == "" {
				recent := slices.Clone(a.hosts)
				slices.SortStableFunc(recent, func(x, y store.Host) int { return cmp.Compare(y.LastConnected, x.LastConnected) })
				var topRecent []store.Host
				for _, rh := range recent {
					if rh.LastConnected == 0 || len(topRecent) >= 3 {
						break
					}
					topRecent = append(topRecent, rh)
				}
				if len(topRecent) > 0 {
					ui.Row(c.Key("recentRow")).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Text(c, "Recently connected").FontSize(11.5).FontWeight(500).TextColor(p.tertiary).SingleLine()
						for _, rh := range topRecent {
							a.recentChip(c, rh)
						}
					})
				}
			}

			visible := a.vaultVisibleHosts()
			if len(visible) == 0 {
				msg := "No host matches your search."
				if inGroup {
					msg = "No hosts in this group yet. Click + New Host to add one."
				} else if a.vaultSection == "recent" {
					msg = "No recently connected hosts yet."
				}
				ui.Text(c, msg).FontSize(13).TextColor(t.TextMuted).Padding(12, 2)
				return
			}

			// Flat rendering when no groups exist, or in Recent, or when all visible hosts share the current group
			allSameGroup := inGroup && !slices.ContainsFunc(visible, func(h store.Host) bool { return h.GroupID != g.ID })
			if len(a.groups) == 0 || a.vaultSection == "recent" || allSameGroup {
				a.hostCollection(c, visible, cols)
				return
			}

			// Clean grouped sections (zero duplication of group cards above them!)
			type bucket struct {
				groupID string
				label   string
				items   []store.Host
			}
			var buckets []bucket
			idxByKey := make(map[string]int)
			for _, h := range visible {
				key := h.GroupID
				idx, exists := idxByKey[key]
				if !exists {
					lbl := "Ungrouped"
					if key != "" {
						lbl = a.groupPaths[key]
					}
					idx = len(buckets)
					idxByKey[key] = idx
					buckets = append(buckets, bucket{groupID: key, label: lbl})
				}
				buckets[idx].items = append(buckets[idx].items, h)
			}

			for _, bk := range buckets {
				collapsed := a.collapsedBuckets[bk.groupID]
				ui.Column(c.Key("bucket-"+bk.groupID)).Gap(10).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						hdr := ui.ButtonBase(c.Key("toggleBucket-"+bk.groupID)).Label("Toggle " + bk.label).Padding(2, 4).Gap(6).Radius(5).AlignItems(ui.Center).Justify(ui.Start)
						if hdr.Hovered() {
							hdr.Background(p.hover)
						}
						hdr.Children(func() {
							if collapsed {
								glyph(c, "chevron.right", iconChevronNext, 10, p.tertiary)
							} else {
								glyph(c, "chevron.down", iconChevronDown, 10, p.tertiary)
							}
							ui.Text(c, bk.label).FontSize(12).FontWeight(600).TextColor(t.TextMuted).SingleLine()
							ui.Text(c, fmt.Sprintf("%d", len(bk.items))).FontSize(11).TextColor(p.tertiary).SingleLine()
						})
						hdr.OnClick(func() {
							if a.collapsedBuckets == nil {
								a.collapsedBuckets = make(map[string]bool)
							}
							a.collapsedBuckets[bk.groupID] = !a.collapsedBuckets[bk.groupID]
						})
						ui.Spacer(c)
						if bk.groupID != "" && bk.groupID != a.vaultSection {
							openBtn := ui.ButtonBase(c.Key("openBucket-"+bk.groupID)).Label("Open " + bk.label).Padding(2, 6).Radius(5)
							if openBtn.Hovered() {
								openBtn.Background(p.hover)
							}
							openBtn.Children(func() {
								ui.Text(c, "Open").FontSize(11).TextColor(p.tertiary)
							})
							openBtn.OnClick(func() { a.selectVaultSection(bk.groupID) })
						}
					})
					if !collapsed {
						a.hostCollection(c, bk.items, cols)
					}
				})
			}
		})
	})
}

// groupDefaultsBar renders a quiet, single-row summary of inherited group defaults.
func (a *app) groupDefaultsBar(c *ui.Context, g store.Group) {
	t := c.Theme()
	p := palette(t)
	d := a.resolveGroupDefaults(g.ID)

	var parts []string
	if d.user != "" {
		parts = append(parts, "user "+d.user)
	}
	if d.jump != "" && d.jump != "Direct" {
		parts = append(parts, "via "+d.jump)
	}
	if d.key != "" {
		parts = append(parts, "key "+d.key)
	}
	summary := "No group defaults set"
	if len(parts) > 0 {
		summary = strings.Join(parts, "  ·  ")
	}

	ui.Row(c.Key("groupDefaultsBar")).Padding(8, 12).Gap(10).Radius(8).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
		glyph(c, "folder", iconFolder, 13, t.Accent)
		ui.Text(c, "Defaults:").FontSize(12).FontWeight(500).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, summary).Font("monospace").FontSize(11.5).TextColor(t.Text).Grow(1).SingleLine()
		editBtn := ui.ButtonBase(c.Key("editGroupDefaults")).Label("Edit Defaults…").Padding(2, 8).Radius(5)
		if editBtn.Hovered() {
			editBtn.Background(p.hover)
		}
		editBtn.Children(func() {
			ui.Text(c, "Edit…").FontSize(12).FontWeight(500).TextColor(t.Accent)
		})
		editBtn.OnClick(func() { a.editGroup(g) })
		addSub := ui.ButtonBase(c.Key("addSubInline")).Label("+ Subgroup").Padding(2, 8).Radius(5)
		if addSub.Hovered() {
			addSub.Background(p.hover)
		}
		addSub.Children(func() {
			ui.Text(c, "+ Subgroup").FontSize(12).TextColor(t.TextMuted)
		})
		addSub.OnClick(func() { a.editGroup(store.Group{Parent: g.ID}) })
	})
}

func (a *app) subgroupChip(c *ui.Context, g store.Group) {
	t := c.Theme()
	p := palette(t)
	chip := ui.ButtonBase(c.Key("subChip-"+g.ID)).Label("Folder " + g.Name).Height(28).Padding(0, 10).Gap(6).Radius(7).AlignItems(ui.Center).Background(p.elevated).Border(1, p.border)
	if chip.Hovered() {
		chip.Border(1, p.borderStrong)
	}
	chip.ContextMenu(func(m *ui.Menu) {
		if m.Item("Open group").Chosen() {
			a.selectVaultSection(g.ID)
		}
		if m.Item("Edit group…").Chosen() {
			a.editGroup(g)
		}
		if m.Item("New subgroup…").Chosen() {
			a.editGroup(store.Group{Parent: g.ID})
		}
		m.Separator()
		if m.Item("Delete group…").Danger().Chosen() {
			a.grouping = groupDialog{open: true, deleting: true, draft: g}
		}
	})
	chip.Children(func() {
		glyph(c, "folder", iconFolder, 13, t.Accent)
		ui.Text(c, g.Name).FontSize(12).FontWeight(500).SingleLine()
		ui.Text(c, fmt.Sprintf("%d", a.countHostsInGroup(g.ID))).FontSize(11).TextColor(p.tertiary).SingleLine()
	})
	chip.OnClick(func() { a.selectVaultSection(g.ID) })
}

// recentChip is a quiet 1-line pill for quick-reconnecting a recent host.
func (a *app) recentChip(c *ui.Context, h store.Host) {
	t := c.Theme()
	p := palette(t)
	effective := a.effectiveHost(h)
	chip := ui.ButtonBase(c.Key("recent-"+h.ID)).Label("Recent " + h.Title()).Tooltip("Connect to " + effective.Target()).Height(26).Padding(0, 9).Gap(6).Radius(13).AlignItems(ui.Center).Background(p.elevated).Border(1, p.border)
	if chip.Hovered() {
		chip.Border(1, p.borderStrong)
	}
	chip.ContextMenu(func(m *ui.Menu) {
		if m.Item("Connect").Chosen() {
			a.connect(h)
		}
		m.Separator()
		if m.Item("Edit…").Chosen() {
			a.editHost(h)
		}
		if m.Item("Duplicate…").Chosen() {
			a.duplicating = duplicateDialog{open: true, sourceID: h.ID, name: h.Title() + " copy"}
		}
		if m.Item("Delete…").Danger().Chosen() {
			a.deleting = deleteDialog{open: true, host: h}
		}
		if m.Item("Delete multiple…").Chosen() {
			a.selectHostsForDeletion(h.ID)
		}
	})
	dotCol := t.Accent
	if col, ok := markerColors[h.Color]; ok {
		dotCol = col
	}
	chip.Children(func() {
		dot(c, 6, dotCol)
		ui.Text(c, h.Title()).FontSize(12).FontWeight(500).SingleLine()
	})
	chip.OnClick(func() { a.connect(h) })
}

func (a *app) hostCollection(c *ui.Context, hosts []store.Host, cols int) {
	t := c.Theme()
	p := palette(t)
	if a.vaultListMode {
		ui.Column(c.Key("hostList")).Radius(8).Background(p.elevated).Border(1, p.border).Clip().Children(func() {
			for i, h := range hosts {
				if i > 0 {
					ui.Divider(c)
				}
				a.hostListRow(c, h)
			}
		})
		return
	}
	ui.Grid(c.Key("hostGrid")).Columns(cols).Gap(12).Children(func() {
		for _, h := range hosts {
			a.hostCard(c, h)
		}
	})
}

func (a *app) effectiveHost(h store.Host) store.Host {
	effective, err := a.groups.Effective(h)
	if err != nil {
		effective = h
	}
	if item, ok := a.credentialByID(h.CredentialID); ok && item.Username != "" {
		effective.Username = item.Username
	}
	return effective
}

func (a *app) attachHostBehavior(row ui.Element, h store.Host) (selected, dragOver bool) {
	selected = a.inspectGroup == "" && a.selected == h.ID
	row.Drag(draggedHost(h.ID))
	if source, ok := ui.Drop[draggedHost](row); ok {
		if err := a.store.MoveHost(context.Background(), string(source), h.ID); err != nil {
			a.toast = err.Error()
		} else {
			a.reload()
		}
	}
	_, dragOver = ui.DragOver[draggedHost](row)
	if row.Clicked() {
		a.selected = h.ID
		a.inspectGroup = ""
	}
	if row.DoubleClicked() {
		a.connect(h)
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("Connect").Chosen() {
			a.connect(h)
		}
		m.Separator()
		if m.Item("Edit…").Chosen() {
			a.editHost(h)
		}
		if m.Item("Duplicate…").Chosen() {
			a.duplicating = duplicateDialog{open: true, sourceID: h.ID, name: h.Title() + " copy"}
		}
		if m.Item("Delete…").Danger().Chosen() {
			a.deleting = deleteDialog{open: true, host: h}
		}
		if m.Item("Delete multiple…").Chosen() {
			a.selectHostsForDeletion(h.ID)
		}
	})
	return selected, dragOver
}

// hostCard renders a serene, scannable 2-line Apple-style host card.
func (a *app) hostCard(c *ui.Context, h store.Host) {
	t := c.Theme()
	p := palette(t)
	effective := a.effectiveHost(h)

	card := ui.ButtonBase(c.Key(h.ID)).Label(h.Title()).Padding(13, 14).Radius(10).Gap(12).AlignItems(ui.Center).Justify(ui.Start).Background(p.elevated)
	sel, over := a.attachHostBehavior(card, h)
	switch {
	case over:
		card.Background(p.accentSoft).Border(1.5, t.Accent)
	case sel:
		card.Border(1.5, t.Accent)
	case card.Hovered():
		card.Border(1, p.borderStrong)
	default:
		card.Border(1, p.border)
	}

	tileBg := t.Surface
	icCol := t.TextMuted
	if marker, ok := markerColors[h.Color]; ok {
		tileBg = marker.Alpha(0.14)
		icCol = marker
	}

	jumpLabel := ""
	if effective.JumpID != "" {
		if j, ok := a.hostByID(effective.JumpID); ok {
			jumpLabel = "↗ " + j.Title()
		}
	}

	card.Children(func() {
		ui.Box(c).Size(36, 36).Radius(9).Background(tileBg).Center().Shrink(0).Children(func() {
			glyph(c, "server.rack", iconServer, 17, icCol)
		})
		ui.Column(c).Grow(1).Gap(3).Children(func() {
			// Line 1: Bold title (never starved) + quiet right-aligned jump hint
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, h.Title()).FontSize(13.5).FontWeight(600).Grow(1).SingleLine()
				if jumpLabel != "" {
					ui.Text(c, jumpLabel).FontSize(11).FontWeight(500).TextColor(t.Accent).SingleLine().MaxWidth(120)
				}
			})
			// Line 2: Monospace user@address + quiet muted tags
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, effective.Target()).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).Grow(1).SingleLine()
				if h.Tags != "" {
					ui.Text(c, h.Tags).FontSize(11).TextColor(p.tertiary).SingleLine().MaxWidth(120)
				}
			})
		})
	})
}

// hostListRow renders a crisp single-line row in compact List mode.
func (a *app) hostListRow(c *ui.Context, h store.Host) {
	t := c.Theme()
	p := palette(t)
	effective := a.effectiveHost(h)

	row := ui.ButtonBase(c.Key(h.ID)).Label(h.Title()).Height(40).Padding(0, 14).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	sel, over := a.attachHostBehavior(row, h)
	switch {
	case over:
		row.Background(t.Accent.Alpha(0.28))
	case sel:
		row.Background(p.accentSoft)
	case row.Hovered():
		row.Background(p.hover)
	}

	dotCol := p.tertiary
	if col, ok := markerColors[h.Color]; ok {
		dotCol = col
	}
	jumpLabel := ""
	if effective.JumpID != "" {
		if j, ok := a.hostByID(effective.JumpID); ok {
			jumpLabel = "↗ " + j.Title()
		}
	}

	row.Children(func() {
		dot(c, 7, dotCol)
		ui.Text(c, h.Title()).FontSize(13).FontWeight(500).Width(150).SingleLine()
		ui.Text(c, effective.Target()).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).Grow(1).SingleLine()
		if jumpLabel != "" {
			ui.Text(c, jumpLabel).FontSize(11).FontWeight(500).TextColor(t.Accent).SingleLine()
		}
	})
}

// inspectorView renders a clean Apple "Get Info" style Inspector with a close button.
func (a *app) inspectorView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)

	h, ok := a.hostByID(a.selected)
	if !ok {
		return
	}
	effective := a.effectiveHost(h)
	gd := a.resolveGroupDefaults(h.GroupID)

	auth := "Password"
	authFrom := ""
	if item, ok := a.credentialByID(h.CredentialID); ok {
		auth = credentialLabel(item)
	} else if effective.Auth == store.AuthGroup || effective.Auth == store.AuthAgent {
		auth = "SSH Agent"
	} else if effective.Auth == store.AuthKey {
		auth = "Key " + effective.KeyPath
		if h.Auth == store.AuthGroup && gd.keyFrom != "" {
			authFrom = gd.keyFrom
		}
	}
	userFrom := ""
	if h.Username == "" && h.CredentialID == "" && gd.userFrom != "" {
		userFrom = gd.userFrom
	}
	jumpFrom := ""
	if h.JumpID == "" && gd.jumpFrom != "" && gd.jump != "Direct" {
		jumpFrom = gd.jumpFrom
	}

	tileBg := t.Surface
	icCol := t.TextMuted
	if col, ok := markerColors[h.Color]; ok {
		tileBg = col.Alpha(0.14)
		icCol = col
	}

	ui.Column(c.Key("hostInspector")).Fill().Padding(16).Gap(14).Children(func() {
		// Header with dismiss × button
		ui.Row(c).Gap(10).AlignItems(ui.Start).Children(func() {
			ui.Box(c).Size(38, 38).Radius(10).Background(tileBg).Center().Shrink(0).Children(func() {
				glyph(c, "server.rack", iconServer, 18, icCol)
			})
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, h.Title()).FontSize(15).FontWeight(600).SingleLine()
				if h.GroupID != "" {
					grpLink := ui.ButtonBase(c.Key("inspGrpLink")).Label(a.groupPaths[h.GroupID]).Padding(0).Radius(4).Justify(ui.Start)
					grpLink.Children(func() {
						ui.Text(c, a.groupPaths[h.GroupID]).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
					})
					grpLink.OnClick(func() { a.selectVaultSection(h.GroupID) })
				} else {
					ui.Text(c, "Ungrouped").FontSize(11.5).TextColor(p.tertiary).SingleLine()
				}
			})
			ghostIconButton(c, "closeInspector", "Close inspector", "Close inspector",
				"xmark", iconClose, false, p.tertiary, func() { a.selected = ""; a.inspectGroup = "" })
		})

		// Primary action row
		ui.Row(c).Gap(8).Children(func() {
			ui.PrimaryButton(c.Key("connect"), "Connect").Grow(1).OnClick(func() { a.connect(h) })
			ui.Button(c.Key("edit"), "Edit…").OnClick(func() { a.editHost(h) })
		})

		// Clean grouped "Get Info" property card
		ui.Scroll(c.Key("inspScroll")).Grow(1).Children(func() {
			ui.Column(c).Gap(12).Children(func() {
				ui.Column(c.Key("inspProps")).Radius(9).Background(t.Surface).Border(1, p.border).Clip().Children(func() {
					a.propRow(c, "Address", effective.Target(), userFrom, true, t.Text)
					ui.Divider(c)
					a.propRow(c, "Auth", auth, authFrom, false, t.Text)
					if r := a.route(h); r != "" {
						ui.Divider(c)
						a.propRow(c, "Route", "Via "+r, jumpFrom, false, t.Accent)
					}
					if h.Tags != "" {
						ui.Divider(c)
						a.propRow(c, "Tags", h.Tags, "", false, t.TextMuted)
					}
					if h.ConnectionCount > 0 {
						ui.Divider(c)
						stats := fmt.Sprintf("%d sessions · %s", h.ConnectionCount, time.UnixMilli(h.LastConnected).Local().Format("2006-01-02 15:04"))
						a.propRow(c, "Activity", stats, "", false, t.TextMuted)
					}
				})

				if rules := a.hostForwards[h.ID]; len(rules) > 0 {
					ui.Column(c).Gap(6).Children(func() {
						sectionCaption(c, "PORT FORWARDS").Padding(0, 2)
						ui.Column(c).Radius(9).Background(t.Surface).Border(1, p.border).Padding(8, 10).Gap(5).Children(func() {
							for _, rule := range rules {
								spec := rule.Listen + " → " + rule.Destination
								if rule.Direction == "Dynamic" {
									spec = rule.Listen + " (SOCKS5)"
								}
								ui.Text(c, rule.Direction[:1]+" "+spec).Font("monospace").FontSize(11).TextColor(t.Success).SingleLine()
							}
						})
					})
				}
			})
		})

		ui.Divider(c)
		ui.Row(c).Gap(6).Justify(ui.SpaceBetween).Children(func() {
			ui.Button(c.Key("dupInsp"), "Duplicate…").OnClick(func() {
				a.duplicating = duplicateDialog{open: true, sourceID: h.ID, name: h.Title() + " copy"}
			})
			del := ui.ButtonBase(c.Key("delete")).Label("Delete…").Padding(5, 10).Radius(6)
			if del.Hovered() {
				del.Background(t.Danger.Alpha(0.12))
			}
			del.Children(func() {
				ui.Text(c, "Delete…").FontSize(12.5).FontWeight(500).TextColor(t.Danger)
			})
			del.OnClick(func() { a.deleting = deleteDialog{open: true, host: h} })
		})
	})
}

func (a *app) propRow(c *ui.Context, label, value, inheritedFrom string, mono bool, valColor ui.Color) {
	t := c.Theme()
	p := palette(t)
	ui.Column(c).Padding(9, 11).Gap(2).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Children(func() {
			ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(p.tertiary).Grow(1).SingleLine()
			if inheritedFrom != "" {
				ui.Text(c, "← "+inheritedFrom).FontSize(10.5).TextColor(p.tertiary).SingleLine()
			}
		})
		v := ui.Text(c, value).FontSize(12).TextColor(valColor)
		if mono {
			v.Font("monospace").Selectable()
		}
	})
}

// vaultKeychainView renders the inline Vault Keychain & Identities view.
func (a *app) vaultKeychainView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	services := c.Services()
	if a.library == nil {
		a.library = &credentialDialog{}
	}
	d := a.library

	ui.Column(c.Key("vaultKeychain")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Keychain").FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.credentials)), t.Surface, t.TextMuted)
			})
			ui.Row(c).Gap(6).Children(func() {
				ui.Button(c.Key("impKeyInline"), "Import key").OnClick(func() { a.editCredential(store.Credential{IsKey: true}, false) })
				ui.Button(c.Key("genKeyInline"), "Generate Ed25519").OnClick(func() { a.editCredential(store.Credential{IsKey: true}, true) })
				ui.PrimaryButton(c.Key("newIdInline"), "New identity").OnClick(func() { a.editCredential(store.Credential{}, false) })
				ui.Button(c.Key("doneKeyInline"), "Done").OnClick(func() { a.selectVaultSection("") })
			})
		})
		if d.err != "" {
			ui.Text(c, d.err).FontSize(12).TextColor(t.Danger).Padding(0, 20, 8, 20)
		}
		ui.Scroll(c.Key("kcScroll")).Grow(1).Padding(4, 20, 20, 20).Children(func() {
			if len(a.credentials) == 0 {
				ui.Column(c).Padding(36).Center().Gap(8).Children(func() {
					ui.Text(c, "No saved keys or identities yet.").FontSize(14).FontWeight(500)
					ui.Text(c, "Generate an Ed25519 key pair, import an existing private key, or create a reusable identity.").FontSize(12).TextColor(t.TextMuted)
				})
				return
			}
			ui.Grid(c).Columns(a.gridColumns(c, false)).Gap(12).Children(func() {
				for _, item := range a.credentials {
					ui.Column(c.Key("kc-"+item.ID)).Padding(13, 14).Gap(10).Radius(10).Background(p.elevated).Border(1, p.border).Children(func() {
						ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(34, 34).Radius(9).Background(p.accentSoft).Center().Shrink(0).Children(func() {
								glyph(c, "key", iconKey, 15, t.Accent)
							})
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Text(c, item.Name).FontSize(13.5).FontWeight(600).SingleLine()
								kind := "Identity"
								if item.IsKey {
									kind = "Private Key"
								} else if item.Username != "" {
									kind = "Identity · " + item.Username
								}
								ui.Text(c, kind).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
							})
						})
						ui.Row(c).Gap(6).Wrap().Children(func() {
							if item.IsKey {
								ui.Button(c.Key("copy-"+item.ID), "Copy public key").OnClick(func() {
									services.WriteClipboard(item.PublicKey)
									a.toast = "Public key copied."
								})
							}
							ui.Button(c.Key("edit-"+item.ID), "Edit").OnClick(func() { a.editCredential(item, false) })
							ui.Button(c.Key("del-"+item.ID), "Delete").OnClick(func() {
								a.library = &credentialDialog{open: true, deleting: true, draft: item}
							})
						})
					})
				}
			})
		})
	})
}

// vaultSnippetsView renders the inline Vault Snippets view.
func (a *app) vaultSnippetsView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)

	ui.Column(c.Key("vaultSnippets")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Snippets").FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.savedSnippets)), t.Surface, t.TextMuted)
			})
			ui.Row(c).Gap(6).Children(func() {
				ui.PrimaryButton(c.Key("newSnipInline"), "New snippet").OnClick(func() {
					a.snippets = snippetDialog{open: true, editing: true, list: a.savedSnippets}
				})
				ui.Button(c.Key("doneSnipInline"), "Done").OnClick(func() { a.selectVaultSection("") })
			})
		})
		ui.Scroll(c.Key("snipScroll")).Grow(1).Padding(4, 20, 20, 20).Children(func() {
			if len(a.savedSnippets) == 0 {
				ui.Column(c).Padding(36).Center().Gap(8).Children(func() {
					ui.Text(c, "No snippets saved yet.").FontSize(14).FontWeight(500)
					ui.Text(c, "Save frequent commands and run them in any connected terminal.").FontSize(12).TextColor(t.TextMuted)
				})
				return
			}
			ui.Grid(c).Columns(a.gridColumns(c, false)).Gap(12).Children(func() {
				for _, s := range a.savedSnippets {
					ui.Column(c.Key("snip-"+s.ID)).Padding(13, 14).Gap(8).Radius(10).Background(p.elevated).Border(1, p.border).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, s.Name).FontSize(13.5).FontWeight(600).Grow(1).SingleLine()
							if len(a.tabs) > 0 {
								ui.Button(c.Key("runIn-"+s.ID), "Run in…").OnClick(func() {
									a.snippets = snippetDialog{open: true, list: a.savedSnippets, batch: a.sessionChoices()}
									if len(a.snippets.batch) == 0 {
										a.snippets.batch = nil
										a.snippets.err = "Open a connected terminal first."
										return
									}
									a.prepareSnippet(s)
								})
							}
						})
						ui.Row(c).Padding(6, 9).Radius(6).Background(t.Surface).Children(func() {
							ui.Text(c, s.Body).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
						})
						ui.Row(c).Gap(6).Children(func() {
							ui.Button(c.Key("editSnip-"+s.ID), "Edit").OnClick(func() {
								a.snippets = snippetDialog{open: true, editing: true, draft: s, list: a.savedSnippets}
							})
							ui.Button(c.Key("delSnip-"+s.ID), "Delete").OnClick(func() {
								a.snippets = snippetDialog{open: true, deleting: true, draft: s, list: a.savedSnippets}
							})
						})
					})
				}
			})
		})
	})
}

// vaultForwardsView renders the inline Vault overview of all saved port-forwarding rules.
func (a *app) vaultForwardsView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)

	ui.Column(c.Key("vaultForwards")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Port Forwards").FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.savedForwards)), t.Surface, t.TextMuted)
			})
			ui.Button(c.Key("doneFwdInline"), "Done").OnClick(func() { a.selectVaultSection("") })
		})
		ui.Scroll(c.Key("fwdOverviewScroll")).Grow(1).Padding(4, 20, 20, 20).Children(func() {
			if len(a.savedForwards) == 0 {
				ui.Column(c).Padding(36).Center().Gap(8).Children(func() {
					ui.Text(c, "No saved port-forwarding rules yet.").FontSize(14).FontWeight(500)
					ui.Text(c, "Connect to an SSH host and open Port Forwards from the terminal toolbar to add tunnels.").FontSize(12).TextColor(t.TextMuted)
				})
				return
			}
			ui.Column(c).Gap(8).Children(func() {
				for _, rule := range a.savedForwards {
					f := a.forwardRuns[rule.ID]
					running := f != nil && f.cancel != nil
					hostName := rule.HostID
					var host store.Host
					hasHost := false
					if h, ok := a.hostByID(rule.HostID); ok {
						hostName, host, hasHost = h.Title(), h, true
					}
					spec := rule.Listen + " → " + rule.Destination
					if rule.Direction == "Dynamic" {
						spec = rule.Listen + " (SOCKS5)"
					}
					badge := "-" + rule.Direction[:1]
					ui.Row(c.Key("fwdCard-"+rule.ID)).Padding(11, 14).Gap(12).Radius(9).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
						monoPill(c, badge, p.accentSoft, t.Accent)
						ui.Column(c).Grow(1).Gap(2).Children(func() {
							ui.Text(c, hostName).FontSize(13).FontWeight(600).SingleLine()
							ui.Text(c, spec).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
						})
						if running {
							lbl := "Starting…"
							if f.handle != nil {
								lbl = "Listening · " + f.handle.Address
							}
							pill(c, lbl, t.Success.Alpha(0.16), t.Success)
						} else {
							pill(c, "Idle", t.Surface, p.tertiary)
						}
						if hasHost && !running {
							ui.Button(c.Key("connFwd-"+rule.ID), "Connect").OnClick(func() { a.connect(host) })
						}
					})
				}
			})
		})
	})
}
