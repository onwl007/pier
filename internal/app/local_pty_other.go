//go:build !darwin && !linux

package app

import "github.com/egoist/mygo/plugins/terminal"

func configureLocal(opts *terminal.Options, shell string, _ *sessionLog) error {
	if shell != "" {
		opts.Command = []string{shell}
	}
	return nil
}
