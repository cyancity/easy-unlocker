package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File

class VaultAuthFlowTest {
    @get:Rule
    val tmp = TemporaryFolder()

    /** Simulates Android Keystore's setUserAuthenticationRequired(true) 30s auth window. */
    private class AuthGatedKeyWrap : VaultKeyWrap {
        var authenticated = false
        var failNextWrapWith: Throwable? = null
        var wrapped: ByteArray? = null
        var clearCount = 0
        var prepareCount = 0

        override fun hasWrap(): Boolean = wrapped != null

        override fun prepareKey() {
            prepareCount++
        }

        override fun wrap(vaultKey: ByteArray) {
            failNextWrapWith?.let { err ->
                failNextWrapWith = null
                throw err
            }
            if (!authenticated) {
                throw FakeUserNotAuthenticatedException()
            }
            wrapped = vaultKey.copyOf()
        }

        override fun unwrap(): ByteArray {
            if (!authenticated) throw FakeUserNotAuthenticatedException()
            return wrapped?.copyOf() ?: error("no wrap")
        }

        override fun clear() {
            clearCount++
            wrapped = null
        }
    }

    private class FakeUserNotAuthenticatedException : RuntimeException("User not authenticated")

    @Test
    fun unlockScreenPlanMatchesAllFourStates() {
        val bioAndPw = VaultAuthFlow.resolveUnlockScreen(canFingerprint = true, hasPassword = true)
        assertEquals(UnlockPrimaryMethod.BIOMETRIC, bioAndPw.primaryMethod)
        assertTrue(bioAndPw.showFingerprintPrimary)
        assertEquals("", bioAndPw.fingerprintUnavailableHint)
        assertTrue(bioAndPw.showPasswordSection)
        assertFalse(bioAndPw.passwordIsPrimary)
        assertFalse(bioAndPw.expandRecoveryByDefault)
        assertFalse(bioAndPw.recoveryIsPrimary)

        val bioOnly = VaultAuthFlow.resolveUnlockScreen(canFingerprint = true, hasPassword = false)
        assertEquals(UnlockPrimaryMethod.BIOMETRIC, bioOnly.primaryMethod)
        assertTrue(bioOnly.showFingerprintPrimary)
        assertFalse(bioOnly.showPasswordSection)
        assertFalse(bioOnly.expandRecoveryByDefault)

        val pwOnly = VaultAuthFlow.resolveUnlockScreen(canFingerprint = false, hasPassword = true)
        assertEquals(UnlockPrimaryMethod.PASSWORD, pwOnly.primaryMethod)
        assertFalse(pwOnly.showFingerprintPrimary)
        assertTrue(pwOnly.fingerprintUnavailableHint.contains("尚未启用指纹封存"))
        assertTrue(pwOnly.showPasswordSection)
        assertTrue(pwOnly.passwordIsPrimary)
        assertFalse(pwOnly.expandRecoveryByDefault)
        assertFalse(pwOnly.recoveryIsPrimary)

        val recoveryOnly = VaultAuthFlow.resolveUnlockScreen(canFingerprint = false, hasPassword = false)
        assertEquals(UnlockPrimaryMethod.RECOVERY, recoveryOnly.primaryMethod)
        assertFalse(recoveryOnly.showFingerprintPrimary)
        assertTrue(recoveryOnly.fingerprintUnavailableHint.contains("尚未启用指纹封存"))
        assertFalse(recoveryOnly.showPasswordSection)
        assertFalse(recoveryOnly.passwordIsPrimary)
        assertTrue(recoveryOnly.expandRecoveryByDefault)
        assertTrue(recoveryOnly.recoveryIsPrimary)
    }

