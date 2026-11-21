package app

import (
	"errors"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

type sessionChoice struct {
	tab      *tab
	term     *terminal.Terminal
	label    string
	selected bool
}

func (a *app) sessionChoices() []sessionChoice {
	var choices []sessionChoice
	for i, tb := range a.tabs {
		if tb.state == tabConnected && tb.term != nil {
			choices = append(choices, sessionChoice{tab: tb, term: tb.term, label: a.tabLabel(i), selected: i == a.active})
		}
	}
	return choices
}

// Keep the terminal identity from the picker. A reconnect starts a new
// shell, which must be selected before sending it any input.
func chosenTerminals(choices []sessionChoice) ([]*terminal.Terminal, error) {
	var targets []*terminal.Terminal
	for _, c := range choices {
		if !c.selected {
			continue
		}
		if c.tab.state != tabConnected || c.tab.term != c.term {
			return nil, errors.New(c.label + " has disconnected. Choose sessions again.")
		}
		targets = append(targets, c.term)
	}
	if len(targets) == 0 {
		return nil, errors.New("Choose a terminal session.")
	}
	return targets, nil
}

type broadcastInput struct {
	choosing, enabled bool
	choices, pending  []sessionChoice
	text, err         string
	field             ui.Handle
}

func (a *app) chooseBroadcast() {
	b := &a.broadcast
	b.pending = a.sessionChoices()
	if b.enabled {
		selected := map[*terminal.Terminal]bool{}
		for _, c := range b.choices {
			selected[c.term] = c.selected
		}
		for i := range b.pending {
			b.pending[i].selected = selected[b.pending[i].term]
		}
	}
	b.choosing = true
}

func (a *app) broadcastPicker(c *ui.Context) {
	b := &a.broadcast
	ui.Modal(c, &b.choosing, func() {
		ui.Column(c).Width(360).Gap(10).Children(func() {
			ui.Text(c, "Broadcast input").Bold()
			ui.Scroll(c).MaxHeight(240).Children(func() {
				ui.Column(c).Gap(4).Children(func() {
					for i := range b.pending {
						choice := &b.pending[i]
						ui.Checkbox(c.Key(choice.tab.id), &choice.selected, choice.label)
					}
				})
			})
			targets, err := chosenTerminals(b.pending)
			ui.Text(c, "Select at least two connected sessions.").FontSize(12)
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "Cancel").OnClick(func() { b.choosing = false; b.pending = nil })
				ui.PrimaryButton(c, "Start broadcast").Disabled(err != nil || len(targets) < 2).OnClick(func() {
					b.choices, b.pending = b.pending, nil
					b.err = ""
					b.choosing, b.enabled = false, true
					b.field.Focus(c)
				})
			})
		})
	})
}

func (a *app) broadcastBar(c *ui.Context) {
	b := &a.broadcast
	if !b.enabled {
		return
	}
	t := c.Theme()
	var labels []string
	for _, choice := range b.choices {
		if choice.selected {
			labels = append(labels, choice.label)
		}
	}
	send := func(suffix string) {
		targets, err := chosenTerminals(b.choices)
		if err != nil {
			b.err = err.Error()
			return
		}
		data := []byte(b.text + suffix)
		for _, term := range targets {
			term.Send(data)
		}
		b.text, b.err = "", ""
		b.field.Focus(c)
	}
	ui.Divider(c)
	ui.Column(c.Key("broadcast")).Gap(6).Padding(8, 14).Background(t.Surface).Children(func() {
		names := strings.Join(labels, ", ")
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			glyph(c, "antenna.radiowaves.left.and.right", iconBroadcast, 14, t.Accent)
			ui.Text(c, "Broadcast to "+names).FontSize(12).FontWeight(500).Grow(1).SingleLine().Tooltip(names)
			ui.Button(c, "Choose sessions…").OnClick(a.chooseBroadcast)
			ui.Button(c, "Stop broadcast").OnClick(func() { a.broadcast = broadcastInput{} })
		})
		if b.err != "" {
			ui.Text(c, b.err).FontSize(12).TextColor(t.Danger)
		}
		ui.Row(c).Gap(6).Children(func() {
			ui.TextInput(c, &b.text).Bind(&b.field).Label("Broadcast text").Placeholder("Type for selected sessions").Grow(1).OnSubmit(func() { send("\r") })
			ui.Button(c, "Send text").Disabled(b.text == "").OnClick(func() { send("") })
			ui.PrimaryButton(c, "Send line").OnClick(func() { send("\r") })
		})
	})
}
