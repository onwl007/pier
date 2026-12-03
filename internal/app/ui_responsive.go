package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const compactWidth float32 = 720

func isCompact(c *ui.Context) bool {
	w, _ := c.Size()
	return w > 0 && w < compactWidth
}

func modalWidth(c *ui.Context, preferred float32) float32 {
	w, _ := c.Size()
	if w <= 0 {
		return preferred
	}
	return min(preferred, max(280, w-32))
}

func (a *app) showExtraKeys(c *ui.Context) bool {
	if a.extraKeysOverride != nil {
		return *a.extraKeysOverride
	}
	return a.caps().TouchFirst || isCompact(c)
}

func (a *app) toggleExtraKeys(c *ui.Context) {
	next := !a.showExtraKeys(c)
	a.extraKeysOverride = new(next)
}

func (a *app) sendExtraKey(c *ui.Context, tb *tab, data []byte) {
	if tb == nil || len(data) == 0 {
		return
	}
	payload := data
	if a.extraCtrl && len(data) == 1 && data[0] >= 'a' && data[0] <= 'z' {
		payload = []byte{data[0] - 'a' + 1}
		a.extraCtrl = false
	} else if a.extraCtrl && len(data) == 1 && data[0] >= 'A' && data[0] <= 'Z' {
		payload = []byte{data[0] - 'A' + 1}
		a.extraCtrl = false
	}
	if a.extraAlt {
		payload = append([]byte{0x1b}, payload...)
		a.extraAlt = false
	}
	if a.extraKeysSendFn != nil {
		a.extraKeysSendFn(tb, payload)
	} else if tb.term != nil {
		tb.term.Send(payload)
	}
	if tb.term != nil {
		tb.terminalField.Focus(c)
	}
}

type extraKeySpec struct {
	key   string
	label string
	seq   []byte
}

var (
	extraCtrlCombos = []extraKeySpec{
		{"ctrl-c", "^C", []byte{0x03}},
		{"ctrl-d", "^D", []byte{0x04}},
		{"ctrl-z", "^Z", []byte{0x1a}},
		{"ctrl-l", "^L", []byte{0x0c}},
		{"ctrl-a", "^A", []byte{0x01}},
		{"ctrl-e", "^E", []byte{0x05}},
		{"ctrl-r", "^R", []byte{0x12}},
	}
	extraNavKeys = []extraKeySpec{
		{"left", "←", []byte("\x1b[D")},
		{"down", "↓", []byte("\x1b[B")},
		{"up", "↑", []byte("\x1b[A")},
		{"right", "→", []byte("\x1b[C")},
		{"home", "Home", []byte("\x1b[H")},
		{"end", "End", []byte("\x1b[F")},
		{"pgup", "PgUp", []byte("\x1b[5~")},
		{"pgdn", "PgDn", []byte("\x1b[6~")},
	}
	extraSymbolKeys = []extraKeySpec{
		{"pipe", "|", []byte("|")},
		{"slash", "/", []byte("/")},
		{"dash", "-", []byte("-")},
		{"tilde", "~", []byte("~")},
		{"underscore", "_", []byte("_")},
	}
)

// terminalExtraKeysBar renders a compact, touch-friendly accessory row with
// ESC, Tab, sticky Ctrl/Alt modifiers, arrows, paging, and common shell symbols.
func (a *app) terminalExtraKeysBar(c *ui.Context, tb *tab) {
	t := c.Theme()
	p := palette(t)
	barDur := 200 * time.Millisecond
	if isCompact(c) {
		barDur = 320 * time.Millisecond
	}

	keyChip := func(key, label string, active bool, enterDelay time.Duration, onClick func()) {
		b := ui.ButtonBase(c.Key("xk-"+key)).Label("Key "+label).Height(28).MinWidth(32).Padding(0, 8).Radius(6).Center().Shrink(0)
		tr := ui.ElementTransition{
			Position:  true,
			Animation: new(ui.Animation{Duration: barDur, Delay: enterDelay, Ease: ui.EaseInOut}),
		}
		if enterDelay >= 0 {
			tr.Enter = &ui.Motion{Scale: 0.96, Opacity: 0.01}
			tr.Exit = &ui.Motion{Scale: 0.96, Opacity: 0}
			tr.ExitDelay = -1
			b.ZIndex(1)
		}
		b.Transition(tr)
		fg := t.Text
		switch {
		case active:
			b.Background(t.Accent)
			fg = t.AccentText
		case b.Hovered():
			b.Background(p.hover).Border(1, p.borderStrong)
		default:
			b.Background(p.elevated).Border(1, p.border)
		}
		animFg := b.AnimateColor("xkFg", fg, fadeNonMotionAnim)
		b.Children(func() {
			ui.Text(c, label).Font("monospace").FontSize(11.5).FontWeight(500).TextColor(animFg).SingleLine()
		})
		b.OnClick(onClick)
	}

	ui.Divider(c)
	ui.Row(c.Key("extraKeysBar")).Height(38).Padding(0, 8).AlignItems(ui.Center).Background(t.Surface).Transition(ui.ElementTransition{
		Animation: new(motionAnim(barDur)),
		Enter:     &ui.Motion{Y: 16, Opacity: 0.01},
		Exit:      &ui.Motion{Y: 16, Opacity: 0},
	}).Children(func() {
		ui.ScrollHorizontal(c.Key("extraKeysScroll")).Grow(1).Children(func() {
			ui.Row(c).Gap(5).Padding(4, 2).AlignItems(ui.Center).Children(func() {
				keyChip("esc", "ESC", false, -1, func() { a.sendExtraKey(c, tb, []byte{0x1b}) })
				keyChip("tab", "TAB", false, -1, func() { a.sendExtraKey(c, tb, []byte{'\t'}) })
				keyChip("ctrl", "Ctrl", a.extraCtrl, -1, func() { a.extraCtrl = !a.extraCtrl })
				keyChip("alt", "Alt", a.extraAlt, -1, func() { a.extraAlt = !a.extraAlt })

				if a.extraCtrl {
					ui.Box(c.Key("xk-ctrl-sep")).Size(1, 16).Background(p.border).Margin(0, 2)
					for idx, k := range extraCtrlCombos {
						keyChip(k.key, k.label, false, time.Duration(min(idx, 5))*20*time.Millisecond, func() {
							a.extraCtrl = false
							a.sendExtraKey(c, tb, k.seq)
						})
					}
				}

				ui.Box(c.Key("xk-nav-sep")).Size(1, 16).Background(p.border).Margin(0, 2)
				for _, k := range extraNavKeys {
					keyChip(k.key, k.label, false, -1, func() { a.sendExtraKey(c, tb, k.seq) })
				}

				ui.Box(c.Key("xk-sym-sep")).Size(1, 16).Background(p.border).Margin(0, 2)
				for _, k := range extraSymbolKeys {
					keyChip(k.key, k.label, false, -1, func() { a.sendExtraKey(c, tb, k.seq) })
				}
			})
		})
	})
}
