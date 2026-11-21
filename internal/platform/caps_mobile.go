//go:build ios || android

package platform

import "runtime"

func currentCaps() Capabilities {
	return Capabilities{
		Name:            runtime.GOOS,
		LocalShell:      false,
		SSHConfigImport: false,
		AutoUpdater:     false,
		FolderSync:      false,
		DesktopWindow:   false,
		TouchFirst:      true,
		ModKey:          "",
		Keychain:        KeychainSystem,
	}
}
