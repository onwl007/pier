//go:build ios || android

package platform

// RegisterPlugins registers mobile-safe MyGo plugins at startup.
// In-app binary self-updaters are intentionally omitted on iOS and Android.
func RegisterPlugins() {}

func currentUpdater() Updater { return nil }
