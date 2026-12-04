package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"pier/internal/sshx"
	"pier/internal/store"
)

const (
	sidebarWidth   = 224
	inspectorWidth = 280
	tabBarHeight   = 42
)

type groupDefaults struct {
	user, userFrom   string
	cred, credFrom   string
	key, keyFrom     string
	jump, jumpFrom   string
	proxy, proxyFrom string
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
		if d.cred == "" && d.key == "" {
			if g.CredentialID != "" {
				d.cred, d.credFrom = g.CredentialID, g.Name
				if d.user == "" {
					if item, ok := a.credentialByID(g.CredentialID); ok && item.Username != "" {
						d.user, d.userFrom = item.Username, g.Name
					}
				}
			} else if g.KeyPath != "" {
				d.key, d.keyFrom = g.KeyPath, g.Name
			}
		}
		if d.jump == "" && g.JumpID != "" {
			if g.JumpID == store.DirectJump {
				d.jump, d.jumpFrom = "Direct", g.Name
			} else if steps := store.SplitJumpIDs(g.JumpID); len(steps) > 0 {
				var names []string
				for _, stepID := range steps {
					if j, ok := a.hostByID(stepID); ok {
						names = append(names, j.Title())
					}
				}
				if len(names) > 0 {
					d.jump, d.jumpFrom = strings.Join(names, " → "), g.Name
				}
			}
		}
		if d.proxy == "" && (g.ProxyID != "" || g.ProxyURL != "") {
			if g.ProxyURL == store.DirectProxy {
				d.proxy, d.proxyFrom = "Direct", g.Name
			} else if p, ok := a.proxyByID(g.ProxyID); ok {
				d.proxy, d.proxyFrom = a.proxyLabelFor(a.msg(nil), p), g.Name
			} else if g.ProxyURL != "" {
				d.proxy, d.proxyFrom = g.ProxyURL, g.Name
			}
		}
	}
	return d
}

func (a *app) sidebarHandleFor(sec string) *ui.Handle {
	if a.sidebarNavHandles == nil {
		a.sidebarNavHandles = make(map[string]*ui.Handle)
	}
	h, ok := a.sidebarNavHandles[sec]
	if !ok {
		h = new(ui.Handle)
		a.sidebarNavHandles[sec] = h
	}
	return h
}

func (a *app) isGroupVisibleInSidebar(id string) bool {
	if _, ok := a.groups[id]; !ok {
		return false
	}
	lineage := a.groupLineage(id)
	for _, anc := range lineage[:len(lineage)-1] {
		if !a.expandedGroups[anc.ID] {
			return false
		}
	}
	return true
}

func (a *app) sidebarSectionOrder(sec string) int {
	switch sec {
	case "":
		return 0
	case "recent":
		return 1
	case "keychain":
		return 2
	case "snippets":
		return 3
	case "forwards":
		return 4
	case "proxies":
		return 5
	}
	idx := 6
	found := -1
	var walk func(parentID string)
	walk = func(parentID string) {
		for _, g := range a.childGroups(parentID) {
			if found >= 0 {
				return
			}
			if g.ID == sec {
				found = idx
				return
			}
			idx++
			if a.expandedGroups[g.ID] {
				walk(g.ID)
			}
		}
	}
	walk("")
	return found
}

