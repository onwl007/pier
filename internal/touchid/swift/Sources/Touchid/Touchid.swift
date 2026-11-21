import LocalAuthentication

func makeAuthenticator() -> any Authenticator { TouchIDAuthenticator() }

final class TouchIDAuthenticator: Authenticator {
    func available() throws -> Bool {
        let context = LAContext()
        return context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil)
            && context.biometryType == .touchID
    }

    func authenticate() async throws -> Bool {
        let context = LAContext()
        context.localizedFallbackTitle = ""
        guard context.canEvaluatePolicy(.deviceOwnerAuthenticationWithBiometrics, error: nil),
              context.biometryType == .touchID else { return false }
        return try await context.evaluatePolicy(.deviceOwnerAuthenticationWithBiometrics,
                                                localizedReason: "Unlock MyGoTerm")
    }
}
