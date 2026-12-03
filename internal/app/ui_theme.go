package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Continuity animation parameters shared across desktop and compact/mobile shells.
var (
	continuityEase    = ui.CubicBezier(0.32, 0.72, 0, 1)
	fadeNonMotionAnim = ui.Animation{Duration: 150 * time.Millisecond, Ease: ui.EaseInOut, NonMotion: true}
)

// capsuleDuration returns the active-indicator capsule duration:
// 420ms on compact/mobile, 280ms on desktop pointer, and 190ms on desktop keyboard.
func capsuleDuration(c *ui.Context, keyboard bool) time.Duration {
	if isCompact(c) {
		return 420 * time.Millisecond
	}
	if keyboard {
		return 190 * time.Millisecond
	}
	return 280 * time.Millisecond
}

func motionAnim(dur time.Duration) ui.Animation {
	return ui.Animation{Duration: dur, Ease: continuityEase}
}

// capsuleEdgeAnims produces staggered leading/trailing edge animations so the
// capsule stretches while traveling in dir (-1 left, +1 right) and settles cleanly.
func capsuleEdgeAnims(dur time.Duration, dir int) (lead, trail ui.Animation) {
	leadDur := time.Duration(float64(dur) * 0.72)
	trailDelay := time.Duration(float64(dur) * 0.14)
	trailDur := max(time.Millisecond, dur-trailDelay)
	lead = ui.Animation{Duration: leadDur, Ease: continuityEase}
	trail = ui.Animation{Duration: trailDur, Delay: trailDelay, Ease: continuityEase}
	if dir < 0 {
		return lead, trail
	}
	return trail, lead
}

// modalSheetTransition gives modal form/tool panels a smooth, opaque scale-in
// entrance while keeping click hitboxes aligned with their resting geometry.
func modalSheetTransition(c *ui.Context) ui.ElementTransition {
	dur := 240 * time.Millisecond
	if isCompact(c) {
		dur = 380 * time.Millisecond
	}
	return ui.ElementTransition{
		Colors:    true,
		Animation: new(motionAnim(dur)),
		Enter:     &ui.Motion{Scale: 0.96, Opacity: 0.01},
	}
}

// formSectionTransition smoothly fades conditional form fields when segmented
// controls switch modes without collapsing input hitboxes.
func formSectionTransition(c *ui.Context) ui.ElementTransition {
	dur := 200 * time.Millisecond
	if isCompact(c) {
		dur = 300 * time.Millisecond
	}
	return ui.ElementTransition{
		Colors:    true,
		Animation: new(motionAnim(dur)),
		Enter:     &ui.Motion{Scale: 0.98, Opacity: 0.01},
	}
}

// uiPalette extends ui.Theme with subtle Apple / Win11 / GNOME surface tiers.
type uiPalette struct {
	canvas       ui.Color
	sidebarSolid ui.Color
	elevated     ui.Color
	hover        ui.Color
	active       ui.Color
	border       ui.Color
	borderStrong ui.Color
	accentSoft   ui.Color
	tertiary     ui.Color
}

var (
	mygoLightTheme = newAppTheme(false)
	mygoDarkTheme  = newAppTheme(true)
)

func newAppTheme(dark bool) *ui.Theme {
	if dark {
		t := ui.DarkTheme()
		t.Background = ui.Hex("#1C1C1E")
		t.Surface = ui.Hex("#26262B")
		t.SurfaceHover = ui.Hex("#303036")
		t.SurfacePressed = ui.Hex("#3A3A42")
		t.Border = ui.RGBA(255, 255, 255, 0.11)
		t.Text = ui.Hex("#F5F5F7")
		t.TextMuted = ui.Hex("#9A9AA2")
		t.Accent = ui.Hex("#0A84FF")
		t.AccentHover = ui.Hex("#389BFF")
		t.AccentPressed = ui.Hex("#0071E3")
		t.AccentText = ui.Hex("#FFFFFF")
		t.Danger = ui.Hex("#FF453A")
		t.Warning = ui.Hex("#FF9F0A")
		t.Success = ui.Hex("#30D158")
		t.Selection = ui.RGBA(10, 132, 255, 0.34)
		t.Focus = ui.RGBA(10, 132, 255, 0.58)
		t.Scrollbar = ui.RGBA(255, 255, 255, 0.28)
		t.Radius = 6
		t.Spacing = 4
		return t
	}
	t := ui.LightTheme()
	t.Background = ui.Hex("#FFFFFF")
	t.Surface = ui.Hex("#F2F2F7")
	t.SurfaceHover = ui.Hex("#E7E7EE")
	t.SurfacePressed = ui.Hex("#DCDCE4")
	t.Border = ui.RGBA(0, 0, 0, 0.095)
	t.Text = ui.Hex("#1D1D1F")
	t.TextMuted = ui.Hex("#6E6E73")
	t.Accent = ui.Hex("#007AFF")
	t.AccentHover = ui.Hex("#0066D6")
	t.AccentPressed = ui.Hex("#0055B3")
	t.AccentText = ui.Hex("#FFFFFF")
	t.Danger = ui.Hex("#FF3B30")
	t.Warning = ui.Hex("#D97706")
	t.Success = ui.Hex("#28A745")
	t.Selection = ui.RGBA(0, 122, 255, 0.22)
	t.Focus = ui.RGBA(0, 122, 255, 0.48)
	t.Scrollbar = ui.RGBA(0, 0, 0, 0.24)
	t.Radius = 6
	t.Spacing = 4
	return t
}

