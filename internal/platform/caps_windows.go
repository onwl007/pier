//go:build windows

package platform

func currentCaps() Capabilities {
	return Capabilities{
		Name:            "windows",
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
