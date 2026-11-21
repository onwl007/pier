package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
)

// The public key is delivered on stdin. Remote command text is fixed.
// An existing entry with options also counts as installed, preserving
// any restrictions the administrator attached to that key.
const installPublicKey = `set -eu
umask 077
cd "${HOME:?}"
IFS=' ' read -r kind blob
mkdir -p .ssh
file=.ssh/authorized_keys
touch "$file"
installed=$(awk -v kind="$kind" -v blob="$blob" '
 /^[[:space:]]*#/ {next}
 {for (i=1;i<NF;i++) if ($i==kind && $(i+1)==blob) found=1}
 END {print found+0}' "$file")
[ "$installed" = 0 ] || exit 0
printf '\n%s %s\n' "$kind" "$blob" >> "$file"`

func (s *Session) Account() string { return s.client.User() }

func (s *Session) InstallPublicKey(ctx context.Context, public string) error {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(public))
	if err != nil {
		return err
	}
	if len(options) > 0 || len(bytes.TrimSpace(rest)) > 0 {
		return errors.New("choose a single public key")
	}
	channel, err := s.client.NewSession()
	if err != nil {
		return err
	}
	defer channel.Close()
	stop := context.AfterFunc(ctx, func() { channel.Close() })
	defer stop()
	channel.Stdin = bytes.NewReader(ssh.MarshalAuthorizedKey(key))
	if err := channel.Run(installPublicKey); err != nil {
		return fmt.Errorf("install public key: %w", err)
	}
	return nil
}
