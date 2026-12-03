package app

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"pier/internal/store"
)

type snippetDialog struct {
	batch                   []sessionChoice
	open, editing, deleting bool
	list                    []store.Snippet
	draft                   store.Snippet
	variables, values       []string
	target                  *terminal.Terminal
	err                     string
}

func (a *app) openSnippets() {
	if a.store == nil {
		a.toast = a.msg(nil).CommonDbNotOpen()
		return
	}
	a.snippets = snippetDialog{open: true}
	if a.active >= 0 && a.active < len(a.tabs) && a.tabs[a.active].state == tabConnected {
		a.snippets.target = a.tabs[a.active].term
	}
	a.loadSnippets()
}

func (a *app) loadSnippets() {
	d := &a.snippets
	rows, err := a.store.Snippets(context.Background())
	if err != nil {
		d.err = err.Error()
		return
	}
	d.list = rows
	a.savedSnippets = rows
}

var snippetPlaceholder = regexp.MustCompile(`\{\{([a-zA-Z_][a-zA-Z0-9_]*)\}\}`)

func (a *app) prepareSnippet(s store.Snippet) {
	d := &a.snippets
	d.draft = s
	d.variables = nil
	for _, match := range snippetPlaceholder.FindAllStringSubmatch(s.Body, -1) {
		if !slices.Contains(d.variables, match[1]) {
			d.variables = append(d.variables, match[1])
		}
	}
	d.values = make([]string, len(d.variables))
	if len(d.variables) == 0 && d.batch == nil {
		a.runSnippet()
	}
}

func (a *app) runSnippet() {
	d := &a.snippets
	m := a.msg(nil)
	var targets []*terminal.Terminal
	if d.batch != nil {
		var err error
		targets, err = a.chosenTerminals(m, d.batch)
		if err != nil {
			d.err = err.Error()
			return
		}
	} else {
		if a.active < 0 || a.active >= len(a.tabs) || a.tabs[a.active].state != tabConnected || d.target == nil || a.tabs[a.active].term != d.target {
			d.err = m.SnipSessionEnded()
			return
		}
		targets = append(targets, d.target)
	}
	cmd := snippetPlaceholder.ReplaceAllStringFunc(d.draft.Body, func(token string) string { return d.values[slices.Index(d.variables, token[2:len(token)-2])] })
	cmd = strings.ReplaceAll(cmd, "\r\n", "\n")
	data := []byte(strings.TrimRight(cmd, "\r\n") + "\r")
	for _, term := range targets {
		term.Send(data)
	}
	d.open = false
}

func (a *app) snippetsView(c *ui.Context) {
	d := &a.snippets
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("snippetsModal")).Width(modalWidth(c, 470)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
			sheetHeader(c, m.SidebarSnippets(), m.SnipSubtitle())
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			back := func() {
				d.editing, d.deleting = false, false
				d.batch = nil
				d.variables = nil
				d.err = ""
				if a.active < 0 && a.vaultSection == "snippets" {
					d.open = false
				}
			}
			switch {
			case d.deleting:
				ui.Text(c, m.SnipDeleteConfirm(d.draft.Name)).FontSize(14).FontWeight(500)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(back)
					ui.Button(c, m.SnipDeleteBtn()).OnClick(func() {
						if err := a.store.DeleteSnippet(context.Background(), d.draft.ID); err != nil {
							d.err = err.Error()
							return
						}
						back()
						a.loadSnippets()
					})
				})
			case d.editing:
				insetCard(c, m.SnipSecSnippet(), func() {
					ui.TextInput(c.Key("name"), &d.draft.Name).Placeholder(m.SnipNamePlaceholder()).AutoFocus()
					ui.TextArea(c.Key("body"), &d.draft.Body).Label(m.SnipCommandLabel()).Placeholder(m.SnipCommandPlaceholder()).Lines(3, 8)
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(back)
					ui.PrimaryButton(c, m.SnipSaveBtn()).OnClick(func() {
						if err := a.store.SaveSnippet(context.Background(), d.draft); err != nil {
							d.err = err.Error()
							return
						}
						back()
						a.loadSnippets()
					})
				})
			case len(d.variables) > 0 || d.batch != nil:
				insetCard(c, d.draft.Name, func() {
					ui.Scroll(c).MaxHeight(260).Children(func() {
						ui.Column(c).Gap(8).Children(func() {
							for i := range d.batch {
								choice := &d.batch[i]
								ui.Checkbox(c.Key(choice.tab.id), &choice.selected, choice.label)
							}
							for i, name := range d.variables {
								ui.Text(c, name).FontSize(12).FontWeight(500)
								input := ui.TextInput(c.Key(name), &d.values[i]).Label(m.SnipValueFor(name))
								if i == 0 {
									input.AutoFocus()
								}
							}
						})
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(back)
					if d.batch == nil {
						ui.PrimaryButton(c, m.SnipRunBtn()).OnClick(a.runSnippet)
					} else {
						count := 0
						for _, choice := range d.batch {
							if choice.selected {
								count++
							}
						}
						ui.PrimaryButton(c, m.SnipRunInSessions(count)).Disabled(count == 0).OnClick(a.runSnippet)
					}
				})
			default:
				ui.Scroll(c).MaxHeight(300).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						if len(d.list) == 0 {
							ui.Text(c, m.SnipEmptyTitle()).FontSize(12.5).TextColor(t.TextMuted).Padding(8, 4)
						}
						for _, s := range d.list {
							ui.Column(c.Key(s.ID)).Padding(10).Gap(6).Radius(8).Background(p.elevated).Border(1, p.border).Children(func() {
								ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
									ui.Text(c, s.Name).FontSize(13).FontWeight(500).Grow(1).SingleLine()
									ui.Button(c, m.CommonRun()).Disabled(d.target == nil).OnClick(func() { a.prepareSnippet(s) })
									if len(a.tabs) > 1 {
										ui.Button(c, m.SnipRunInEllipsis()).OnClick(func() {
											d.batch = a.sessionChoices()
											if len(d.batch) == 0 {
												d.batch = nil
												d.err = m.SnipNeedTerminal()
												return
											}
											d.err = ""
											a.prepareSnippet(s)
										})
									}
									ui.Button(c, m.CommonEdit()).OnClick(func() { d.draft = s; d.editing = true })
									ui.Button(c, m.CommonDelete()).OnClick(func() { d.draft = s; d.deleting = true })
								})
								ui.Text(c, s.Body).Font("monospace").FontSize(11).TextColor(t.TextMuted).SingleLine()
							})
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.SpaceBetween).Children(func() {
					ui.Button(c, m.SnipNewBtn()).OnClick(func() { d.draft = store.Snippet{}; d.editing = true })
					ui.PrimaryButton(c, m.CommonDone()).OnClick(func() { d.open = false })
				})
			}
		})
	})
}
