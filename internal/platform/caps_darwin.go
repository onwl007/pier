//go:build darwin && !ios

package platform

func currentCaps() Capabilities {
	return Capabilities{
		Name:            "macos",
		LocalShell:      true,
		SSHConfigImport: true,
		AutoUpdater:     true,
		FolderSync:      true,
		DesktopWindow:   true,
		TouchFirst:      false,
		ModKey:          "⌘",
		Keychain:        KeychainMacOS,
	}
}
