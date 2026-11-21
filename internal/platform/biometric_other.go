//go:build !darwin || ios

package platform

// Future implementations: Windows Hello (windows), Face ID / Touch ID (ios),
// and Android BiometricPrompt (android).
func newBiometricAuth() (BiometricAuth, error) {
	return nil, nil
}
