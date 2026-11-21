//go:build darwin && !ios

package platform

import "mygoterm/internal/touchid"

func newBiometricAuth() (BiometricAuth, error) {
	return touchid.NewAuthenticator()
}
