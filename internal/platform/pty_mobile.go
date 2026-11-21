//go:build ios || android

package platform

import (
	"errors"

	"github.com/egoist/mygo/plugins/terminal"
)

type mobileLocalShell struct{}

func currentLocalShell() LocalShellProvider { return mobileLocalShell{} }

func (mobileLocalShell) Configure(_ *terminal.Options, _ string, _ ShellRecorder) error {
	return errors.New("local shell is not available on mobile platforms")
}
