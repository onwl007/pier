package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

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
	return installPublicKeyOnClient(ctx, s.client, public)
}

// InstallPublicKeyToTarget dials t (including any jump hosts), installs public
// into ~/.ssh/authorized_keys on the remote account, and closes the connection.
func InstallPublicKeyToTarget(ctx context.Context, t Target, public string) (account string, err error) {
	if _, err := parseSinglePublicKey(public); err != nil {
		return "", err
	}
	client, jumps, err := dialChain(ctx, t)
	if err != nil {
		return "", err
	}
	defer func() {
		client.Close()
		for _, j := range slices.Backward(jumps) {
			j.Close()
		}
	}()
	if err := installPublicKeyOnClient(ctx, client, public); err != nil {
		return "", err
	}
	return client.User(), nil
}

func parseSinglePublicKey(public string) (ssh.PublicKey, error) {
	key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(public))
	if err != nil {
		return nil, err
	}
	if len(options) > 0 || len(bytes.TrimSpace(rest)) > 0 {
		return nil, errors.New("choose a single public key")
	}
	return key, nil
}

func installPublicKeyOnClient(ctx context.Context, client *ssh.Client, public string) error {
	key, err := parseSinglePublicKey(public)
	if err != nil {
		return err
	}
	channel, err := client.NewSession()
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
