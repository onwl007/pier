//go:build !ios && !android

package platform

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	nativeupdater "github.com/egoist/mygo/plugins/updater/native"
)

// RegisterPlugins wires platform-specific MyGo plugins at startup.
// Desktop builds register the native updater; mobile builds leave it out
// for App Store and Google Play compliance.
func RegisterPlugins() {
	mygo.Use(nativeupdater.Plugin)
}

type desktopUpdater struct{}

func currentUpdater() Updater { return desktopUpdater{} }

func (desktopUpdater) CheckForUpdates() { updater.CheckForUpdates() }