func appTheme(dark bool) *ui.Theme {
	if dark {
		return mygoDarkTheme
	}
	return mygoLightTheme
}

func palette(t *ui.Theme) uiPalette {
	if t.Dark {
		return uiPalette{
			canvas:       ui.Hex("#161618"),
			sidebarSolid: ui.Hex("#212125"),
			elevated:     ui.Hex("#222226"),
			hover:        ui.RGBA(255, 255, 255, 0.065),
			active:       ui.RGBA(255, 255, 255, 0.11),
			border:       ui.RGBA(255, 255, 255, 0.09),
			borderStrong: ui.RGBA(255, 255, 255, 0.16),
			accentSoft:   ui.RGBA(10, 132, 255, 0.17),
			tertiary:     ui.Hex("#6E6E77"),
		}
	}
	return uiPalette{
		canvas:       ui.Hex("#F8F8FA"),
		sidebarSolid: ui.Hex("#F2F2F6"),
		elevated:     ui.Hex("#FFFFFF"),
		hover:        ui.RGBA(0, 0, 0, 0.045),
		active:       ui.RGBA(0, 0, 0, 0.08),
		border:       ui.RGBA(0, 0, 0, 0.085),
		borderStrong: ui.RGBA(0, 0, 0, 0.14),
		accentSoft:   ui.RGBA(0, 122, 255, 0.11),
		tertiary:     ui.Hex("#8E8E93"),
	}
}

func dot(c *ui.Context, size float32, color ui.Color) ui.Element {
	return ui.Box(c).Size(size, size).Radius(size / 2).Background(color).Shrink(0)
}

func pill(c *ui.Context, text string, bg, fg ui.Color) ui.Element {
	return ui.Row(c).Padding(2, 6).Radius(5).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, text).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
	})
}

func monoPill(c *ui.Context, text string, bg, fg ui.Color) ui.Element {
	return ui.Row(c).Padding(2, 6).Radius(5).Background(bg).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, text).Font("monospace").FontSize(11).TextColor(fg).SingleLine()
	})
}

func sectionCaption(c *ui.Context, text string) ui.Element {
	p := palette(c.Theme())
	return ui.Text(c, text).FontSize(11).FontWeight(600).TextColor(p.tertiary).SingleLine()
}

// ghostIconButton builds a borderless macOS / Win11 toolbar icon button.
func ghostIconButton(c *ui.Context, key any, label, tip, sfName string, fallback *ui.SVG, active bool, tint ui.Color, onClick func()) ui.Element {
	t := c.Theme()
	p := palette(t)
	b := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(tip).Size(28, 28).Center().Radius(6).Shrink(0)
	if active {
		b.Background(p.accentSoft)
		if tint == ui.Transparent {
			tint = t.Accent
		}
	} else if b.Hovered() {
		b.Background(p.hover)
	}
	if tint == ui.Transparent {
		tint = t.TextMuted
	}
	b.Children(func() {
		glyph(c, sfName, fallback, 14, tint)
	})
	if onClick != nil {
		b.OnClick(onClick)
	}
	return b
}

// toolbarChip builds a borderless icon + text action for the top tab bar.
func toolbarChip(c *ui.Context, key any, label, caption, tip, sfName string, fallback *ui.SVG, active bool, tint ui.Color, onClick func()) ui.Element {
	t := c.Theme()
	p := palette(t)
	b := ui.ButtonBase(c.Key(key)).Label(label).Tooltip(tip).Height(28).Padding(0, 8).Gap(5).Radius(6).AlignItems(ui.Center).Shrink(0)
	if active {
		b.Background(p.accentSoft)
		if tint == ui.Transparent {
			tint = t.Accent
		}
	} else if b.Hovered() {
		b.Background(p.hover)
	}
	if tint == ui.Transparent {
		tint = t.TextMuted
	}
	b.Children(func() {
		glyph(c, sfName, fallback, 13, tint)
		if caption != "" {
			ui.Text(c, caption).FontSize(12).FontWeight(500).TextColor(tint).SingleLine()
		}
	})
	if onClick != nil {
		b.OnClick(onClick)
	}
	return b
}

// insetCard builds an Apple System Settings grouped inset card section.
func insetCard(c *ui.Context, heading string, fn func()) {
	t := c.Theme()
	p := palette(t)
	ui.Column(c).Gap(6).Children(func() {
		if heading != "" {
			sectionCaption(c, heading).Padding(0, 4)
		}
		ui.Column(c).Padding(12).Gap(10).Radius(8).Background(p.elevated).Border(1, p.border).Children(fn)
	})
}

// sheetHeader renders a crisp modal sheet title and optional subtitle.
func sheetHeader(c *ui.Context, title, subtitle string) {
	t := c.Theme()
	ui.Column(c).Gap(2).Children(func() {
		ui.Text(c, title).FontSize(16).FontWeight(600)
		if subtitle != "" {
			ui.Text(c, subtitle).FontSize(12).TextColor(t.TextMuted)
		}
	})
}
