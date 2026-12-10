package io.github.cyancity.easyunlocker.data

sealed class BiometricSealOutcome {
    data object Sealed : BiometricSealOutcome()
    data object NotAttempted : BiometricSealOutcome()
    data class Failed(val error: Throwable) : BiometricSealOutcome()
}

enum class UnlockPrimaryMethod {
    BIOMETRIC,
    PASSWORD,
    RECOVERY,
}

enum class UnlockMethod {
    FINGERPRINT,
    PASSWORD,
    RECOVERY,
}

enum class OnboardingSource {
    CREATE,
    IMPORT,
    RECOVERY_UNLOCK,
}

enum class PostAuthDestination {
    MAIN_VAULT,
    SECURITY_ONBOARDING,
}

data class UnlockScreenPlan(
    val primaryMethod: UnlockPrimaryMethod,
    val showFingerprintPrimary: Boolean,
    val fingerprintUnavailableHint: String,
    val showPasswordSection: Boolean,
    val passwordIsPrimary: Boolean,
    val expandRecoveryByDefault: Boolean,
    val recoveryIsPrimary: Boolean,
)

data class PostAuthDecision(
    val destination: PostAuthDestination,
    val onboardingSource: OnboardingSource? = null,
    val shouldAutoPromptBiometricSeal: Boolean = false,
    val biometricSealError: String = "",
)

/**
 * Pure state-transition and validation rules for vault setup, unlock, and biometric sealing.
 *
 * Keeps security decisions (3-state unlock entry, post-create/import/unlock onboarding,
 * explicit biometric seal error surfacing, and password checks) testable without Android UI.
 */
object VaultAuthFlow {
    const val MIN_PASSWORD_LENGTH = 6

    fun resolveUnlockScreen(canFingerprint: Boolean, hasPassword: Boolean): UnlockScreenPlan = when {
        canFingerprint -> UnlockScreenPlan(
            primaryMethod = UnlockPrimaryMethod.BIOMETRIC,
            showFingerprintPrimary = true,
            fingerprintUnavailableHint = "",
            showPasswordSection = hasPassword,
            passwordIsPrimary = false,
            expandRecoveryByDefault = false,
            recoveryIsPrimary = false,
        )
        hasPassword -> UnlockScreenPlan(
            primaryMethod = UnlockPrimaryMethod.PASSWORD,
            showFingerprintPrimary = false,
            fingerprintUnavailableHint = "尚未启用指纹封存，使用密码或恢复码登录后可自动启用",
            showPasswordSection = true,
            passwordIsPrimary = true,
            expandRecoveryByDefault = false,
            recoveryIsPrimary = false,
        )
        else -> UnlockScreenPlan(
            primaryMethod = UnlockPrimaryMethod.RECOVERY,
            showFingerprintPrimary = false,
            fingerprintUnavailableHint = "尚未启用指纹封存，使用恢复码登录后可自动启用",
            showPasswordSection = false,
            passwordIsPrimary = false,
            expandRecoveryByDefault = true,
            recoveryIsPrimary = true,
        )
    }

    fun decideAfterCreate(
        sealOutcome: BiometricSealOutcome,
        authSucceeded: Boolean,
        unavailableReason: String = "",
    ): PostAuthDecision {
        val sealError = when (sealOutcome) {
            BiometricSealOutcome.Sealed -> ""
            BiometricSealOutcome.NotAttempted -> unavailableReason.ifBlank {
                if (authSucceeded) "尚未完成指纹封存，请点击「立即启用指纹封存」"
                else "当前设备未录入指纹或未开启锁屏，暂未启用指纹封存"
            }
            is BiometricSealOutcome.Failed -> formatBiometricSealError(sealOutcome.error)
        }
        return PostAuthDecision(
            destination = PostAuthDestination.SECURITY_ONBOARDING,
            onboardingSource = OnboardingSource.CREATE,
            shouldAutoPromptBiometricSeal = false,
            biometricSealError = sealError,
        )
    }

    fun decideAfterImport(
        canFingerprint: Boolean,
        hasPassword: Boolean,
    ): PostAuthDecision {
        val needOnboarding = !hasPassword
        return PostAuthDecision(
            destination = if (needOnboarding) PostAuthDestination.SECURITY_ONBOARDING else PostAuthDestination.MAIN_VAULT,
            onboardingSource = if (needOnboarding) OnboardingSource.IMPORT else null,
            shouldAutoPromptBiometricSeal = !canFingerprint,
            biometricSealError = "",
        )
    }

    fun decideAfterUnlock(
        via: UnlockMethod,
        canFingerprint: Boolean,
        hasPassword: Boolean,
        hasPendingOrNotification: Boolean,
    ): PostAuthDecision {
        val needAutoSeal = via != UnlockMethod.FINGERPRINT && !canFingerprint
        val needOnboarding = via == UnlockMethod.RECOVERY && !hasPassword && !hasPendingOrNotification
        return PostAuthDecision(
            destination = if (needOnboarding) PostAuthDestination.SECURITY_ONBOARDING else PostAuthDestination.MAIN_VAULT,
            onboardingSource = if (needOnboarding) OnboardingSource.RECOVERY_UNLOCK else null,
            shouldAutoPromptBiometricSeal = needAutoSeal,
            biometricSealError = "",
        )
    }

    fun validatePassword(password: String, confirm: String): String? {
        if (password.isEmpty()) return "请输入解锁密码"
        if (password.isBlank()) return "解锁密码不能全是空格"
        if (password.length < MIN_PASSWORD_LENGTH) return "解锁密码至少 $MIN_PASSWORD_LENGTH 位"
        if (password != confirm) return "两次输入的密码不一致"
        return null
    }

    fun formatBiometricSealError(error: Throwable): String {
        val name = error.javaClass.simpleName
        val msg = error.message.orEmpty()
        return when {
            name == "UserNotAuthenticatedException" || msg.contains("not authenticated", ignoreCase = true) ->
                "指纹认证已过期或未完成，请点击「立即启用指纹封存」重新验证"
            name == "KeyPermanentlyInvalidatedException" ->
                "系统生物识别或锁屏设置已变更，请点击「立即启用指纹封存」重新封存"
            msg.contains("lock screen", ignoreCase = true) || msg.contains("Secure lock", ignoreCase = true) ->
                "当前设备未开启系统锁屏或未录入指纹，暂无法启用指纹封存"
            else ->
                "指纹封存失败，请点击「立即启用指纹封存」重试"
        }
    }

    fun formatBiometricCancelMessage(reason: String): String {
        val trimmed = reason.trim()
        return if (trimmed.isEmpty()) {
            "尚未完成指纹封存（已取消），可随时点击「立即启用指纹封存」"
        } else {
            "尚未完成指纹封存（$trimmed），可随时点击「立即启用指纹封存」"
        }
    }

    fun shouldShowBiometricSealBanner(
        isUnlocked: Boolean,
        isOnboarding: Boolean,
        canFingerprint: Boolean,
    ): Boolean = isUnlocked && !isOnboarding && !canFingerprint

    /**
     * Guards async main-thread UI callbacks against resurrecting an unlocked screen after lock().
     */
    fun shouldApplyUnlockedUiUpdate(
        isUnlocked: Boolean,
        startedLockGen: Int,
        currentLockGen: Int,
    ): Boolean = isUnlocked && startedLockGen == currentLockGen
}
