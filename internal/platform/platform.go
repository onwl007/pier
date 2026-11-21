// Package platform isolates OS-specific capabilities and native integrations
// (macOS, Windows, Linux, iOS, and Android) behind explicit Go interfaces and
// build-tagged implementations so core and UI code remain portable and testable.
package platform

import (
	"context"

	"github.com/egoist/mygo/plugins/terminal"
)

// KeychainKind identifies the system credential store for localized copy.
type KeychainKind int

const (
	KeychainSystem KeychainKind = iota
	KeychainMacOS
)

// Capabilities describes what the active runtime platform supports.
// UI and application logic should consult Capabilities rather than checking runtime.GOOS.
type Capabilities struct {
	Name            string       // "macos", "windows", "linux", "ios", "android"
	LocalShell      bool         // local PTY / shell tabs supported
	SSHConfigImport bool         // ~/.ssh/config import supported
	AutoUpdater     bool         // in-app binary update checks permitted
	FolderSync      bool         // filesystem shared-folder sync supported
	DesktopWindow   bool         // frameless multi-pane desktop window chrome
	TouchFirst      bool         // touch-first interaction defaults (e.g. extra keys bar)
	ModKey          string       // primary shortcut prefix ("⌘", "Ctrl+", or "" on mobile)
	Keychain        KeychainKind // credential store display name
}

// BiometricAuth authenticates the local user with OS biometrics
// (Touch ID on macOS, Face ID / Touch ID on iOS, BiometricPrompt on Android, Windows Hello).
type BiometricAuth interface {
	Available() (bool, error)
	Authenticate(ctx context.Context) (bool, error)
}

// ShellRecorder receives raw PTY output and resize events for session logging.
type ShellRecorder interface {
	Output(p []byte)
	Resize(cols, rows int)
}

// LocalShellProvider configures a local terminal session on platforms that support it.
type LocalShellProvider interface {
	Configure(opts *terminal.Options, shell string, rec ShellRecorder) error
}

// Updater checks for application updates where in-app updates are permitted.
type Updater interface {
	CheckForUpdates()
}

// Platform aggregates OS capabilities and providers for the active target.
// Production code calls Current(); tests can inject custom implementations
// to exercise macOS, Windows, Linux, iOS, and Android behaviors on one host.
type Platform interface {
	Caps() Capabilities
	Biometric() (BiometricAuth, error)
	LocalShell() LocalShellProvider
	Updater() Updater
}

type currentPlatform struct{}

func (currentPlatform) Caps() Capabilities                 { return currentCaps() }
func (currentPlatform) Biometric() (BiometricAuth, error)  { return newBiometricAuth() }
func (currentPlatform) LocalShell() LocalShellProvider     { return currentLocalShell() }
func (currentPlatform) Updater() Updater                   { return currentUpdater() }

// Current returns the Platform implementation compiled for the current OS target.
func Current() Platform { return currentPlatform{} }
