import Foundation

protocol VaultKeyWrapping {
    func hasWrap() -> Bool
    func wrapKey(_ vaultKey: Data) throws
    func unwrap(prompt: String) throws -> Data
    func clear()
}

enum BiometricSealOutcome: Equatable {
    case sealed
    case notAttempted
    case failed(String)
}

enum UnlockPrimaryMethod: Equatable {
    case biometric
    case password
    case recovery
}

enum UnlockMethod: Equatable {
    case fingerprint
    case password
    case recovery
}

enum OnboardingSource: Equatable {
    case create
    case recoveryUnlock
}

enum PostAuthDestination: Equatable {
    case mainVault
    case securityOnboarding
}

struct UnlockScreenPlan: Equatable {
    let primaryMethod: UnlockPrimaryMethod
    let showBiometricPrimary: Bool
    let biometricUnavailableHint: String
    let showPasswordOption: Bool
    let passwordIsPrimary: Bool
    let expandRecoveryByDefault: Bool
    let recoveryIsPrimary: Bool
}

struct PostAuthDecision: Equatable {
    let destination: PostAuthDestination
    let onboardingSource: OnboardingSource?
    let shouldAutoPromptBiometricSeal: Bool
    let biometricSealError: String
}

/// Pure state-transition and validation rules for iOS vault setup, unlock, and biometric sealing.
/// Mirrors Android VaultAuthFlow so both platforms keep identical security and UX behavior.
enum VaultAuthFlow {
    static let minPasswordLength = 6

    static func resolveUnlockScreen(
        canFingerprint: Bool,
        hasPassword: Bool,
        biometryName: String
    ) -> UnlockScreenPlan {
        if canFingerprint {
            return UnlockScreenPlan(
                primaryMethod: .biometric,
                showBiometricPrimary: true,
                biometricUnavailableHint: "",
                showPasswordOption: hasPassword,
                passwordIsPrimary: false,
                expandRecoveryByDefault: false,
                recoveryIsPrimary: false
            )
        }
        if hasPassword {
            return UnlockScreenPlan(
                primaryMethod: .password,
                showBiometricPrimary: false,
                biometricUnavailableHint: "尚未启用 \(biometryName) 封存，使用密码或恢复码登录后可自动启用",
                showPasswordOption: true,
                passwordIsPrimary: true,
                expandRecoveryByDefault: false,
                recoveryIsPrimary: false
            )
        }
        return UnlockScreenPlan(
            primaryMethod: .recovery,
            showBiometricPrimary: false,
            biometricUnavailableHint: "尚未启用 \(biometryName) 封存，使用恢复码登录后可自动启用",
            showPasswordOption: false,
            passwordIsPrimary: false,
            expandRecoveryByDefault: true,
            recoveryIsPrimary: true
        )
    }

    static func decideAfterCreate(
        sealOutcome: BiometricSealOutcome,
        authSucceeded: Bool,
        biometryName: String,
        unavailableReason: String = ""
    ) -> PostAuthDecision {
        let sealError: String
        switch sealOutcome {
        case .sealed:
            sealError = ""
        case .notAttempted:
            if !unavailableReason.isEmpty {
                sealError = unavailableReason
            } else if authSucceeded {
                sealError = "尚未完成 \(biometryName) 封存，请点击「立即启用 \(biometryName) 封存」"
            } else {
                sealError = "当前设备未开启或未录入 \(biometryName)，暂未启用生物识别封存"
            }
        case .failed(let detail):
            sealError = formatBiometricSealError(detail, biometryName: biometryName)
        }
        return PostAuthDecision(
            destination: .securityOnboarding,
            onboardingSource: .create,
            shouldAutoPromptBiometricSeal: false,
            biometricSealError: sealError
        )
    }

    static func decideAfterUnlock(
        via: UnlockMethod,
        canFingerprint: Bool,
        hasPassword: Bool,
        hasPending: Bool
    ) -> PostAuthDecision {
        let needAutoSeal = via != .fingerprint && !canFingerprint
        let needOnboarding = via == .recovery && !hasPassword && !hasPending
        return PostAuthDecision(
            destination: needOnboarding ? .securityOnboarding : .mainVault,
            onboardingSource: needOnboarding ? .recoveryUnlock : nil,
            shouldAutoPromptBiometricSeal: needAutoSeal,
            biometricSealError: ""
        )
    }

    static func validatePassword(_ password: String, confirm: String) -> String? {
        if password.isEmpty { return "请输入解锁密码" }
        if password.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return "解锁密码不能全是空格"
        }
        if password.count < minPasswordLength {
            return "解锁密码至少 \(minPasswordLength) 位"
        }
        if password != confirm { return "两次输入的密码不一致" }
        return nil
    }

    static func formatBiometricSealError(_ detail: String, biometryName: String) -> String {
        let trimmed = detail.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            return "\(biometryName) 封存失败，请点击「立即启用 \(biometryName) 封存」重试"
        }
        return "\(biometryName) 封存失败（\(trimmed)），请点击「立即启用 \(biometryName) 封存」重试"
    }

    static func formatBiometricCancelMessage(_ reason: String, biometryName: String) -> String {
        let trimmed = reason.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            return "尚未完成 \(biometryName) 封存（已取消），可随时点击「立即启用 \(biometryName) 封存」"
        }
        return "尚未完成 \(biometryName) 封存（\(trimmed)），可随时点击「立即启用 \(biometryName) 封存」"
    }

    static func shouldShowBiometricSealBanner(
        isUnlocked: Bool,
        isOnboarding: Bool,
        canFingerprint: Bool,
        uiTesting: Bool
    ) -> Bool {
        isUnlocked && !isOnboarding && !canFingerprint && !uiTesting
    }
}