func (a *app) selectVaultSection(sec string) {
	prevOrder := a.sidebarSectionOrder(a.vaultSection)
	nextOrder := a.sidebarSectionOrder(sec)
	switch {
	case prevOrder >= 0 && nextOrder >= 0 && nextOrder > prevOrder:
		a.sidebarAnimDir = 1
	case prevOrder >= 0 && nextOrder >= 0 && nextOrder < prevOrder:
		a.sidebarAnimDir = -1
	default:
		a.sidebarAnimDir = 0
	}
	a.active = -1
	a.sidebarHidden = false
	a.mobileDrawer = false
	a.mobileInspector = false
	a.vaultSection = sec
	a.inspectGroup = ""
	if _, ok := a.groups[sec]; ok {
		if a.expandedGroups == nil {
			a.expandedGroups = make(map[string]bool)
		}
		for _, g := range a.groupLineage(sec) {
			a.expandedGroups[g.ID] = true
		}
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
	if sec == "proxies" {
		if a.proxyLibrary == nil {
			a.proxyLibrary = &proxyDialog{}
		}
		if a.store != nil {
			if err := a.store.RetryCredentialCleanup(context.Background()); err != nil {
				a.proxyLibrary.err = err.Error()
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
func (a *app) sidebar(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	bar := c.TitleBar()

	ui.Column(c).Fill().Children(func() {
		topH := max(bar.Height, tabBarHeight)
		topLeftPad := max(bar.Left+6, 12)
		ui.Row(c.Key("sidebarTop")).Height(topH).Padding(0, 8, 0, topLeftPad).AlignItems(ui.Center).DragWindow().Children(func() {
			if bar.Left == 0 {
				ui.Text(c, "Pier").FontSize(12.5).FontWeight(600).TextColor(t.TextMuted).SingleLine()
			}
			ui.Spacer(c)
			ghostIconButton(c, "hideSidebar", m.SidebarHide(), m.SidebarHideTip(a.modKey()),
				"sidebar.leading", iconSidebar, false, t.TextMuted, func() {
					if isCompact(c) {
						a.mobileDrawer = false
					} else {
						a.sidebarHidden = true
					}
				})
		})

		ui.Row(c.Key("searchRow")).Padding(0, 10, 10, 10).Children(func() {
			ui.SearchField(c.Key("search"), &a.query).Placeholder(m.SidebarSearchPlaceholder()).Grow(1)
		})

		if a.loadErr != "" {
			ui.Text(c, a.loadErr).FontSize(11.5).TextColor(t.Danger).Padding(0, 12, 6, 12)
		}

		ui.Scroll(c.Key("sourceList")).Grow(1).Padding(0, 8, 8, 8).Children(func() {
			compact := isCompact(c)
			dur := 260 * time.Millisecond
			if compact {
				dur = 400 * time.Millisecond
			}
			listEl := ui.Column(c.Key("sourceListInner")).Bind(&a.sidebarListHandle).Gap(18)
			listRect := a.sidebarListHandle.Bounds(c)

			activeVisible := a.active == -1
			if activeVisible {
				switch a.vaultSection {
				case "", "recent", "keychain", "snippets", "forwards", "proxies":
				default:
					activeVisible = a.isGroupVisibleInSidebar(a.vaultSection)
				}
			}
			var targetRect ui.Rect
			if activeVisible {
				targetRect = a.sidebarHandleFor(a.vaultSection).Bounds(c)
			}
			pillReady := activeVisible && listRect.W > 0 && targetRect.H > 0
			resized := a.lastSidebarW > 0 && (listRect.W != a.lastSidebarW || compact != a.lastSidebarCompact)
			if listRect.W > 0 {
				a.lastSidebarW = listRect.W
				a.lastSidebarCompact = compact
			}

			listEl.Children(func() {
				if pillReady {
					targetTop := targetRect.Y - listRect.Y
					targetBottom := targetRect.Y + targetRect.H - listRect.Y
					targetLeft := targetRect.X - listRect.X
					targetW := targetRect.W

					var curTop, curBottom float32
					if resized {
						curTop = listEl.Jump("sidePillTop", targetTop)
						curBottom = listEl.Jump("sidePillBottom", targetBottom)
					} else {
						topAnim, bottomAnim := capsuleEdgeAnims(dur, a.sidebarAnimDir)
						curTop = listEl.AnimateTo("sidePillTop", targetTop, topAnim)
						curBottom = listEl.AnimateTo("sidePillBottom", targetBottom, bottomAnim)
					}
					curH := max(float32(0), curBottom-curTop)
					stretch := float32(0)
					if curH > targetRect.H && targetRect.H > 0 {
						stretch = min(1, (curH-targetRect.H)/max(targetRect.H*0.8, 24))
					}
					scaleX := float32(1) - 0.12*stretch

					ui.Box(c.Key("sidebarActivePill")).
						Absolute().
						Left(targetLeft).
						Top(curTop).
						Size(targetW, curH).
						Radius(6).
						Background(p.accentSoft).
						Scale(scaleX, 1).
						ZIndex(-1).
						HitTest(func(x, y float32, r ui.Rect) bool { return false })
				}

				ui.Column(c.Key("secVault")).Gap(2).Children(func() {
					a.sidebarNavRow(c, "", "navHosts", m.SidebarHosts(), m.SidebarHosts(), "server.rack", iconServer,
						a.active == -1 && a.vaultSection == "", pillReady, fmt.Sprintf("%d", len(a.hosts)), ui.Transparent,
						func() { a.selectVaultSection("") })
					a.sidebarNavRow(c, "recent", "navRecent", m.SidebarRecent(), m.SidebarRecent(), "clock", iconClock,
						a.active == -1 && a.vaultSection == "recent", pillReady, fmt.Sprintf("%d", a.recentHostCount()), ui.Transparent,
						func() { a.selectVaultSection("recent") })
					a.sidebarNavRow(c, "keychain", "navKeychain", m.SidebarKeysAndIdentities(), m.SidebarKeychain(), "key", iconKey,
						a.active == -1 && a.vaultSection == "keychain", pillReady, fmt.Sprintf("%d", len(a.credentials)), ui.Transparent,
						func() { a.selectVaultSection("keychain") })
					a.sidebarNavRow(c, "snippets", "navSnippets", m.SidebarSnippets(), m.SidebarSnippets(), "chevron.left.forwardslash.chevron.right", iconCode,
						a.active == -1 && a.vaultSection == "snippets", pillReady, fmt.Sprintf("%d", len(a.savedSnippets)), ui.Transparent,
						func() { a.selectVaultSection("snippets") })
					activeFwd := a.activeForwardCount()
					fwdBadge := fmt.Sprintf("%d", len(a.savedForwards))
					fwdBg := ui.Transparent
					if activeFwd > 0 {
						fwdBadge = fmt.Sprintf("%d", activeFwd)
						fwdBg = t.Success.Alpha(0.18)
					}
					a.sidebarNavRow(c, "forwards", "navForwards", "Vault port forwards", m.SidebarPortForwards(), "arrow.up.right", iconForward,
						a.active == -1 && a.vaultSection == "forwards", pillReady, fwdBadge, fwdBg,
						func() { a.selectVaultSection("forwards") })
					a.sidebarNavRow(c, "proxies", "navProxies", m.SidebarProxies(), m.SidebarProxies(), "network", iconLink,
						a.active == -1 && a.vaultSection == "proxies", pillReady, fmt.Sprintf("%d", len(a.proxies)), ui.Transparent,
						func() { a.selectVaultSection("proxies") })
				})

				ui.Column(c.Key("secGroups")).Gap(2).Children(func() {
					ui.Row(c).Padding(0, 4, 2, 4).AlignItems(ui.Center).Children(func() {
						grpHdr := ui.ButtonBase(c.Key("groups")).Label(m.SidebarGroups()).Tooltip(m.SidebarManageGroupsTip()).Padding(2, 4).Radius(5).Grow(1).Justify(ui.Start)
						if grpHdr.Hovered() {
							grpHdr.Background(p.hover)
						}
						grpHdr.Children(func() { sectionCaption(c, m.SidebarGroupsUpper()) })
						grpHdr.OnClick(a.openGroups)

						addGrp := ui.ButtonBase(c.Key("addGroupQuick")).Label(m.SidebarAddGroup()).Tooltip(m.SidebarAddGroupTip()).Size(22, 22).Center().Radius(5).Margin(0, 2, 0, 0)
						if addGrp.Hovered() {
							addGrp.Background(p.hover)
						}
						addGrp.Children(func() { glyph(c, "plus", iconPlus, 12, t.TextMuted) })
						addGrp.OnClick(func() { a.editGroup(store.Group{}) })
					})
					if len(a.childGroups("")) == 0 {
						ui.Text(c, m.SidebarNoGroups()).FontSize(11.5).TextColor(p.tertiary).Padding(2, 8)
					} else {
						a.sidebarGroupTree(c, "", 0, pillReady, dur)
					}
				})
			})
		})

		ui.Divider(c)
		caps := a.caps()
		ui.Row(c.Key("sidebarFooter")).Height(38).Padding(0, 8).Gap(2).AlignItems(ui.Center).Children(func() {
			if caps.LocalShell {
				localBtn := ui.ButtonBase(c.Key("local")).Label(m.SidebarLocalShell()).Tooltip(m.SidebarLocalShellTip()).Height(28).Padding(0, 8).Gap(6).Radius(6).AlignItems(ui.Center)
				if localBtn.Hovered() {
					localBtn.Background(p.hover)
				}
				localBtn.Children(func() {
					glyph(c, "terminal", iconTerminal, 13, t.TextMuted)
					ui.Text(c, m.SidebarLocalShell()).FontSize(12).TextColor(t.TextMuted).SingleLine()
				})
				localBtn.OnClick(func() { a.mobileDrawer = false; a.localShell() })
			}

			ui.Spacer(c)

			ghostIconButton(c, "backups", m.SidebarBackups(), m.SidebarBackupsTip(), "archivebox", iconArchive, false, t.TextMuted, func() { a.mobileDrawer = false; a.openBackup() })
			if caps.FolderSync {
				ghostIconButton(c, "sync", m.SidebarSync(), m.SidebarSyncTip(), "icloud", iconCloud, false, t.TextMuted, func() { a.mobileDrawer = false; a.openFolderSync() })
			}
			if a.lock.verifier != nil {
				ghostIconButton(c, "lockNow", m.SidebarLock(), m.SidebarLockTip(a.modKey()), "lock", iconLock, false, t.TextMuted, func() { a.mobileDrawer = false; a.lockNow() })
			}
			ghostIconButton(c, "settings", m.SidebarSettings(), m.SidebarSettingsTip(a.modKey()), "gearshape", iconSettings, false, t.TextMuted, func() { a.mobileDrawer = false; a.openSettings() })
		})
	})
}

func (a *app) sidebarNavRow(c *ui.Context, sec, key, label, text, sfName string, fallback *ui.SVG, active, pillReady bool, badge string, badgeBg ui.Color, onClick func()) {
	t := c.Theme()
	p := palette(t)
	row := ui.ButtonBase(c.Key(key)).Bind(a.sidebarHandleFor(sec)).Label(label).Height(30).Padding(0, 8).Gap(8).Radius(6).AlignItems(ui.Center).Justify(ui.Start)
	switch {
	case active && !pillReady:
		row.Background(p.accentSoft)
	case !active && row.Hovered():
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
	animFg := row.AnimateColor("navFg", fg, fadeNonMotionAnim)
	animIc := row.AnimateColor("navIc", icColor, fadeNonMotionAnim)
	row.Children(func() {
		glyph(c, sfName, fallback, 14, animIc)
		ui.Text(c, text).FontSize(13).FontWeight(weight).TextColor(animFg).Grow(1).SingleLine()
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

func (a *app) sidebarGroupTree(c *ui.Context, parentID string, depth int, pillReady bool, dur time.Duration) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	for _, g := range a.childGroups(parentID) {
		kids := a.childGroups(g.ID)
		expanded := a.expandedGroups[g.ID]
		active := a.active == -1 && a.vaultSection == g.ID
		leftPad := float32(6 + min(depth, 4)*14)

		row := ui.Row(c.Key("grpRow-"+g.ID)).Bind(a.sidebarHandleFor(g.ID)).Height(29).Padding(0, 8, 0, leftPad).Gap(4).Radius(6).AlignItems(ui.Center)
		if depth > 0 {
			row.Transition(ui.ElementTransition{
				Position:  true,
				Animation: new(motionAnim(dur)),
				Enter:     &ui.Motion{Y: -6, Opacity: 0.01},
			})
		}
		switch {
		case active && !pillReady:
			row.Background(p.accentSoft)
		case !active && row.Hovered():
			row.Background(p.hover)
		}
		row.ContextMenu(func(menu *ui.Menu) {
			if menu.Item(m.VaultMenuOpenGroup()).Chosen() {
				a.selectVaultSection(g.ID)
			}
			if menu.Item(m.VaultMenuEditGroup()).Chosen() {
				a.editGroup(g)
			}
			if menu.Item(m.VaultMenuNewSubgroup()).Chosen() {
				a.editGroup(store.Group{Parent: g.ID})
			}
			menu.Separator()
			if menu.Item(m.VaultMenuDeleteGroup()).Danger().Chosen() {
				a.grouping = groupDialog{open: true, deleting: true, draft: g}
			}
		})
		row.Children(func() {
			if len(kids) > 0 {
				chev := ui.ButtonBase(c.Key("exp-"+g.ID)).Label("Toggle "+g.Name).Size(16, 18).Center().Radius(4)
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

			hit := ui.ButtonBase(c.Key("openGrp-" + g.ID)).Label("Group " + g.Name).Grow(1).Height(28).Gap(6).AlignItems(ui.Center).Justify(ui.Start)
			fg := t.Text
			ic := t.TextMuted
			weight := 400
			if active {
				fg = t.Accent
				ic = t.Accent
				weight = 500
			}
			animFg := hit.AnimateColor("grpFg", fg, fadeNonMotionAnim)
			animIc := hit.AnimateColor("grpIc", ic, fadeNonMotionAnim)
			hit.Children(func() {
				glyph(c, "folder", iconFolder, 13, animIc)
				ui.Text(c, g.Name).FontSize(12.5).FontWeight(weight).TextColor(animFg).Grow(1).SingleLine()
				if n := a.countHostsInGroup(g.ID); n > 0 {
					ui.Text(c, fmt.Sprintf("%d", n)).FontSize(11).TextColor(p.tertiary).SingleLine()
				}
			})
			hit.OnClick(func() { a.selectVaultSection(g.ID) })
		})

		if len(kids) > 0 && expanded {
			a.sidebarGroupTree(c, g.ID, depth+1, pillReady, dur)
		}
	}
}

// home renders the Vault workspace.
func (a *app) home(c *ui.Context) {
	t := c.Theme()
	p := palette(t)

	sectionPane := ui.Column(c.Key("vaultSection-" + a.vaultSection)).Grow(1).Basis(0)
	if a.sidebarAnimDir != 0 {
		sectionPane.Transition(ui.ElementTransition{
			Animation: new(fadeNonMotionAnim),
			Enter:     &ui.Motion{Opacity: 0.01},
		})
	}
	sectionPane.Children(func() {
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
		case "proxies":
			a.vaultProxiesView(c)
			return
		}

		compact := isCompact(c)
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
				a.vaultHostsBody(c, showInspector && !compact)
			})
			if showInspector && !compact {
				ui.Divider(c)
				inspPanel := ui.Column(c.Key("vaultInspector")).Width(inspectorWidth).Background(t.Background)
				inspPanel.Transition(ui.ElementTransition{
					Animation: new(motionAnim(280 * time.Millisecond)),
					Enter:     &ui.Motion{X: 28, Scale: 0.96, Opacity: 0.01},
					Exit:      &ui.Motion{X: 20, Opacity: 0.01},
				})
				inspPanel.Children(func() {
					a.inspectorView(c)
				})
			}
		})
		if compact && showInspector && a.mobileInspector {
			_, wh := c.Size()
			sheetH := min(float32(520), max(300, wh-96))
			ui.Modal(c, &a.mobileInspector, func() {
				sheet := ui.Column(c.Key("mobileInspector")).Width(modalWidth(c, 360)).Height(sheetH).Background(t.Background).Radius(12)
				sheet.Transition(ui.ElementTransition{
					Animation: new(motionAnim(480 * time.Millisecond)),
					Enter:     &ui.Motion{Y: 28, Scale: 0.94, Opacity: 0.01},
				})
				sheet.Children(func() {
					a.inspectorView(c)
				})
			})
			if !a.mobileInspector {
				a.selected = ""
				a.inspectGroup = ""
			}
		}
	})
}

type groupNavTitleMatch struct{ id string }

func (a *app) vaultHeader(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	g, inGroup := a.groups[a.vaultSection]
	visibleCount := len(a.vaultVisibleHosts())
	navDur := 280 * time.Millisecond
	if isCompact(c) {
		navDur = 450 * time.Millisecond
	}

	hPad := float32(20)
	if isCompact(c) {
		hPad = 12
	}
	ui.Row(c.Key("vaultHeader")).Height(52).Padding(0, hPad).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Grow(1).Gap(6).AlignItems(ui.Center).Children(func() {
			if inGroup {
				lineage := a.groupLineage(g.ID)
				rootBtn := ui.ButtonBase(c.Key("bcRoot")).Label(m.VaultAllHosts()).Padding(2, 4).Radius(4).Justify(ui.Start)
				if rootBtn.Hovered() {
					rootBtn.Background(p.hover)
				}
				rootBtn.Children(func() {
					ui.Text(c.Key("bcTitle-root"), m.VaultAllHosts()).FontSize(15).FontWeight(500).TextColor(t.TextMuted).SingleLine().Transition(ui.ElementTransition{
						Match:        groupNavTitleMatch{id: ""},
						ScaleContent: true,
						Animation:    new(motionAnim(navDur)),
					})
				})
				rootBtn.OnClick(func() { a.selectVaultSection("") })

				for i, node := range lineage {
					ui.Text(c.Key("bcSep-"+node.ID), "›").FontSize(14).TextColor(p.tertiary).SingleLine()
					titleTrans := ui.ElementTransition{
						Match:        groupNavTitleMatch{id: node.ID},
						ScaleContent: true,
						Animation:    new(motionAnim(navDur)),
					}
					if i == len(lineage)-1 {
						ui.Text(c.Key("bcLeaf-"+node.ID), node.Name).FontSize(15.5).FontWeight(600).SingleLine().Shrink(1).Transition(titleTrans)
					} else {
						crumb := ui.ButtonBase(c.Key("bc-"+node.ID)).Label(node.Name).Padding(2, 4).Radius(4).Justify(ui.Start)
						if crumb.Hovered() {
							crumb.Background(p.hover)
						}
						crumb.Children(func() {
							ui.Text(c.Key("bcCrumb-"+node.ID), node.Name).FontSize(15).FontWeight(500).TextColor(t.TextMuted).SingleLine().Transition(titleTrans)
						})
						crumb.OnClick(func() { a.selectVaultSection(node.ID) })
					}
				}
			} else if a.vaultSection == "recent" {
				ui.Text(c.Key("bcTitle-recent"), m.SidebarRecent()).FontSize(16).FontWeight(600).SingleLine()
			} else {
				ui.Text(c.Key("bcTitle-root"), m.VaultAllHosts()).FontSize(16).FontWeight(600).SingleLine().Transition(ui.ElementTransition{
					Match:        groupNavTitleMatch{id: ""},
					ScaleContent: true,
					Animation:    new(motionAnim(navDur)),
				})
			}
			if visibleCount > 0 {
				ui.Row(c.Key("vaultCountPill")).Padding(2, 6).Radius(5).Background(t.Surface).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(c.Key("vaultCountNum"), fmt.Sprintf("%d", visibleCount)).FontSize(11).FontWeight(500).TextColor(t.TextMuted).SingleLine().ContentTransition(ui.ContentTransition{Numeric: true})
				})
			}
		})

		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			vmDur := 240 * time.Millisecond
			if isCompact(c) {
				vmDur = 380 * time.Millisecond
			}
			vmRow := ui.Row(c.Key("viewMode")).Bind(&a.viewModeHandle).Padding(2).Gap(2).Radius(7).Background(t.Surface).Border(1, p.border)
			vmRect := a.viewModeHandle.Bounds(c)
			activeVMHandle := &a.viewGridHandle
			if a.vaultListMode {
				activeVMHandle = &a.viewListHandle
			}
			vmTarget := activeVMHandle.Bounds(c)
			vmPillReady := vmRect.W > 0 && vmTarget.W > 0
			vmRow.Children(func() {
				if vmPillReady {
					tLeft := vmTarget.X - vmRect.X
					tRight := vmTarget.X + vmTarget.W - vmRect.X
					tTop := vmTarget.Y - vmRect.Y
					tH := vmTarget.H
					lAnim, rAnim := capsuleEdgeAnims(vmDur, a.viewModeAnimDir)
					curL := vmRow.AnimateTo("vmPillL", tLeft, lAnim)
					curR := vmRow.AnimateTo("vmPillR", tRight, rAnim)
					curW := max(float32(0), curR-curL)
					stretch := float32(0)
					if curW > vmTarget.W && vmTarget.W > 0 {
						stretch = min(1, (curW-vmTarget.W)/max(vmTarget.W*0.6, 12))
					}
					scaleY := float32(1) - 0.15*stretch
					ui.Box(c.Key("viewModePill")).
						Absolute().
						Left(curL).
						Top(tTop).
						Size(curW, tH).
						Radius(5).
						Background(p.elevated).
						Scale(1, scaleY).
						ZIndex(-1).
						HitTest(func(x, y float32, r ui.Rect) bool { return false })
				}

				gridBtn := ui.ButtonBase(c.Key("modeGrid")).Bind(&a.viewGridHandle).Label(m.VaultGridView()).Tooltip(m.VaultGridTip()).Size(26, 22).Center().Radius(5)
				if !a.vaultListMode && !vmPillReady {
					gridBtn.Background(p.elevated)
				} else if a.vaultListMode && gridBtn.Hovered() {
					gridBtn.Background(p.hover)
				}
				gridIc := t.TextMuted
				if !a.vaultListMode {
					gridIc = t.Text
				}
				gridAnimIc := gridBtn.AnimateColor("vmGridIc", gridIc, fadeNonMotionAnim)
				gridBtn.Children(func() {
					glyph(c, "square.grid.2x2", iconGrid, 12, gridAnimIc)
				})
				gridBtn.OnClick(func() {
					if a.vaultListMode {
						a.viewModeAnimDir = -1
						a.vaultListMode = false
					}
				})

				listBtn := ui.ButtonBase(c.Key("modeList")).Bind(&a.viewListHandle).Label(m.VaultListView()).Tooltip(m.VaultListTip()).Size(26, 22).Center().Radius(5)
				if a.vaultListMode && !vmPillReady {
					listBtn.Background(p.elevated)
				} else if !a.vaultListMode && listBtn.Hovered() {
					listBtn.Background(p.hover)
				}
				listIc := t.TextMuted
				if a.vaultListMode {
					listIc = t.Text
				}
				listAnimIc := listBtn.AnimateColor("vmListIc", listIc, fadeNonMotionAnim)
				listBtn.Children(func() {
					glyph(c, "list.bullet", iconList, 12, listAnimIc)
				})
				listBtn.OnClick(func() {
					if !a.vaultListMode {
						a.viewModeAnimDir = 1
						a.vaultListMode = true
					}
				})
			})

			if a.caps().SSHConfigImport {
				ghostIconButton(c, "importBtn", m.VaultImportSSH(), m.VaultImportSSHTip(),
					"square.and.arrow.down", iconImport, false, t.TextMuted, a.startImport)
			}

			ui.PrimaryButton(c.Key("newHostBtn"), m.VaultNewHostBtn()).Tooltip(m.VaultNewHostTip(a.modKey())).OnClick(func() {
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
	m := a.msg(c)
	q := strings.TrimSpace(a.query)
	g, inGroup := a.groups[a.vaultSection]
	cols := a.gridColumns(c, showInspector)
	vw, _ := c.Size()
	vaultResized := a.lastVaultW > 0 && (vw != a.lastVaultW || cols != a.lastVaultCols)
	if vw > 0 {
		a.lastVaultW = vw
		a.lastVaultCols = cols
	}
	reflowDur := 260 * time.Millisecond
	if isCompact(c) {
		reflowDur = 380 * time.Millisecond
	}

	if len(a.hosts) == 0 && len(a.groups) == 0 && a.loadErr == "" {
		ui.Column(c.Key("vaultEmpty")).Grow(1).Center().Gap(12).Padding(32).Children(func() {
			ui.Box(c).Size(52, 52).Radius(14).Background(t.Surface).Border(1, p.border).Center().Children(func() {
				glyph(c, "terminal", iconTerminal, 24, t.Accent)
			})
			ui.Text(c, m.VaultWelcomeTitle()).FontSize(20).FontWeight(600)
			ui.Text(c, m.VaultWelcomeSub()).FontSize(13).TextColor(t.TextMuted).MaxWidth(420).TextAlign(ui.Center)
			ui.Row(c).Gap(8).Padding(6, 0, 0, 0).Children(func() {
				if a.caps().SSHConfigImport {
					ui.Button(c.Key("importEmpty"), m.VaultImportSSH()).OnClick(a.startImport)
				}
				ui.PrimaryButton(c.Key("newEmpty"), m.VaultNewHost()).OnClick(a.newHost)
			})
		})
		return
	}

	ui.Scroll(c.Key("vaultScroll")).Grow(1).Padding(0, 20, 20, 20).Children(func() {
		ui.Column(c).Gap(20).Children(func() {
			if inGroup && q == "" {
				a.groupDefaultsBar(c, g)
				if subs := a.childGroups(g.ID); len(subs) > 0 {
					ui.Row(c.Key("subChips")).Gap(6).Wrap().AlignItems(ui.Center).ZIndex(1).Children(func() {
						sectionCaption(c, m.VaultSubgroupsUpper())
						for _, sub := range subs {
							a.subgroupChip(c, sub)
						}
					})
				}
			}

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
						ui.Text(c, m.VaultRecentlyConnected()).FontSize(11.5).FontWeight(500).TextColor(p.tertiary).SingleLine()
						for _, rh := range topRecent {
							a.recentChip(c, rh)
						}
					})
				}
			}

			visible := a.vaultVisibleHosts()
			if len(visible) == 0 {
				msg := m.VaultNoHostMatch()
				if inGroup {
					msg = m.VaultNoHostInGroup()
				} else if a.vaultSection == "recent" {
					msg = m.VaultNoRecentHosts()
				}
				ui.Text(c, msg).FontSize(13).TextColor(t.TextMuted).Padding(12, 2)
				return
			}

			allSameGroup := inGroup && !slices.ContainsFunc(visible, func(h store.Host) bool { return h.GroupID != g.ID })
			if len(a.groups) == 0 || a.vaultSection == "recent" || allSameGroup {
				a.hostCollection(c, visible, cols, vaultResized, reflowDur)
				return
			}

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
					lbl := m.VaultUngrouped()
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
				ui.Column(c.Key("bucket-" + bk.groupID)).Gap(10).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						hdr := ui.ButtonBase(c.Key("toggleBucket-"+bk.groupID)).Label("Toggle "+bk.label).Padding(2, 4).Gap(6).Radius(5).AlignItems(ui.Center).Justify(ui.Start)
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
							openBtn := ui.ButtonBase(c.Key("openBucket-"+bk.groupID)).Label("Open "+bk.label).Padding(2, 6).Radius(5)
							if openBtn.Hovered() {
								openBtn.Background(p.hover)
							}
							openBtn.Children(func() {
								ui.Text(c, m.CommonOpen()).FontSize(11).TextColor(p.tertiary)
							})
							openBtn.OnClick(func() { a.selectVaultSection(bk.groupID) })
						}
					})
					if !collapsed {
						bucketBody := ui.Column(c.Key("bucketBody-" + bk.groupID))
						if !vaultResized {
							bucketBody.Transition(ui.ElementTransition{
								Animation: new(motionAnim(reflowDur)),
								Enter:     &ui.Motion{Y: -8, Opacity: 0.01},
							})
						}
						bucketBody.Children(func() {
							a.hostCollection(c, bk.items, cols, vaultResized, reflowDur)
						})
					}
				})
			}
		})
	})
}

