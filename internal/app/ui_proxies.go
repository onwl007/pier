package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"pier/internal/sshx"
	"pier/internal/store"
	"pier/locales"
)

type proxyDialog struct {
	open, editing, deleting, working bool
	protoIndex                       int // 0 = SOCKS5, 1 = HTTP
	draft                            store.Proxy
	port                             string
	secret                           string
	clearSecret                      bool
	revealPassword                   bool
	revealedLoaded                   bool
	err                              string
}

func (a *app) proxyByID(id string) (store.Proxy, bool) {
	i := slices.IndexFunc(a.proxies, func(p store.Proxy) bool { return id != "" && p.ID == id })
	if i < 0 {
		return store.Proxy{}, false
	}
	return a.proxies[i], true
}

func (a *app) proxyLabelFor(m locales.Messages, p store.Proxy) string {
	proto := strings.ToUpper(cmp.Or(p.Protocol, "socks5"))
	return m.ProxyKindLabel(proto, p.Name, p.Endpoint())
}

func (a *app) openProxies() {
	if a.store == nil {
		a.toast = a.msg(nil).CommonDbNotOpen()
		return
	}
	a.proxyLibrary = &proxyDialog{open: true}
	if err := a.store.RetryCredentialCleanup(context.Background()); err != nil {
		a.proxyLibrary.err = err.Error()
	}
}

func (a *app) editProxy(p store.Proxy) {
	protoIdx := 0
	defaultPort := "1080"
	if strings.EqualFold(p.Protocol, "http") {
		protoIdx = 1
		defaultPort = "8080"
	}
	portStr := defaultPort
	if p.Port > 0 {
		portStr = strconv.Itoa(p.Port)
	}
	if p.Protocol == "" {
		p.Protocol = "socks5"
	}
	a.proxyLibrary = &proxyDialog{
		open:       true,
		editing:    true,
		protoIndex: protoIdx,
		draft:      p,
		port:       portStr,
	}
}

func (a *app) toggleRevealProxyPassword(d *proxyDialog) {
	if d.revealPassword {
		d.revealPassword = false
		return
	}
	if !d.revealedLoaded && d.secret == "" && d.draft.ID != "" && d.draft.HasPassword && a.store != nil {
		pw, err := a.store.ProxySecret(context.Background(), d.draft.ID)
		if err != nil {
			d.err = err.Error()
			return
		}
		d.secret = pw
		d.revealedLoaded = true
	}
	d.revealPassword = true
}

func (a *app) saveProxy(d *proxyDialog) {
	if d.working {
		return
	}
	m := a.msg(nil)
	p := d.draft
	if d.protoIndex == 1 {
		p.Protocol = "http"
	} else {
		p.Protocol = "socks5"
	}
	port, err := strconv.Atoi(strings.TrimSpace(d.port))
	if strings.TrimSpace(d.port) == "" {
		if p.Protocol == "http" {
			port, err = 8080, nil
		} else {
			port, err = 1080, nil
		}
	}
	if err != nil || port < 1 || port > 65535 {
		d.err = m.HostFormErrPort()
		return
	}
	p.Port = port
	p.Name = strings.TrimSpace(p.Name)
	p.Address = strings.TrimSpace(p.Address)
	p.Username = strings.TrimSpace(p.Username)

	var replacement *string
	if d.clearSecret || (p.Username == "" && p.HasPassword) {
		empty := ""
		replacement = &empty
	} else if d.secret != "" {
		pw := d.secret
		replacement = &pw
	}
	d.working = true
	d.err = ""
	go func() {
		_, saveErr := a.store.SaveProxy(context.Background(), p, replacement)
		a.post(func() {
			a.reload()
			if a.proxyLibrary != d || !d.open {
				if saveErr != nil {
					a.toast = saveErr.Error()
				}
				return
			}
			d.working = false
			if errors.Is(saveErr, store.ErrCredentialCleanup) {
				if a.active < 0 && a.vaultSection == "proxies" {
					a.proxyLibrary = &proxyDialog{}
				} else {
					a.openProxies()
				}
				a.toast = saveErr.Error()
				return
			}
			if saveErr != nil {
				d.err = saveErr.Error()
				return
			}
			if a.active < 0 && a.vaultSection == "proxies" {
				a.proxyLibrary = &proxyDialog{}
				return
			}
			a.openProxies()
		})
	}()
}

