//go:build darwin && !ios

package platform

import "pier/internal/touchid"

func newBiometricAuth() (BiometricAuth, error) {
	return touchid.NewAuthenticator()
}