func (a *app) groupDefaultsBar(c *ui.Context, g store.Group) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	d := a.resolveGroupDefaults(g.ID)

	var parts []string
	if d.user != "" {
		parts = append(parts, m.VaultDefaultUser(d.user))
	}
	if d.jump != "" && d.jump != "Direct" {
		parts = append(parts, m.VaultDefaultVia(d.jump))
	}
	if d.proxy != "" && d.proxy != "Direct" {
		parts = append(parts, m.VaultDefaultProxy(d.proxy))
	}
	if d.cred != "" {
		if item, ok := a.credentialByID(d.cred); ok {
			parts = append(parts, a.credentialLabelFor(m, item))
		}
	} else if d.key != "" {
		parts = append(parts, m.VaultDefaultKey(d.key))
	}
	summary := m.VaultNoGroupDefaults()
	if len(parts) > 0 {
		summary = strings.Join(parts, "  ·  ")
	}

	ui.Row(c.Key("groupDefaultsBar")).Padding(8, 12).Gap(10).Radius(8).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
		glyph(c, "folder", iconFolder, 13, t.Accent)
		ui.Text(c, m.VaultGroupDefaults()).FontSize(12).FontWeight(500).TextColor(t.TextMuted).SingleLine()
		ui.Text(c, summary).Font("monospace").FontSize(11.5).TextColor(t.Text).Grow(1).SingleLine()
		editBtn := ui.ButtonBase(c.Key("editGroupDefaults")).Label(m.VaultEditDefaults()).Padding(2, 8).Radius(5)
		if editBtn.Hovered() {
			editBtn.Background(p.hover)
		}
		editBtn.Children(func() {
			ui.Text(c, m.CommonEditEllipsis()).FontSize(12).FontWeight(500).TextColor(t.Accent)
		})
		editBtn.OnClick(func() { a.editGroup(g) })
		addSub := ui.ButtonBase(c.Key("addSubInline")).Label(m.VaultAddSubgroup()).Padding(2, 8).Radius(5)
		if addSub.Hovered() {
			addSub.Background(p.hover)
		}
		addSub.Children(func() {
			ui.Text(c, m.VaultAddSubgroup()).FontSize(12).TextColor(t.TextMuted)
		})
		addSub.OnClick(func() { a.editGroup(store.Group{Parent: g.ID}) })
	})
}

