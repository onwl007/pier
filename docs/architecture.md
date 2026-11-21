# MyGoTerm Architecture

MyGoTerm uses a single Go module structured into three layers so core SSH/storage
logic stays 100% shared across macOS, Windows, Linux, iOS, and Android while
platform-specific code is strictly isolated by Go build tags and interfaces.

## Layer Map

```text
main.go                       # Entrypoint: platform.RegisterPlugins() + app.Run()
├── internal/store/           # [Core] Pure Go SQLite vault, credentials, encrypted backup & folder sync
├── internal/sshx/            # [Core] Pure Go SSH client, ProxyJump, HTTP/SOCKS5 proxy, port forwards, SFTP, TCP probe
├── internal/sshconfig/       # [Core] Pure Go ~/.ssh/config parser
├── internal/platform/        # [Platform Abstraction] Interfaces + OS-specific build-tagged implementations
│   ├── platform.go           # Capabilities, BiometricAuth, LocalShellProvider, Updater, Platform interfaces
│   ├── caps_darwin.go        # //go:build darwin && !ios
│   ├── caps_windows.go       # //go:build windows
│   ├── caps_linux.go         # //go:build linux && !android
│   ├── caps_mobile.go        # //go:build ios || android
│   ├── biometric_darwin.go   # //go:build darwin && !ios  -> internal/touchid (macOS LocalAuthentication)
│   ├── biometric_other.go    # //go:build !darwin || ios  -> stub ready for Windows Hello / Face ID / Android BiometricPrompt
│   ├── pty_unix.go           # //go:build (darwin && !ios) || (linux && !android) -> creack/pty + zsh integration
│   ├── pty_windows.go        # //go:build windows         -> MyGo native ConPTY shell
│   ├── pty_mobile.go         # //go:build ios || android  -> unavailable (never links creack/pty)
│   ├── updater_desktop.go    # //go:build !ios && !android -> GitHub Releases native updater plugin
│   └── updater_mobile.go     # //go:build ios || android  -> no-op (App Store / Google Play compliant)
├── internal/touchid/         # [Native Module] macOS Swift LocalAuthentication module (imported only by biometric_darwin.go)
├── internal/app/             # [Application & Native UI Shell]
│   ├── run_desktop.go        # //go:build !ios && !android -> single-instance lock + frameless vibrancy window
│   ├── run_mobile.go         # //go:build ios || android  -> mobile full-screen window lifecycle
│   ├── ui_responsive.go      # Compact/mobile breakpoints (<720px drawer/modal/single-pane SFTP) + extra-keys bar
│   └── ui_*.go               # Shared MyGo native UI views driven by platform.Capabilities & locales.Messages
└── locales/                  # [i18n] en.json + zh-Hans.json + generated catalog_gen.go
```

## Design Rules

1. **Capabilities over `runtime.GOOS`**: UI and business logic read `a.caps()`
   (`LocalShell`, `SSHConfigImport`, `AutoUpdater`, `FolderSync`, `TouchFirst`,
   `ModKey`, `Keychain`) rather than checking `runtime.GOOS` directly. This lets
   unit tests simulate macOS, Windows, Linux, iOS, and Android deterministically.
2. **Strict compile isolation**:
   - `github.com/creack/pty` is only compiled on desktop Unix (`(darwin && !ios) || (linux && !android)`).
   - `internal/touchid` (macOS Swift module) is only imported in `biometric_darwin.go` (`darwin && !ios`).
   - `mygo/plugins/updater` is only imported in `updater_desktop.go` (`!ios && !android`).
3. **Desktop-first, mobile-ready**: macOS remains the primary focus with full
   native vibrancy, Touch ID, local zsh shell integration, and keyboard shortcuts,
   while Windows, Linux, iOS, and Android plug into the same `Platform` contract
   without polluting shared UI code.
