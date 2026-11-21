package app

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/platform"
	"mygoterm/locales"
)

func (a *app) msg(c *ui.Context) locales.Messages {
	if c != nil {
		return locales.In(c.Locale())
	}
	return locales.In(a.locale)
}

func (a *app) currentLocale() string {
	if a.getLocaleFn != nil {
		return a.getLocaleFn()
	}
	if a.win == nil {
		return a.locale
	}
	return mygo.App.ChosenLocale()
}

func (a *app) applyLocale(tag string) {
	if a.setLocaleFn != nil {
		a.setLocaleFn(tag)
		return
	}
	if a.win != nil {
		mygo.App.SetLocale(tag)
	}
}

func (a *app) keychainName(m locales.Messages) string {
	if a.caps().Keychain == platform.KeychainMacOS {
		return m.CommonKeychainMacOS()
	}
	return m.CommonKeychainSystem()
}

// Language dropdown helpers: canonical tags "", "en", "zh-Hans".
var languageTags = []string{"", "en", "zh-Hans"}

func languageOptions(m locales.Messages) []string {
	return []string{m.SettingsFollowSystem(), "English", "简体中文"}
}

func languageLabel(m locales.Messages, tag string) string {
	switch tag {
	case "en":
		return "English"
	case "zh-Hans":
		return "简体中文"
	default:
		return m.SettingsFollowSystem()
	}
}

func languageTagFromLabel(m locales.Messages, label string) string {
	switch label {
	case "English":
		return "en"
	case "简体中文":
		return "zh-Hans"
	default:
		return ""
	}
}

// Marker color display helpers: canonical values in SQLite remain English ("", "Red", ...).
var colorCanonicals = []string{"None", "Red", "Orange", "Green", "Blue", "Purple"}

func colorLabels(m locales.Messages) []string {
	return []string{m.ColorNone(), m.ColorRed(), m.ColorOrange(), m.ColorGreen(), m.ColorBlue(), m.ColorPurple()}
}

func colorLabel(m locales.Messages, canonical string) string {
	switch canonical {
	case "Red":
		return m.ColorRed()
	case "Orange":
		return m.ColorOrange()
	case "Green":
		return m.ColorGreen()
	case "Blue":
		return m.ColorBlue()
	case "Purple":
		return m.ColorPurple()
	default:
		return m.ColorNone()
	}
}

func colorFromLabel(m locales.Messages, label string) string {
	for _, canon := range colorCanonicals {
		if label == canon || label == colorLabel(m, canon) {
			return canon
		}
	}
	return "None"
}

// Terminal cursor display helpers: canonical values remain "Block", "Bar", "Underline".
var cursorCanonicals = []string{"Block", "Bar", "Underline"}

func cursorLabels(m locales.Messages) []string {
	return []string{m.CursorBlock(), m.CursorBar(), m.CursorUnderline()}
}

func cursorLabel(m locales.Messages, canonical string) string {
	switch canonical {
	case "Bar":
		return m.CursorBar()
	case "Underline":
		return m.CursorUnderline()
	default:
		return m.CursorBlock()
	}
}

func cursorFromLabel(m locales.Messages, label string) string {
	for _, canon := range cursorCanonicals {
		if label == canon || label == cursorLabel(m, canon) {
			return canon
		}
	}
	return "Block"
}

// Forward direction display helpers: canonical values remain "Local", "Remote", "Dynamic".
var directionCanonicals = []string{"Local", "Remote", "Dynamic"}

func directionLabels(m locales.Messages) []string {
	return []string{m.FwdDirLocal(), m.FwdDirRemote(), m.FwdDirDynamic()}
}

func directionLabel(m locales.Messages, canonical string) string {
	switch canonical {
	case "Remote":
		return m.FwdDirRemote()
	case "Dynamic":
		return m.FwdDirDynamic()
	default:
		return m.FwdDirLocal()
	}
}

func directionFromLabel(m locales.Messages, label string) string {
	for _, canon := range directionCanonicals {
		if label == canon || label == directionLabel(m, canon) {
			return canon
		}
	}
	return "Local"
}