func (a *app) subgroupChip(c *ui.Context, g store.Group) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	chip := ui.ButtonBase(c.Key("subChip-"+g.ID)).Label("Folder "+g.Name).Height(28).Padding(0, 10).Gap(6).Radius(7).AlignItems(ui.Center).Background(p.elevated).Border(1, p.border)
	if chip.Hovered() {
		chip.Border(1, p.borderStrong)
	}
	chip.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(m.VaultMenuOpenGroup()).Chosen() {
			a.selectVaultSection(g.ID)
		}
		if menu.Item(m.VaultMenuEditGroup()).Chosen() {
			a.editGroup(g)
		}
		if menu.Item(m.VaultMenuNewSubgroup()).Chosen() {
			a.editGroup(store.Group{Parent: g.ID})
		}
		menu.Separator()
		if menu.Item(m.VaultMenuDeleteGroup()).Danger().Chosen() {
			a.grouping = groupDialog{open: true, deleting: true, draft: g}
		}
	})
	navDur := 280 * time.Millisecond
	if isCompact(c) {
		navDur = 450 * time.Millisecond
	}
	chip.Children(func() {
		glyph(c, "folder", iconFolder, 13, t.Accent)
		ui.Text(c.Key("subChipTitle-"+g.ID), g.Name).FontSize(12).FontWeight(500).SingleLine().Transition(ui.ElementTransition{
			Match:        groupNavTitleMatch{id: g.ID},
			ScaleContent: true,
			Animation:    new(motionAnim(navDur)),
		}).HitTest(func(x, y float32, r ui.Rect) bool { return false })
		ui.Text(c, fmt.Sprintf("%d", a.countHostsInGroup(g.ID))).FontSize(11).TextColor(p.tertiary).SingleLine()
	})
	chip.OnClick(func() { a.selectVaultSection(g.ID) })
}