    @Test
    fun passwordUnlockWithoutBiometricWrapTriggersAutoSealAndNeverSwallowsFailure() {
        val dir = tmp.newFolder("pw-seal")
        val wrap = AuthGatedKeyWrap().apply { authenticated = false }
        val repo = VaultRepository(dir, null, wrap, PasswordWrap(File(dir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()

        // Create without biometric auth -> no vault.wrap on disk.
        val createOutcome = repo.create(code, sealBiometric = false)
        assertEquals(BiometricSealOutcome.NotAttempted, createOutcome)
        assertFalse(repo.canFingerprint())
        repo.setInitialPasswordInOnboarding("secret123")
        repo.lock()

        // Password unlock without prior biometric auth must NOT pretend wrap succeeded.
        repo.unlockWithPassword("secret123")
        assertTrue(repo.isUnlocked())
        assertFalse(repo.canFingerprint())

        val decision = VaultAuthFlow.decideAfterUnlock(
            via = UnlockMethod.PASSWORD,
            canFingerprint = repo.canFingerprint(),
            hasPassword = repo.hasPassword(),
            hasPendingOrNotification = false,
        )
        assertEquals(PostAuthDestination.MAIN_VAULT, decision.destination)
        assertTrue(decision.shouldAutoPromptBiometricSeal)
        assertTrue(VaultAuthFlow.shouldShowBiometricSealBanner(isUnlocked = true, isOnboarding = false, canFingerprint = false))

        // If seal is attempted without fresh biometric auth, failure is explicitly surfaced.
        val failedSeal = repo.sealBiometricWrap()
        assertTrue(failedSeal is BiometricSealOutcome.Failed)
        assertFalse(repo.canFingerprint())
        val errMsg = VaultAuthFlow.formatBiometricSealError((failedSeal as BiometricSealOutcome.Failed).error)
        assertTrue(errMsg.contains("立即启用指纹封存"))

        // Cancel message does not crash and keeps retry guidance.
        val cancelMsg = VaultAuthFlow.formatBiometricCancelMessage("已取消")
        assertTrue(cancelMsg.contains("立即启用指纹封存"))

        // Once user completes biometric prompt, sealing succeeds and enables fingerprint unlock.
        wrap.authenticated = true
        val okSeal = repo.sealBiometricWrap()
        assertEquals(BiometricSealOutcome.Sealed, okSeal)
        assertTrue(repo.canFingerprint())
        assertFalse(VaultAuthFlow.shouldShowBiometricSealBanner(isUnlocked = true, isOnboarding = false, canFingerprint = true))

        repo.lock()
        repo.unlockWithFingerprint()
        assertTrue(repo.isUnlocked())
    }

    @Test
    fun recoveryUnlockAndBackupImportChainBiometricSealAndPasswordOnboarding() {
        val dir1 = tmp.newFolder("src-vault")
        val wrap1 = AuthGatedKeyWrap().apply { authenticated = true }
        val repo1 = VaultRepository(dir1, null, wrap1, PasswordWrap(File(dir1, "password.wrap")))
        val code1 = VaultCrypto.newRecoveryCode()
        repo1.create(code1)
        repo1.add("API_KEY", "s3cr3t")
        val exported = repo1.exportBytes()

        // Existing vault on target device with old password + old biometric wrap.
        val dir2 = tmp.newFolder("dst-vault")
        val wrap2 = AuthGatedKeyWrap().apply { authenticated = true }
        val repo2 = VaultRepository(dir2, null, wrap2, PasswordWrap(File(dir2, "password.wrap")))
        val code2 = VaultCrypto.newRecoveryCode()
        repo2.create(code2)
        repo2.setInitialPasswordInOnboarding("oldpass123")
        assertTrue(repo2.canFingerprint())
        assertTrue(repo2.hasPassword())

        // Importing with a wrong recovery code must NOT clobber existing vault or wraps.
        assertThrows(Exception::class.java) {
            repo2.importBytes(exported, VaultCrypto.newRecoveryCode())
        }
        assertTrue(repo2.canFingerprint())
        assertTrue(repo2.hasPassword())

        // Importing with the right recovery code clears old password.wrap and old vault.wrap.
        wrap2.authenticated = false
        repo2.importBytes(exported, code1)
        assertTrue(repo2.isUnlocked())
        assertEquals(1, repo2.items().size)
        assertFalse(repo2.hasPassword())
        assertFalse(repo2.canFingerprint())
        assertTrue(wrap2.clearCount >= 1)

        // Decision after import: enter security onboarding AND auto-prompt biometric seal.
        val importDecision = VaultAuthFlow.decideAfterImport(
            canFingerprint = repo2.canFingerprint(),
            hasPassword = repo2.hasPassword(),
        )
        assertEquals(PostAuthDestination.SECURITY_ONBOARDING, importDecision.destination)
        assertEquals(OnboardingSource.IMPORT, importDecision.onboardingSource)
        assertTrue(importDecision.shouldAutoPromptBiometricSeal)

        // Simulate biometric auth + password setup completion.
        wrap2.authenticated = true
        assertEquals(BiometricSealOutcome.Sealed, repo2.sealBiometricWrap())
        repo2.setInitialPasswordInOnboarding("newpass123")
        assertTrue(repo2.canFingerprint())
        assertTrue(repo2.hasPassword())

        // Recovery unlock without password (non-notification) also routes to onboarding + auto seal.
        repo2.clearPasswordWithOldPassword("newpass123")
        wrap2.clear()
        repo2.lock()
        repo2.unlock(code1)
        val recDecision = VaultAuthFlow.decideAfterUnlock(
            via = UnlockMethod.RECOVERY,
            canFingerprint = repo2.canFingerprint(),
            hasPassword = repo2.hasPassword(),
            hasPendingOrNotification = false,
        )
        assertEquals(PostAuthDestination.SECURITY_ONBOARDING, recDecision.destination)
        assertEquals(OnboardingSource.RECOVERY_UNLOCK, recDecision.onboardingSource)
        assertTrue(recDecision.shouldAutoPromptBiometricSeal)

        // Urgent pending approval notification should not be blocked by password onboarding,
        // but still triggers auto biometric seal when missing.
        val urgentDecision = VaultAuthFlow.decideAfterUnlock(
            via = UnlockMethod.RECOVERY,
            canFingerprint = false,
            hasPassword = false,
            hasPendingOrNotification = true,
        )
        assertEquals(PostAuthDestination.MAIN_VAULT, urgentDecision.destination)
        assertTrue(urgentDecision.shouldAutoPromptBiometricSeal)
    }

    @Test
    fun newVaultCreationChainsBiometricAndPasswordSetupAndSurfacesFailures() {
        val dir = tmp.newFolder("create-flow")
        val wrap = AuthGatedKeyWrap().apply { authenticated = true }
        val repo = VaultRepository(dir, null, wrap, PasswordWrap(File(dir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()

        // Happy path: biometric auth succeeded before create -> sealed + enters password onboarding.
        val sealedOutcome = repo.create(code, sealBiometric = true)
        assertEquals(BiometricSealOutcome.Sealed, sealedOutcome)
        assertTrue(repo.canFingerprint())
        val happy = VaultAuthFlow.decideAfterCreate(sealedOutcome, authSucceeded = true)
        assertEquals(PostAuthDestination.SECURITY_ONBOARDING, happy.destination)
        assertEquals(OnboardingSource.CREATE, happy.onboardingSource)
        assertEquals("", happy.biometricSealError)

        // Failure path: Keystore fails during create -> surfaced clearly, never swallowed.
        val failDir = tmp.newFolder("create-flow-seal-fail")
        val failWrap = AuthGatedKeyWrap().apply {
            authenticated = true
            failNextWrapWith = RuntimeException("Keystore error")
        }
        val failRepo = VaultRepository(failDir, null, failWrap, PasswordWrap(File(failDir, "password.wrap")))
        val failOutcome = failRepo.create(VaultCrypto.newRecoveryCode(), sealBiometric = true)
        assertTrue(failOutcome is BiometricSealOutcome.Failed)
        assertFalse(failRepo.canFingerprint())
        val failedDecision = VaultAuthFlow.decideAfterCreate(failOutcome, authSucceeded = true)
        assertEquals(PostAuthDestination.SECURITY_ONBOARDING, failedDecision.destination)
        assertTrue(failedDecision.biometricSealError.contains("指纹封存失败"))

        // Device without biometrics/lockscreen -> creates vault, enters onboarding with clear note.
        val noBioDir = tmp.newFolder("create-flow-no-bio")
        val noBioRepo = VaultRepository(noBioDir, null, AuthGatedKeyWrap(), PasswordWrap(File(noBioDir, "password.wrap")))
        val noBioOutcome = noBioRepo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        assertEquals(BiometricSealOutcome.NotAttempted, noBioOutcome)
        val noBioDecision = VaultAuthFlow.decideAfterCreate(
            sealOutcome = noBioOutcome,
            authSucceeded = false,
            unavailableReason = "当前设备未录入指纹或未开启锁屏，暂未启用指纹封存",
        )
        assertEquals(PostAuthDestination.SECURITY_ONBOARDING, noBioDecision.destination)
        assertTrue(noBioDecision.biometricSealError.contains("未录入指纹"))
    }

    @Test
    fun passwordValidationChecksLengthWhitespaceAndMatch() {
        assertNotNull(VaultAuthFlow.validatePassword("", ""))
        assertNotNull(VaultAuthFlow.validatePassword("      ", "      "))
        assertNotNull(VaultAuthFlow.validatePassword("12345", "12345"))
        assertNotNull(VaultAuthFlow.validatePassword("123456", "123457"))
        assertNull(VaultAuthFlow.validatePassword("123456", "123456"))
    }

    @Test
    fun lockedVaultBlocksAsyncUiResurrectionAndPostLockOperations() {
        // Guard rejects UI resurrection if vault was locked or lockGen advanced mid-flight.
        assertTrue(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = true, startedLockGen = 3, currentLockGen = 3))
        assertFalse(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = false, startedLockGen = 3, currentLockGen = 3))
        assertFalse(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = true, startedLockGen = 3, currentLockGen = 4))
        assertFalse(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = false, startedLockGen = 3, currentLockGen = 4))

        val dir = tmp.newFolder("lock-guard")
        val wrap = AuthGatedKeyWrap().apply { authenticated = true }
        val repo = VaultRepository(dir, null, wrap, PasswordWrap(File(dir, "password.wrap")))
        repo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        assertTrue(repo.isUnlocked())

        // Simulate backgrounding/lock while async follow-up runs.
        repo.lock()
        assertFalse(repo.isUnlocked())
        assertTrue(repo.sealBiometricWrap() is BiometricSealOutcome.Failed)
        assertFalse(repo.canFingerprint())
        assertThrows(IllegalStateException::class.java) {
            repo.setInitialPasswordInOnboarding("secret123")
        }
        assertFalse(repo.hasPassword())
    }
}
