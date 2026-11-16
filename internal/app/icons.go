package app

import "github.com/egoist/mygo/ui"

// Icons in the style of Lucide: 24×24, stroked with currentColor.
func icon(paths string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + paths + `</svg>`))
}

var (
	iconServer   = icon(`<rect x="2" y="3" width="20" height="8" rx="2"/><rect x="2" y="13" width="20" height="8" rx="2"/><path d="M6 7h.01M6 17h.01"/>`)
	iconPlus     = icon(`<path d="M12 5v14M5 12h14"/>`)
	iconClose    = icon(`<path d="M18 6 6 18M6 6l12 12"/>`)
	iconTerminal = icon(`<path d="m4 17 6-6-6-6M12 19h8"/>`)
	iconHome     = icon(`<path d="M3 10.5 12 3l9 7.5V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z"/>`)
	iconImport   = icon(`<path d="M12 3v12M7 10l5 5 5-5M5 21h14"/>`)
)