func (a *app) recentChip(c *ui.Context, h store.Host) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	effective := a.effectiveHost(h)
	chip := ui.ButtonBase(c.Key("recent-"+h.ID)).Label("Recent "+h.Title()).Tooltip(m.VaultRecentConnectTip(effective.Target())).Height(26).Padding(0, 9).Gap(6).Radius(13).AlignItems(ui.Center).Background(p.elevated).Border(1, p.border)
	if chip.Hovered() {
		chip.Border(1, p.borderStrong)
	}
	chip.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(m.CommonConnect()).Chosen() {
			a.connect(h)
		}
		menu.Separator()
		if menu.Item(m.CommonEditEllipsis()).Chosen() {
			a.editHost(h)
		}
		if menu.Item(m.CommonDuplicateEllipsis()).Chosen() {
			a.duplicating = duplicateDialog{open: true, sourceID: h.ID, name: m.DupDefaultName(h.Title())}
		}
		if menu.Item(m.CommonDeleteEllipsis()).Danger().Chosen() {
			a.deleting = deleteDialog{open: true, host: h}
		}
		if menu.Item(m.VaultMenuDeleteMultiple()).Chosen() {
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

type hostItemMatch struct{ id string }

func (a *app) hostCollection(c *ui.Context, hosts []store.Host, cols int, resized bool, dur time.Duration) {
	t := c.Theme()
	p := palette(t)
	if a.vaultListMode {
		ui.Column(c.Key("hostList")).Radius(8).Background(p.elevated).Border(1, p.border).Clip().Children(func() {
			for i, h := range hosts {
				if i > 0 {
					ui.Divider(c)
				}
				a.hostListRow(c, h, resized, dur)
			}
		})
		return
	}
	ui.Grid(c.Key("hostGrid")).Columns(cols).Gap(12).Children(func() {
		for _, h := range hosts {
			a.hostCard(c, h, resized, dur)
		}
	})
}

func (a *app) effectiveHost(h store.Host) store.Host {
	effective, err := a.groups.Effective(h)
	if err != nil {
		effective = h
	}
	if h.Auth == store.AuthCredential {
		if item, ok := a.credentialByID(h.CredentialID); ok && item.Username != "" {
			effective.Username = item.Username
		}
	} else if effective.Auth == store.AuthCredential && effective.Username == "" {
		if item, ok := a.credentialByID(effective.CredentialID); ok && item.Username != "" {
			effective.Username = item.Username
		}
	}
	return effective
}

func (a *app) attachHostBehavior(c *ui.Context, row ui.Element, h store.Host) (selected, dragOver bool) {
	m := a.msg(c)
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
		if isCompact(c) {
			a.mobileInspector = true
		}
	}
	if row.DoubleClicked() {
		a.connect(h)
	}
	services := c.Services()
	row.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(m.CommonConnect()).Chosen() {
			a.connect(h)
		}
		if menu.Item(m.InspProbeBtn()).Chosen() {
			a.probeHost(h)
		}
		if menu.Item(m.InspCopySSHConfig()).Chosen() {
			services.WriteClipboard(a.formatSSHConfigBlock(h))
			a.toast = m.InspSSHConfigCopied()
		}
		menu.Separator()
		if menu.Item(m.CommonEditEllipsis()).Chosen() {
			a.editHost(h)
		}
		if menu.Item(m.CommonDuplicateEllipsis()).Chosen() {
			a.duplicating = duplicateDialog{open: true, sourceID: h.ID, name: m.DupDefaultName(h.Title())}
		}
		if menu.Item(m.CommonDeleteEllipsis()).Danger().Chosen() {
			a.deleting = deleteDialog{open: true, host: h}
		}
		if menu.Item(m.VaultMenuDeleteMultiple()).Chosen() {
			a.selectHostsForDeletion(h.ID)
		}
	})
	return selected, dragOver
}

func (a *app) shortJumpLabel(h store.Host) string {
	_, chain, err := a.groups.Route(a.hosts, h)
	if err != nil || len(chain) == 0 {
		return ""
	}
	if len(chain) == 1 {
		return "↗ " + chain[0].Title()
	}
	return fmt.Sprintf("↗ %s → %s", chain[0].Title(), chain[len(chain)-1].Title())
}