func (a *app) probeProxy(p store.Proxy) {
	if p.ID == "" {
		return
	}
	if a.probes == nil {
		a.probes = make(map[string]*probeState)
	}
	key := "proxy:" + p.ID
	st := &probeState{checking: true}
	a.probes[key] = st
	fn := a.probeFn
	if fn == nil {
		fn = sshx.ProbeTCP
	}
	addr := p.Address
	port := cmp.Or(p.Port, 1080)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rtt, err := fn(ctx, addr, port, "")
		a.post(func() {
			if a.probes[key] != st {
				return
			}
			st.checking = false
			st.done = true
			if err != nil {
				st.ok = false
				st.err = err.Error()
			} else {
				st.ok = true
				st.rtt = rtt
			}
		})
	}()
}

func (a *app) proxiesView(c *ui.Context) {
	d := a.proxyLibrary
	if d == nil {
		return
	}
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	closeOrList := func() {
		if a.active < 0 && a.vaultSection == "proxies" {
			a.proxyLibrary = &proxyDialog{}
			return
		}
		a.openProxies()
	}
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("proxiesModal")).Width(modalWidth(c, 480)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
			sheetHeader(c, m.ProxyTitle(), m.ProxySubtitle(a.keychainName(m)))
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			switch {
			case d.working:
				ui.Row(c).Padding(16).Center().Children(func() { ui.Spinner(c) })
			case d.deleting:
				ui.Text(c, m.ProxyDeleteConfirm(d.draft.Name)).FontSize(14).FontWeight(500)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(closeOrList)
					ui.Button(c, m.ProxyDeleteBtn()).OnClick(func() {
						if err := a.store.DeleteProxy(context.Background(), d.draft.ID); err != nil {
							if errors.Is(err, store.ErrCredentialCleanup) {
								a.reload()
								closeOrList()
								a.toast = err.Error()
								return
							}
							d.err = err.Error()
							return
						}
						a.reload()
						closeOrList()
					})
				})
			case d.editing:
				insetCard(c, m.ProxySecDetails(), func() {
					ui.Form(c, func() {
						ui.Field(c, m.ProxyName(), func() {
							ui.TextInput(c.Key("proxyName"), &d.draft.Name).Placeholder(m.ProxyNamePlaceholder()).AutoFocus()
						})
						ui.Field(c, m.ProxyProtocol(), func() {
							ui.Segmented(c.Key("proxyProto"), &d.protoIndex, "SOCKS5", "HTTP").OnChange(func() {
								if d.protoIndex == 1 && d.port == "1080" {
									d.port = "8080"
								} else if d.protoIndex == 0 && d.port == "8080" {
									d.port = "1080"
								}
							})
						})
						ui.Field(c, m.ProxyAddress(), func() {
							ui.Row(c).Gap(6).Children(func() {
								ui.TextInput(c.Key("proxyHost"), &d.draft.Address).Placeholder(m.ProxyAddressPlaceholder()).Grow(1)
								ui.TextInput(c.Key("proxyPort"), &d.port).Label(m.ProxyPort()).Width(80)
							})
						})
					})
				})
				insetCard(c, m.ProxySecAuth(), func() {
					ui.Form(c, func() {
						ui.Field(c, m.ProxyUsername(), func() {
							ui.TextInput(c.Key("proxyUser"), &d.draft.Username)
						})
						ui.Field(c, m.ProxyPassword(), func() {
							ui.Row(c).Gap(6).Children(func() {
								field := ui.TextInput(c.Key("proxyPass"), &d.secret).Grow(1).OnChange(func() {
									if d.secret != "" {
										d.clearSecret = false
									}
								})
								if !d.revealPassword {
									field.Password()
								}
								if d.draft.ID != "" && d.draft.HasPassword && !d.clearSecret {
									field.Placeholder(m.ProxyKeepPasswordPlaceholder())
								}
								if (d.draft.ID != "" && d.draft.HasPassword && !d.clearSecret) || d.secret != "" {
									toggleLabel := m.CredShowPassword()
									if d.revealPassword {
										toggleLabel = m.CredHidePassword()
									}
									ui.Button(c.Key("revealProxyPw"), toggleLabel).OnClick(func() { a.toggleRevealProxyPassword(d) })
								}
								if d.draft.ID != "" && d.draft.HasPassword && !d.clearSecret {
									ui.Button(c.Key("clearProxyPw"), m.ProxyClearPasswordBtn()).OnClick(func() {
										d.secret = ""
										d.clearSecret = true
										d.revealPassword = false
									})
								}
							})
						})
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(closeOrList)
					ui.PrimaryButton(c.Key("saveProxyBtn"), m.ProxySaveBtn()).OnClick(func() { a.saveProxy(d) })
				})
			default:
				ui.Scroll(c).MaxHeight(300).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						if len(a.proxies) == 0 {
							ui.Text(c, m.ProxyEmptyTitle()).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 4)
						}
						for _, item := range a.proxies {
							ui.Row(c.Key("pm-"+item.ID)).Padding(8, 10).Gap(8).Radius(8).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
								glyph(c, "network", iconLink, 14, t.Accent)
								ui.Text(c, a.proxyLabelFor(m, item)).FontSize(13).FontWeight(500).Grow(1).SingleLine()
								if item.Username != "" {
									pill(c, m.ProxyAuthBadge(), t.Accent.Alpha(0.16), t.Accent)
								}
								ui.Button(c.Key("pmEdit-"+item.ID), m.CommonEdit()).OnClick(func() { a.editProxy(item) })
								ui.Button(c.Key("pmDel-"+item.ID), m.CommonDelete()).OnClick(func() { d.draft = item; d.deleting = true })
							})
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
					ui.Button(c, m.ProxyNewBtn()).OnClick(func() { a.editProxy(store.Proxy{}) })
					ui.PrimaryButton(c, m.CommonDone()).OnClick(func() { d.open = false })
				})
			}
		})
	})
	if !d.open && a.proxyLibrary == d && !(a.active < 0 && a.vaultSection == "proxies") {
		a.proxyLibrary = nil
	}
}

