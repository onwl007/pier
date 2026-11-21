// Package touchid authenticates the local user with macOS LocalAuthentication.
package touchid

import "context"

// Authenticator prompts for a fresh Touch ID match.
//
//mygo:native
type Authenticator interface {
	Available() (bool, error)
	Authenticate(ctx context.Context) (bool, error)
}