func (a *app) hostCard(c *ui.Context, h store.Host, resized bool, dur time.Duration) {
	t := c.Theme()
	p := palette(t)
	effective := a.effectiveHost(h)

	card := ui.ButtonBase(c.Key(h.ID)).Label(h.Title()).Padding(13, 14).Radius(10).Gap(12).AlignItems(ui.Center).Justify(ui.Start).Background(p.elevated)
	if !resized {
		card.Transition(ui.ElementTransition{
			Position:  true,
			Size:      true,
			Match:     hostItemMatch{id: h.ID},
			Animation: new(ui.Animation{Duration: dur, Ease: ui.EaseInOut}),
			Enter:     &ui.Motion{Scale: 0.96, Opacity: 0.01},
		})
	}
	sel, over := a.attachHostBehavior(c, card, h)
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

	jumpLabel := a.shortJumpLabel(h)

	card.Children(func() {
		ui.Box(c).Size(36, 36).Radius(9).Background(tileBg).Center().Shrink(0).Children(func() {
			glyph(c, "server.rack", iconServer, 17, icCol)
		})
		ui.Column(c).Grow(1).Gap(3).Children(func() {
			m := a.msg(c)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, h.Title()).FontSize(13.5).FontWeight(600).Grow(1).SingleLine()
				if pr := a.probes[h.ID]; pr != nil && pr.done {
					if pr.ok {
						ms := max(1, int(pr.rtt.Milliseconds()))
						pill(c, m.InspReachableMs(ms), t.Success.Alpha(0.16), t.Success)
					} else {
						pill(c, m.InspUnreachable(), t.Danger.Alpha(0.14), t.Danger).Tooltip(pr.err)
					}
				}
				if jumpLabel != "" {
					ui.Text(c, jumpLabel).FontSize(11).FontWeight(500).TextColor(t.Accent).SingleLine().MaxWidth(120)
				}
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, effective.Target()).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).Grow(1).SingleLine()
				if h.Tags != "" {
					ui.Text(c, h.Tags).FontSize(11).TextColor(p.tertiary).SingleLine().MaxWidth(120)
				}
			})
		})
	})
}

func (a *app) hostListRow(c *ui.Context, h store.Host, resized bool, dur time.Duration) {
	t := c.Theme()
	p := palette(t)
	effective := a.effectiveHost(h)

	row := ui.ButtonBase(c.Key(h.ID)).Label(h.Title()).Height(40).Padding(0, 14).Gap(10).AlignItems(ui.Center).Justify(ui.Start)
	if !resized {
		row.Transition(ui.ElementTransition{
			Position:  true,
			Size:      true,
			Match:     hostItemMatch{id: h.ID},
			Animation: new(ui.Animation{Duration: dur, Ease: ui.EaseInOut}),
			Enter:     &ui.Motion{Scale: 0.98, Opacity: 0.01},
		})
	}
	sel, over := a.attachHostBehavior(c, row, h)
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
	jumpLabel := a.shortJumpLabel(h)

	row.Children(func() {
		dot(c, 7, dotCol)
		ui.Text(c, h.Title()).FontSize(13).FontWeight(500).Width(150).SingleLine()
		ui.Text(c, effective.Target()).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).Grow(1).SingleLine()
		if jumpLabel != "" {
			ui.Text(c, jumpLabel).FontSize(11).FontWeight(500).TextColor(t.Accent).SingleLine()
		}
	})
}