func (a *app) vaultProxiesView(c *ui.Context) {
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	if a.proxyLibrary == nil {
		a.proxyLibrary = &proxyDialog{}
	}
	d := a.proxyLibrary

	ui.Column(c.Key("vaultProxies")).Grow(1).Background(p.canvas).Children(func() {
		ui.Row(c).Height(52).Padding(0, 20).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Row(c).Grow(1).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, m.SidebarProxies()).FontSize(16).FontWeight(600).SingleLine()
				pill(c, fmt.Sprintf("%d", len(a.proxies)), t.Surface, t.TextMuted)
			})
			ui.Row(c).Gap(6).Children(func() {
				ui.PrimaryButton(c.Key("newProxyInline"), m.ProxyNewBtn()).OnClick(func() { a.editProxy(store.Proxy{}) })
				ui.Button(c.Key("doneProxyInline"), m.CommonDone()).OnClick(func() { a.selectVaultSection("") })
			})
		})
		if d.err != "" {
			ui.Text(c, d.err).FontSize(12).TextColor(t.Danger).Padding(0, 20, 8, 20)
		}
		ui.Scroll(c.Key("proxyScroll")).Grow(1).Padding(4, 20, 20, 20).Children(func() {
			if len(a.proxies) == 0 {
				ui.Column(c).Padding(36).Center().Gap(8).Children(func() {
					ui.Text(c, m.ProxyEmptyTitle()).FontSize(14).FontWeight(500)
					ui.Text(c, m.ProxyEmptySub()).FontSize(12).TextColor(t.TextMuted)
				})
				return
			}
			ui.Grid(c).Columns(a.gridColumns(c, false)).Gap(12).Children(func() {
				for _, item := range a.proxies {
					pr := a.probes["proxy:"+item.ID]
					ui.Column(c.Key("px-"+item.ID)).Padding(13, 14).Gap(10).Radius(10).Background(p.elevated).Border(1, p.border).Children(func() {
						ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(34, 34).Radius(9).Background(p.accentSoft).Center().Shrink(0).Children(func() {
								glyph(c, "network", iconLink, 15, t.Accent)
							})
							ui.Column(c).Grow(1).Gap(2).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, item.Name).FontSize(13.5).FontWeight(600).Grow(1).SingleLine()
									if pr != nil && pr.done {
										if pr.ok {
											ms := max(1, int(pr.rtt.Milliseconds()))
											pill(c, m.InspReachableMs(ms), t.Success.Alpha(0.16), t.Success)
										} else {
											pill(c, m.InspUnreachable(), t.Danger.Alpha(0.14), t.Danger).Tooltip(pr.err)
										}
									}
									if item.Username != "" {
										pill(c, m.ProxyAuthBadge(), t.Accent.Alpha(0.16), t.Accent)
									}
								})
								sub := strings.ToUpper(item.Protocol) + " · " + item.Endpoint()
								if item.Username != "" {
									sub += " · " + item.Username
								}
								ui.Text(c, sub).Font("monospace").FontSize(11.5).TextColor(t.TextMuted).SingleLine()
							})
						})
						ui.Row(c).Gap(6).Wrap().Children(func() {
							ui.Button(c.Key("pingPx-"+item.ID), m.InspProbeBtn()).Disabled(pr != nil && pr.checking).OnClick(func() { a.probeProxy(item) })
							ui.Button(c.Key("editPx-"+item.ID), m.CommonEdit()).OnClick(func() { a.editProxy(item) })
							ui.Button(c.Key("delPx-"+item.ID), m.CommonDelete()).OnClick(func() {
								a.proxyLibrary = &proxyDialog{open: true, deleting: true, draft: item}
							})
						})
					})
				}
			})
		})
	})
}
