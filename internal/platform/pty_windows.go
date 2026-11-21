//go:build windows

package platform

import "github.com/egoist/mygo/plugins/terminal"

type windowsLocalShell struct{}

func currentLocalShell() LocalShellProvider { return windowsLocalShell{} }

func (windowsLocalShell) Configure(opts *terminal.Options, shell string, _ ShellRecorder) error {
	if shell != "" {
		opts.Command = []string{shell}
	}
	return nil
}