func (a *app) inspectorView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)

	h, ok := a.hostByID(a.selected)
	if !ok {
		return
	}
	effective := a.effectiveHost(h)
	gd := a.resolveGroupDefaults(h.GroupID)

	auth := m.InspAuthPassword()
	authFrom := ""
	if item, ok := a.credentialByID(effective.CredentialID); ok {
		auth = a.credentialLabelFor(m, item)
		if h.Auth == store.AuthGroup && gd.credFrom != "" {
			authFrom = gd.credFrom
		}
	} else if effective.Auth == store.AuthGroup || effective.Auth == store.AuthAgent {
		auth = m.InspAuthAgent()
	} else if effective.Auth == store.AuthKey {
		auth = m.InspAuthKey(effective.KeyPath)
		if h.Auth == store.AuthGroup && gd.keyFrom != "" {
			authFrom = gd.keyFrom
		}
	}
	userFrom := ""
	if h.Username == "" && h.Auth != store.AuthCredential && gd.userFrom != "" {
		userFrom = gd.userFrom
	}
	jumpFrom := ""
	if h.JumpID == "" && gd.jumpFrom != "" && gd.jump != "Direct" {
		jumpFrom = gd.jumpFrom
	}
	proxyDisplay := ""
	proxyFrom := ""
	if px, ok := a.proxyByID(effective.ProxyID); ok {
		proxyDisplay = a.proxyLabelFor(m, px)
	} else if effective.ProxyURL != "" {
		proxyDisplay = effective.ProxyURL
	}
	if proxyDisplay != "" {
		if h.ProxyID == "" && h.ProxyURL == "" && gd.proxyFrom != "" && gd.proxy != "Direct" {
			proxyFrom = gd.proxyFrom
		}
		if h.ProxyViaJump && a.route(h) != "" {
			proxyDisplay = m.InspProxyViaJump(proxyDisplay)
		}
	}

	tileBg := t.Surface
	icCol := t.TextMuted
	if col, ok := markerColors[h.Color]; ok {
		tileBg = col.Alpha(0.14)
		icCol = col
	}

	compact := isCompact(c)
	inspDur := 280 * time.Millisecond
	bodyDelay := 125 * time.Millisecond
	if compact {
		inspDur = 480 * time.Millisecond
		bodyDelay = 220 * time.Millisecond
	}

	ui.Column(c.Key("hostInspector")).Fill().Padding(16).Gap(14).Children(func() {
		hdr := ui.Row(c.Key("inspHdr-"+h.ID)).Gap(10).AlignItems(ui.Start)
		hdr.Transition(ui.ElementTransition{
			Animation: new(motionAnim(inspDur)),
			Enter:     &ui.Motion{X: -12, Scale: 0.92, Opacity: 0.01},
		})
		hdr.Children(func() {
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
					ui.Text(c, m.VaultUngrouped()).FontSize(11.5).TextColor(p.tertiary).SingleLine()
				}
			})
			ghostIconButton(c, "closeInspector", m.InspClose(), m.InspClose(),
				"xmark", iconClose, false, p.tertiary, func() { a.selected = ""; a.inspectGroup = ""; a.mobileInspector = false })
		})

		services := c.Services()
		pr := a.probes[h.ID]
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.PrimaryButton(c.Key("connect"), m.CommonConnect()).Grow(1).OnClick(func() { a.mobileInspector = false; a.connect(h) })
			ui.Button(c.Key("edit"), m.CommonEditEllipsis()).OnClick(func() { a.mobileInspector = false; a.editHost(h) })
			ghostIconButton(c, "probeHost", m.InspProbeBtn(), m.InspProbeTip(), "waveform.path.ecg", iconActivity,
				pr != nil && pr.checking, ui.Transparent, func() { a.probeHost(h) })
		})

		if pr != nil {
			ui.Row(c.Key("probeBanner")).Padding(6, 10).Gap(8).Radius(7).Background(t.Surface).Border(1, p.border).AlignItems(ui.Center).Children(func() {
				switch {
				case pr.checking:
					ui.Spinner(c)
					ui.Text(c, m.InspProbing()).FontSize(11.5).TextColor(t.TextMuted).Grow(1).SingleLine()
				case pr.ok:
					dot(c, 7, t.Success)
					ms := max(1, int(pr.rtt.Milliseconds()))
					ui.Text(c, m.InspReachableMs(ms)).Font("monospace").FontSize(11.5).FontWeight(600).TextColor(t.Success).Grow(1).SingleLine()
				default:
					dot(c, 7, t.Danger)
					ui.Text(c, m.InspUnreachable()).FontSize(11.5).FontWeight(500).TextColor(t.Danger).Grow(1).SingleLine().Tooltip(pr.err)
				}
			})
		}

		bodyFade := ui.Animation{Duration: 150 * time.Millisecond, Delay: bodyDelay, Ease: ui.EaseInOut, NonMotion: true}
		ui.Scroll(c.Key("inspScroll-"+h.ID)).Grow(1).Transition(ui.ElementTransition{
			Animation: new(bodyFade),
			Enter:     &ui.Motion{Opacity: 0.01},
		}).Children(func() {
			ui.Column(c).Gap(12).Children(func() {
				ui.Column(c.Key("inspProps")).Radius(9).Background(t.Surface).Border(1, p.border).Clip().Children(func() {
					a.propRow(c, m.InspAddress(), effective.Target(), userFrom, true, t.Text)
					ui.Divider(c)
					a.propRow(c, m.InspAuth(), auth, authFrom, false, t.Text)
					if h.ForwardAgent {
						ui.Divider(c)
						a.propRow(c, m.InspAgentForwarding(), m.InspEnabled(), "", false, t.Success)
					}
					if r := a.route(h); r != "" {
						ui.Divider(c)
						a.propRow(c, m.InspRoute(), m.InspViaRoute(r), jumpFrom, false, t.Accent)
					}
					if proxyDisplay != "" {
						ui.Divider(c)
						a.propRow(c, m.InspProxy(), proxyDisplay, proxyFrom, true, t.Text)
					}
					if h.Tags != "" {
						ui.Divider(c)
						a.propRow(c, m.InspTags(), h.Tags, "", false, t.TextMuted)
					}
					if h.StartupCommand != "" {
						ui.Divider(c)
						a.propRow(c, m.InspStartupCmd(), h.StartupCommand, "", true, t.Text)
					}
					if envMap := sshx.ParseEnv(h.Env); len(envMap) > 0 {
						ui.Divider(c)
						a.propRow(c, m.InspEnvVars(), m.InspEnvCount(len(envMap)), "", false, t.TextMuted)
					}
					if h.ConnectionCount > 0 {
						ui.Divider(c)
						stats := m.InspSessionsAt(int(h.ConnectionCount), time.UnixMilli(h.LastConnected).Local().Format("2006-01-02 15:04"))
						a.propRow(c, m.InspActivity(), stats, "", false, t.TextMuted)
					}
				})

				if h.Notes != "" {
					ui.Column(c.Key("inspNotes")).Gap(6).Children(func() {
						sectionCaption(c, m.InspNotesUpper()).Padding(0, 2)
						ui.Column(c).Radius(9).Background(t.Surface).Border(1, p.border).Padding(9, 11).Children(func() {
							ui.Text(c, h.Notes).FontSize(12).TextColor(t.Text).Selectable()
						})
					})
				}

				if rules := a.hostForwards[h.ID]; len(rules) > 0 {
					ui.Column(c).Gap(6).Children(func() {
						sectionCaption(c, m.InspPortForwardsUpper()).Padding(0, 2)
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
		ui.Row(c).Gap(6).Wrap().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Button(c.Key("dupInsp"), m.CommonDuplicateEllipsis()).OnClick(func() {
					a.duplicating = duplicateDialog{open: true, sourceID: h.ID, name: m.DupDefaultName(h.Title())}
				})
				ghostIconButton(c, "copySSHConfig", m.InspCopySSHConfig(), m.InspCopySSHConfig(),
					"doc.on.doc", iconCopy, false, t.TextMuted, func() {
						services.WriteClipboard(a.formatSSHConfigBlock(h))
						a.toast = m.InspSSHConfigCopied()
					})
			})
			del := ui.ButtonBase(c.Key("delete")).Label(m.CommonDeleteEllipsis()).Padding(5, 10).Radius(6)
			if del.Hovered() {
				del.Background(t.Danger.Alpha(0.12))
			}
			del.Children(func() {
				ui.Text(c, m.CommonDeleteEllipsis()).FontSize(12.5).FontWeight(500).TextColor(t.Danger)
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

func (a *app) vaultKeychainView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	services := c.Services()
	if a.library == nil {
		a.library = &credentialDialog{}
	}
	d := a.library

	ui.Column(c.Key("vaultKeychain")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.SidebarKeychain()).FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.credentials)), t.Surface, t.TextMuted)
			})
			ui.Row(c).Gap(6).Children(func() {
				ui.Button(c.Key("impKeyInline"), m.CredImportKey()).OnClick(func() { a.editCredential(store.Credential{IsKey: true}, false) })
				ui.Button(c.Key("genKeyInline"), m.CredGenerateKey()).OnClick(func() { a.editCredential(store.Credential{IsKey: true}, true) })
				ui.PrimaryButton(c.Key("newIdInline"), m.CredNewIdentity()).OnClick(func() { a.editCredential(store.Credential{}, false) })
				ui.Button(c.Key("doneKeyInline"), m.CommonDone()).OnClick(func() { a.selectVaultSection("") })
			})
		})
		if d.err != "" {
			ui.Text(c, d.err).FontSize(12).TextColor(t.Danger).Padding(0, 20, 8, 20)
		}
		ui.Scroll(c.Key("kcScroll")).Grow(1).Padding(4, 20, 20, 20).Children(func() {
			if len(a.credentials) == 0 {
				ui.Column(c).Padding(36).Center().Gap(8).Children(func() {
					ui.Text(c, m.CredEmptyTitle()).FontSize(14).FontWeight(500)
					ui.Text(c, m.CredEmptySub()).FontSize(12).TextColor(t.TextMuted)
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
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, item.Name).FontSize(13.5).FontWeight(600).Grow(1).SingleLine()
									if item.IsKey && item.Certificate != "" {
										pill(c, m.CredCertBadge(), t.Accent.Alpha(0.16), t.Accent)
									}
								})
								kind := m.CredKindIdentity()
								if item.IsKey {
									kind = m.CredKindKey()
									if algo := publicKeyAlgorithmLabel(item.PublicKey); algo != "" {
										kind += " · " + algo
									}
								} else if item.Username != "" {
									kind = m.CredKindIdentityUser(item.Username)
								}
								ui.Text(c, kind).FontSize(11.5).TextColor(t.TextMuted).SingleLine()
							})
						})
						ui.Row(c).Gap(6).Wrap().Children(func() {
							if item.IsKey {
								ui.Button(c.Key("inst-"+item.ID), m.CredInstallEllipsis()).OnClick(func() { a.openInstallKey(item) })
								ui.Button(c.Key("copy-"+item.ID), m.CredCopyPubKey()).OnClick(func() {
									services.WriteClipboard(item.PublicKey)
									a.toast = m.CredCopiedToast()
								})
								ui.Button(c.Key("exp-"+item.ID), m.CredExportEllipsis()).OnClick(func() { a.openExportKey(item) })
							} else if item.KeyID == "" {
								ui.Button(c.Key("copyPw-"+item.ID), m.CredCopyPassword()).OnClick(func() { a.copyCredentialPassword(services, item) })
							}
							ui.Button(c.Key("edit-"+item.ID), m.CommonEdit()).OnClick(func() { a.editCredential(item, false) })
							ui.Button(c.Key("del-"+item.ID), m.CommonDelete()).OnClick(func() {
								a.library = &credentialDialog{open: true, deleting: true, draft: item}
							})
						})
					})
				}
			})
		})
	})
}

