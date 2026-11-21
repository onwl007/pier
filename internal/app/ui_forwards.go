package app

import (
	"context"
	"slices"
	"strings"
	"uuid"

	"github.com/egoist/mygo/ui"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

type activeForward struct {
	done   chan struct{}
	cancel context.CancelFunc
	handle *sshx.Forward
	err    string
}
type forwardDialog struct {
	open, editing  bool
	tab            *tab
	draft          store.ForwardRule
	directionLabel string
	err            string
}

func (a *app) loadForwards(t *tab) {
	if t.host.ID != "" && a.store != nil {
		rules, err := a.store.ForwardRules(context.Background(), t.host.ID)
		if err != nil {
			a.toast = err.Error()
			return
		}
		t.rules = rules
	}
	for _, rule := range t.rules {
		if rule.AutoStart {
			a.startForward(t, rule)
		}
	}
}

// A saved auto-start rule has one listener per host, even when several
// terminal tabs share that host. Transfer it when its owning session ends.
func (a *app) handoffForward(t *tab, r store.ForwardRule) {
	if !r.AutoStart || r.HostID == "" {
		return
	}
	for _, other := range a.tabs {
		if other != t && other.host.ID == r.HostID && other.sess != nil && other.state == tabConnected {
			a.startForward(other, r)
			return
		}
	}
}

func (a *app) startForward(t *tab, r store.ForwardRule) {
	if t.sess == nil || t.state != tabConnected {
		return
	}
	if t.forwards == nil {
		t.forwards = map[string]*activeForward{}
	}
	if a.forwardRuns == nil {
		a.forwardRuns = map[string]*activeForward{}
	}
	if f := a.forwardRuns[r.ID]; f != nil && f.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	previous := a.forwardRuns[r.ID]
	f := &activeForward{cancel: cancel, done: make(chan struct{})}
	a.forwardRuns[r.ID] = f
	t.forwards[r.ID] = f
	sess := t.sess
	report := func(err error) {
		a.post(func() {
			if a.forwardRuns[r.ID] == f {
				f.err = err.Error()
			}
		})
	}
	go func() {
		defer close(f.done)
		if previous != nil {
			<-previous.done
		}
		if ctx.Err() != nil {
			return
		}
		handle, err := sess.StartForward(ctx, r.Direction, r.Listen, r.Destination, report)
		a.post(func() {
			if a.forwardRuns[r.ID] != f || ctx.Err() != nil {
				cancel()
				return
			}
			if err != nil {
				cancel()
				f.cancel = nil
				f.err = err.Error()
				return
			}
			f.handle = handle
		})
		if handle != nil {
			<-handle.Done()
			cancel()
			a.post(func() {
				if a.forwardRuns[r.ID] == f {
					running := f.cancel != nil
					f.cancel = nil
					f.handle = nil
					if running {
						select {
						case <-sess.Done():
							a.handoffForward(t, r)
						default:
						}
					}
				}
			})
		}
	}()
}

func (f *activeForward) stop() {
	if f != nil && f.cancel != nil {
		f.cancel()
		f.cancel = nil
		f.handle = nil
		f.err = ""
	}
}

func (a *app) openForwards() {
	if a.active < 0 || a.active >= len(a.tabs) || a.tabs[a.active].sess == nil || a.tabs[a.active].state != tabConnected {
		a.toast = a.msg(nil).FwdConnectFirst()
		return
	}
	a.forwarding = forwardDialog{open: true, tab: a.tabs[a.active]}
}

func (a *app) saveForward() {
	d := &a.forwarding
	m := a.msg(nil)
	r := d.draft
	if d.directionLabel != "" {
		r.Direction = directionFromLabel(m, d.directionLabel)
	}
	r.Listen = strings.TrimSpace(r.Listen)
	r.Destination = strings.TrimSpace(r.Destination)
	if r.Direction == "Dynamic" {
		r.Destination = ""
	}
	if err := sshx.ValidateForward(r.Direction, r.Listen, r.Destination); err != nil {
		d.err = err.Error()
		return
	}
	if r.HostID != "" {
		var err error
		r, err = a.store.SaveForward(context.Background(), r)
		if err != nil {
			d.err = err.Error()
			return
		}
		a.reload()
	} else if r.ID == "" {
		r.ID = uuid.New().String()
	}
	for _, t := range a.tabs {
		if t != d.tab && (r.HostID == "" || t.host.ID != r.HostID) {
			continue
		}
		idx := slices.IndexFunc(t.rules, func(old store.ForwardRule) bool { return old.ID == r.ID })
		if idx < 0 {
			t.rules = append(t.rules, r)
		} else {
			t.forwards[r.ID].stop()
			t.rules[idx] = r
		}
	}
	d.editing = false
	d.err = ""
	a.startForward(d.tab, r)
}

func (a *app) deleteForward(r store.ForwardRule) {
	if r.HostID != "" {
		if err := a.store.DeleteForward(context.Background(), r.ID); err != nil {
			a.forwarding.err = err.Error()
			return
		}
		a.reload()
	}
	for _, other := range a.tabs {
		other.forwards[r.ID].stop()
		delete(other.forwards, r.ID)
		other.rules = slices.DeleteFunc(other.rules, func(old store.ForwardRule) bool { return old.ID == r.ID })
	}
	delete(a.forwardRuns, r.ID)
}

func (a *app) forwardsView(c *ui.Context) {
	d := &a.forwarding
	if !d.open {
		return
	}
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(modalWidth(c, 520)).Gap(14).Children(func() {
			sheetHeader(c, m.FwdModalTitle(d.tab.host.Title()), m.FwdModalSub())
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			if d.editing {
				if d.directionLabel == "" {
					d.directionLabel = directionLabel(m, d.draft.Direction)
				}
				insetCard(c, m.FwdSecRule(), func() {
					ui.Form(c, func() {
						ui.Field(c, m.FwdDirection(), func() {
							ui.Select(c, &d.directionLabel, directionLabels(m)).OnChange(func() {
								d.draft.Direction = directionFromLabel(m, d.directionLabel)
							})
						})
						ui.Field(c, m.FwdListenAddr(), func() { ui.TextInput(c, &d.draft.Listen).Label(m.FwdListenAddr()) })
						if d.draft.Direction != "Dynamic" {
							ui.Field(c, m.FwdDestination(), func() { ui.TextInput(c, &d.draft.Destination).Label(m.FwdDestination()).Placeholder("127.0.0.1:5432") })
						}
						if d.draft.HostID != "" {
							ui.Checkbox(c, &d.draft.AutoStart, m.FwdAutoStart())
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.editing = false; d.err = "" })
					ui.PrimaryButton(c, m.FwdSaveStart()).OnClick(a.saveForward)
				})
				return
			}
			ui.Scroll(c).MaxHeight(300).Children(func() {
				ui.Column(c).Gap(8).Children(func() {
					if len(d.tab.rules) == 0 {
						ui.Text(c, m.FwdEmptyHost()).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 4)
					}
					for _, rule := range d.tab.rules {
						status := m.FwdStatusStopped()
						statusColor := t.TextMuted
						f := a.forwardRuns[rule.ID]
						if f != nil && f.cancel != nil {
							status = m.FwdStatusStarting()
							statusColor = t.Warning
							if f.handle != nil {
								status = m.FwdStatusListening(f.handle.Address)
								statusColor = t.Success
							}
						}
						label := directionLabel(m, rule.Direction) + " · " + rule.Listen
						if rule.Direction == "Dynamic" {
							label += " (SOCKS5)"
						} else {
							label += " → " + rule.Destination
						}
						ui.Column(c.Key(rule.ID)).Padding(10, 12).Gap(6).Radius(8).Background(p.elevated).Border(1, p.border).Children(func() {
							ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
								monoPill(c, "-"+rule.Direction[:1], p.accentSoft, t.Accent)
								ui.Column(c).Grow(1).Gap(2).Children(func() {
									ui.Text(c, label).Font("monospace").FontSize(12).FontWeight(500).SingleLine()
									ui.Text(c, status).FontSize(11.5).TextColor(statusColor).SingleLine()
								})
							})
							if f != nil && f.err != "" {
								ui.Text(c, f.err).FontSize(11.5).TextColor(t.Danger)
							}
							ui.Row(c).Gap(6).Children(func() {
								if f != nil && f.cancel != nil {
									ui.Button(c, m.CommonStop()).OnClick(func() { f.stop() })
								} else {
									ui.Button(c, m.CommonStart()).Disabled(d.tab.state != tabConnected).OnClick(func() { a.startForward(d.tab, rule) })
								}
								ui.Button(c, m.CommonEdit()).OnClick(func() {
									d.editing = true
									d.draft = rule
									d.directionLabel = directionLabel(m, rule.Direction)
									d.err = ""
								})
								ui.Button(c, m.CommonRemove()).OnClick(func() { a.deleteForward(rule) })
							})
						})
					}
				})
			})
			ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
				ui.Button(c, m.FwdNewBtn()).Disabled(d.tab.state != tabConnected).OnClick(func() {
					d.editing = true
					d.err = ""
					d.draft = store.ForwardRule{HostID: d.tab.host.ID, Direction: "Local", Listen: "127.0.0.1:0"}
					d.directionLabel = directionLabel(m, d.draft.Direction)
				})
				ui.PrimaryButton(c, m.CommonDone()).OnClick(func() { d.open = false })
			})
		})
	})
}
