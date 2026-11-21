//go:build linux && !android

package platform

func currentCaps() Capabilities {
	return Capabilities{
		Name:            "linux",
		LocalShell:      true,
		SSHConfigImport: true,
		AutoUpdater:     true,
		FolderSync:      true,
		DesktopWindow:   true,
		TouchFirst:      false,
		ModKey:          "Ctrl+",
		Keychain:        KeychainSystem,
	}
}