func (a *app) vaultSnippetsView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)

	ui.Column(c.Key("vaultSnippets")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.SidebarSnippets()).FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.savedSnippets)), t.Surface, t.TextMuted)
			})
			ui.Row(c).Gap(6).Children(func() {
				ui.PrimaryButton(c.Key("newSnipInline"), m.SnipNewBtn()).OnClick(func() {
					a.snippets = snippetDialog{open: true, editing: true, list: a.savedSnippets}
				})
				ui.Button(c.Key("doneSnipInline"), m.CommonDone()).OnClick(func() { a.selectVaultSection("") })
			})
		})
		ui.Scroll(c.Key("snipScroll")).Grow(1).Padding(4, 20, 20, 20).Children(func() {
			if len(a.savedSnippets) == 0 {
				ui.Column(c).Padding(36).Center().Gap(8).Children(func() {
					ui.Text(c, m.SnipEmptyTitle()).FontSize(14).FontWeight(500)
					ui.Text(c, m.SnipEmptySub()).FontSize(12).TextColor(t.TextMuted)
				})
				return
			}
			ui.Grid(c).Columns(a.gridColumns(c, false)).Gap(12).Children(func() {
				for _, s := range a.savedSnippets {
					ui.Column(c.Key("snip-"+s.ID)).Padding(13, 14).Gap(8).Radius(10).Background(p.elevated).Border(1, p.border).Children(func() {
						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, s.Name).FontSize(13.5).FontWeight(600).Grow(1).SingleLine()
							if len(a.tabs) > 0 {
								ui.Button(c.Key("runIn-"+s.ID), m.SnipRunInEllipsis()).OnClick(func() {
									a.snippets = snippetDialog{open: true, list: a.savedSnippets, batch: a.sessionChoices()}
									if len(a.snippets.batch) == 0 {
										a.snippets.batch = nil
										a.snippets.err = m.SnipNeedTerminal()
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
							ui.Button(c.Key("editSnip-"+s.ID), m.CommonEdit()).OnClick(func() {
								a.snippets = snippetDialog{open: true, editing: true, draft: s, list: a.savedSnippets}
							})
							ui.Button(c.Key("delSnip-"+s.ID), m.CommonDelete()).OnClick(func() {
								a.snippets = snippetDialog{open: true, deleting: true, draft: s, list: a.savedSnippets}
							})
						})
					})
				}
			})
		})
	})
}

func (a *app) vaultForwardsView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	services := c.Services()
	activeCount := a.activeForwardCount()

	hPad := float32(20)
	if isCompact(c) {
		hPad = 12
	}

	ui.Column(c.Key("vaultForwards")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Padding(10, hPad).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.SidebarPortForwards()).FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.savedForwards)), t.Surface, t.TextMuted)
				if activeCount > 0 {
					pill(c, m.FwdActiveCount(activeCount), t.Success.Alpha(0.16), t.Success)
				}
			})
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				if activeCount > 0 {
					ui.Button(c.Key("stopAllFwd"), m.FwdStopAll()).OnClick(a.stopAllForwards)
				}
				ui.PrimaryButton(c.Key("newFwdInline"), m.FwdNewBtn()).Disabled(len(a.hosts) == 0).OnClick(a.openNewForwardInVault)
				ui.Button(c.Key("doneFwdInline"), m.CommonDone()).OnClick(func() { a.selectVaultSection("") })
			})
		})

		// Filter strip: All / Active / Local / Remote / Dynamic
		ui.Row(c.Key("fwdFilters")).Padding(0, hPad, 10, hPad).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			for _, fopt := range []struct {
				id, label string
			}{
				{"", m.FwdFilterAll()},
				{"active", m.FwdFilterActive()},
				{"Local", m.FwdDirLocal()},
				{"Remote", m.FwdDirRemote()},
				{"Dynamic", m.FwdDirDynamic()},
			} {
				sel := a.forwardFilter == fopt.id
				chip := ui.ButtonBase(c.Key("fwdFilt-"+fopt.id)).Label("Filter "+fopt.label).Height(26).Padding(0, 10).Radius(13).Center()
				fg := t.TextMuted
				switch {
				case sel:
					chip.Background(p.accentSoft).Border(1, t.Accent.Alpha(0.45))
					fg = t.Accent
				case chip.Hovered():
					chip.Background(p.hover).Border(1, p.borderStrong)
				default:
					chip.Background(p.elevated).Border(1, p.border)
				}
				chip.Children(func() {
					ui.Text(c, fopt.label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
				})
				chip.OnClick(func() { a.forwardFilter = fopt.id })
			}
		})

		var filtered []store.ForwardRule
		q := strings.ToLower(strings.TrimSpace(a.query))
		for _, rule := range a.savedForwards {
			f := a.forwardRuns[rule.ID]
			running := f != nil && f.cancel != nil
			switch a.forwardFilter {
			case "active":
				if !running {
					continue
				}
			case "Local", "Remote", "Dynamic":
				if rule.Direction != a.forwardFilter {
					continue
				}
			}
			if q != "" {
				hostTitle := ""
				if h, ok := a.hostByID(rule.HostID); ok {
					hostTitle = h.Title()
				}
				hay := strings.ToLower(hostTitle + " " + rule.Listen + " " + rule.Destination + " " + rule.Direction)
				if !strings.Contains(hay, q) {
					continue
				}
			}
			filtered = append(filtered, rule)
		}

		ui.Scroll(c.Key("fwdOverviewScroll")).Grow(1).Padding(4, hPad, 20, hPad).Children(func() {
			if len(a.savedForwards) == 0 {
				ui.Column(c).Padding(36).Center().Gap(10).Children(func() {
					ui.Text(c, m.FwdEmptyVaultTitle()).FontSize(14).FontWeight(500)
					ui.Text(c, m.FwdEmptyVaultSub()).FontSize(12).TextColor(t.TextMuted).TextAlign(ui.Center)
					if len(a.hosts) > 0 {
						ui.PrimaryButton(c.Key("newFwdEmpty"), m.FwdNewBtn()).OnClick(a.openNewForwardInVault)
					}
				})
				return
			}
			if len(filtered) == 0 {
				ui.Column(c).Padding(28).Center().Gap(8).Children(func() {
					ui.Text(c, m.FwdNoFilterMatch()).FontSize(13).TextColor(t.TextMuted)
				})
				return
			}
			ui.Column(c).Gap(8).Children(func() {
				for _, rule := range filtered {
					f := a.forwardRuns[rule.ID]
					running := f != nil && f.cancel != nil
					hostName := rule.HostID
					var host store.Host
					hasHost := false
					if h, ok := a.hostByID(rule.HostID); ok {
						hostName, host, hasHost = h.Title(), h, true
					}
					copyAddr := rule.Listen
					if running && f.handle != nil {
						copyAddr = f.handle.Address
					}
					spec := rule.Listen + " → " + rule.Destination
					if rule.Direction == "Dynamic" {
						spec = rule.Listen + " (SOCKS5)"
					}
					badge := "-" + rule.Direction[:1]
					connTab := a.connectedTabForHost(rule.HostID)

					ui.Column(c.Key("fwdCard-"+rule.ID)).Padding(12, 14).Gap(8).Radius(9).Background(p.elevated).Border(1, p.border).Children(func() {
						ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
							monoPill(c, badge, p.accentSoft, t.Accent)
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, hostName).FontSize(13.5).FontWeight(600).SingleLine()
									if rule.AutoStart {
										pill(c, m.FwdAutoBadge(), t.Surface, t.TextMuted)
									}
								})
								ui.Text(c, spec).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
							})
							if running {
								lbl := m.FwdStatusStarting()
								if f.handle != nil {
									lbl = m.FwdStatusListeningShort(f.handle.Address)
								}
								pill(c, lbl, t.Success.Alpha(0.16), t.Success)
							} else {
								pill(c, m.FwdStatusIdle(), t.Surface, p.tertiary)
							}
						})
						if f != nil && f.err != "" {
							ui.Text(c, f.err).FontSize(11.5).TextColor(t.Danger)
						}
						ui.Row(c).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
							switch {
							case running:
								ui.Button(c.Key("stopFwd-"+rule.ID), m.CommonStop()).OnClick(func() { f.stop() })
							case connTab != nil:
								ui.PrimaryButton(c.Key("startFwd-"+rule.ID), m.CommonStart()).OnClick(func() { a.startForward(connTab, rule) })
							case hasHost:
								ui.Button(c.Key("connFwd-"+rule.ID), m.FwdConnectStart()).OnClick(func() { a.connectAndStartForward(host, rule.ID) })
							}
							ui.Button(c.Key("copyFwd-"+rule.ID), m.FwdCopyAddr()).OnClick(func() {
								services.WriteClipboard(copyAddr)
								a.toast = m.FwdAddrCopied(copyAddr)
							})
							ui.Button(c.Key("editFwd-"+rule.ID), m.CommonEdit()).OnClick(func() { a.openEditForwardInVault(rule) })
							ui.Button(c.Key("delFwd-"+rule.ID), m.CommonDelete()).OnClick(func() { a.deleteForward(rule) })
						})
					})
				}
			})
		})
	})
}
