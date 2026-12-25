package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File

class RecoveryStorageTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
    }

    @Test
    fun inspectDetectsLegacyFilesWithoutDeletingThem() {
        val internalDir = tmp.newFolder("inspect-files")
        val externalDocs = tmp.newFolder("inspect-docs")
        val sampleCode = "aaaa-bbbb-cccc-dddd-eeee-ffff-0000-1111"
        val extFile = File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("$sampleCode\n") }
        val intFile = File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText(sampleCode) }

        val status = RecoveryStorage.inspectLegacyPlaintextFiles(internalDir, externalDocs)

        assertTrue(status.hasLegacyFiles)
        assertEquals(1, status.externalFiles.size)
        assertEquals(1, status.internalFiles.size)
        assertTrue(extFile.exists())
        assertTrue(intFile.exists())
        assertEquals(sampleCode, RecoveryStorage.readLegacyPlaintextRecovery(internalDir, externalDocs))
    }

    @Test
    fun explicitPurgeDeletesLegacyExternalAndInternalPlaintextRecoveryFiles() {
        val internalDir = tmp.newFolder("files")
        val externalDocs = tmp.newFolder("external-docs")
        val extFile = File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("aaaa-bbbb-cccc-dddd-eeee-ffff-0000-1111\n") }
        val intFile = File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("aaaa-bbbb-cccc-dddd-eeee-ffff-0000-1111") }

        val result = RecoveryStorage.purgeLegacyPlaintextFiles(internalDir, externalDocs)

        assertTrue(result.removedExternal)
        assertTrue(result.removedInternal)
        assertTrue(result.removedAny)
        assertTrue(result.failedPaths.isEmpty())
        assertFalse(extFile.exists())
        assertFalse(intFile.exists())
        assertFalse(RecoveryStorage.inspectLegacyPlaintextFiles(internalDir, externalDocs).hasLegacyFiles)
        assertNull(RecoveryStorage.readLegacyPlaintextRecovery(internalDir, externalDocs))

        val second = RecoveryStorage.purgeLegacyPlaintextFiles(internalDir, externalDocs)
        assertFalse(second.removedAny)
        assertFalse(second.removedExternal)
        assertFalse(second.removedInternal)
    }

    @Test
    fun purgeHandlesFallbackPublicFileWhenExternalDirIsNull() {
        val internalDir = tmp.newFolder("files-null-ext")
        val fallbackFile = File(internalDir, RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("1111-2222-3333-4444-5555-6666-7777-8888\n") }

        val result = RecoveryStorage.purgeLegacyPlaintextFiles(internalDir, null)

        assertTrue(result.removedExternal)
        assertFalse(result.removedInternal)
        assertTrue(result.removedAny)
        assertFalse(fallbackFile.exists())
    }

    @Test
    fun cleanInstallReportsNoLegacyFiles() {
        val internalDir = tmp.newFolder("clean-files")
        val externalDocs = tmp.newFolder("clean-docs")

        assertFalse(RecoveryStorage.inspectLegacyPlaintextFiles(internalDir, externalDocs).hasLegacyFiles)
        assertNull(RecoveryStorage.readLegacyPlaintextRecovery(internalDir, externalDocs))
    }

    @Test
    fun createAndUnlockNeverWritePlaintextRecoveryFiles() {
        val internalDir = tmp.newFolder("repo-files")
        val externalDocs = tmp.newFolder("repo-docs")
        val wrap = FakeKeyWrap()
        val repo = VaultRepository(internalDir, externalDocs, wrap, PasswordWrap(File(internalDir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()

        repo.create(code)
        assertTrue(repo.exists())
        assertTrue(repo.isUnlocked())
        assertTrue(wrap.hasWrap())
        assertFalse(File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).exists())
        assertFalse(File(internalDir, RecoveryStorage.EXTERNAL_FILENAME).exists())
        assertFalse(File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).exists())

        repo.lock()
        assertFalse(repo.isUnlocked())

        repo.unlock(code)
        assertTrue(repo.isUnlocked())
        assertFalse(File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).exists())
        assertFalse(File(internalDir, RecoveryStorage.EXTERNAL_FILENAME).exists())
        assertFalse(File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).exists())
    }

    @Test
    fun fingerprintUnlockDoesNotFallbackToPlaintextRecoveryFilesAndTwoPhaseMigrationPreservesVault() {
        val internalDir = tmp.newFolder("fp-files")
        val externalDocs = tmp.newFolder("fp-docs")
        val wrap = FakeKeyWrap()
        val repo = VaultRepository(internalDir, externalDocs, wrap, PasswordWrap(File(internalDir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()

        repo.create(code)
        repo.lock()
        wrap.wrapped = null
        val extFile = File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("$code\n") }
        val intFile = File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText(code) }

        assertThrows(IllegalStateException::class.java) {
            repo.unlockWithFingerprint()
        }
        assertFalse(repo.isUnlocked())

        // Phase 1: startup inspect detects legacy files without destroying them; plaintext is not handed out until verified.
        val status = repo.inspectLegacyRecoveryFiles()
        assertTrue(status.hasLegacyFiles)
        assertTrue(extFile.exists())
        assertTrue(intFile.exists())
        assertEquals(code, RecoveryStorage.readLegacyPlaintextRecovery(internalDir, externalDocs))

        // Phase 2: user explicitly deletes legacy files after copying/exporting; vault remains intact.
        val cleanup = repo.deleteLegacyRecoveryFiles()
        assertTrue(cleanup.removedExternal)
        assertTrue(cleanup.removedInternal)
        assertTrue(cleanup.failedPaths.isEmpty())
        assertFalse(extFile.exists())
        assertFalse(intFile.exists())
        assertTrue(repo.exists())
    }

    @Test
    fun purgeReportsFailedPathsWhenParentDirectoryIsReadOnly() {
        val internalDir = tmp.newFolder("ro-internal")
        val externalDocs = tmp.newFolder("ro-docs")
        val extFile = File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("aaaa-bbbb-cccc-dddd-eeee-ffff-0000-1111\n") }
        val lockedDir = externalDocs.setWritable(false)
        try {
            if (lockedDir && !externalDocs.canWrite()) {
                val result = RecoveryStorage.purgeLegacyPlaintextFiles(internalDir, externalDocs)
                if (extFile.exists()) {
                    assertTrue(result.failedPaths.contains(extFile.path))
                }
            }
        } finally {
            externalDocs.setWritable(true)
        }
    }

    @Test
    fun formatExportContentNormalizesTrailingNewline() {
        assertEquals("abcd-ef01\n", RecoveryStorage.formatExportContent("  abcd-ef01 \n"))
    }

    @Test
    fun lockedVaultWithPasswordOrFingerprintRejectsLegacyRecoveryViewing() {
        // 锁着且有密码/指纹：不管系统锁屏三态是什么，都必须先解锁保险库，绝不因系统认证字符串放行。
        for (status in DeviceCredentialStatus.entries) {
            assertEquals(
                "hasPassword status=$status",
                LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK,
                RecoveryStorage.evaluateLegacyAccess(isUnlocked = false, hasPassword = true, canFingerprint = false, deviceCredentialStatus = status),
            )
            assertEquals(
                "canFingerprint status=$status",
                LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK,
                RecoveryStorage.evaluateLegacyAccess(isUnlocked = false, hasPassword = false, canFingerprint = true, deviceCredentialStatus = status),
            )
        }
    }

    @Test
    fun legacyRecoveryOldPasswordChallengeIsOneTimeAndNeverReusable() {
        val internalDir = tmp.newFolder("legacy-pw-files")
        val externalDocs = tmp.newFolder("legacy-pw-docs")
        val repo = VaultRepository(internalDir, externalDocs, FakeKeyWrap(), PasswordWrap(File(internalDir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()
        val password = "old-vault-pass-1"
        repo.create(code, sealBiometric = false)
        repo.setInitialPasswordInOnboarding(password)
        val legacy = File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$code\n") }

        // 已解锁且有密码：必须有一次性凭证；拿旧密码验错也消费掉，不可重放。
        val challenge = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.OLD_PASSWORD)
        assertFalse("旧密码错误不得放行", repo.verifyLegacyRecoveryWithOldPassword(challenge, "wrong-pass"))
        assertThrows("消费过的凭证重放必须失败", IllegalStateException::class.java) {
            repo.verifyLegacyRecoveryWithOldPassword(challenge, password)
        }
        assertTrue(legacy.exists())

        // 新凭证 + 正确旧密码：验过才由仓库读出旧恢复码。
        val good = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.OLD_PASSWORD)
        assertTrue(repo.verifyLegacyRecoveryWithOldPassword(good, password))
        assertEquals(code, repo.readLegacyRecoveryAfterVerifiedAccess())
        // 重放同一凭证无效
        assertThrows(IllegalStateException::class.java) {
            repo.verifyLegacyRecoveryWithOldPassword(good, password)
        }

        // 锁库（哪怕随后重新解锁）后旧凭证作废
        val stale = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.OLD_PASSWORD)
        repo.lock()
        repo.unlockWithPassword(password)
        assertThrows("锁库后的旧凭证不得再用", IllegalStateException::class.java) {
            repo.verifyLegacyRecoveryWithOldPassword(stale, password)
        }
    }

    @Test
    fun legacyRecoverySystemAuthChallengesBindKindStateAndLock() {
        val internalDir = tmp.newFolder("legacy-sys-files")
        val externalDocs = tmp.newFolder("legacy-sys-docs")
        val repo = VaultRepository(internalDir, externalDocs, FakeKeyWrap(), PasswordWrap(File(internalDir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)

        // 已解锁且没密码：只允许系统锁屏凭证，颁发强指纹/旧密码类型被拒。
        assertThrows(IllegalStateException::class.java) {
            repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.OLD_PASSWORD)
        }
        assertThrows(IllegalStateException::class.java) {
            repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC)
        }
        // 已解锁且没密码时系统锁屏凭证可颁发
        val device = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL)
        assertTrue(repo.consumeLegacyRecoveryChallenge(device, LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL, systemAuthPassed = true))
        // 锁着且没密码没指纹：只允许本机认证（LOCAL_AUTH）；无锁屏维持现状由上层带说明放行。
        repo.lock()
        val local = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.LOCAL_AUTH)
        assertTrue(repo.consumeLegacyRecoveryChallenge(local, LegacyRecoveryVaultAuthKind.LOCAL_AUTH, systemAuthPassed = false))
        assertThrows("凭证一次性", IllegalStateException::class.java) {
            repo.consumeLegacyRecoveryChallenge(local, LegacyRecoveryVaultAuthKind.LOCAL_AUTH, systemAuthPassed = true)
        }

        // 锁库后已颁发的系统锁屏凭证作废
        repo.unlock(code)
        val device2 = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL)
        repo.lock()
        assertThrows(IllegalStateException::class.java) {
            repo.consumeLegacyRecoveryChallenge(device2, LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL)
        }
        // 类型不匹配的凭证也过不去
        val fresh = repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.LOCAL_AUTH)
        assertThrows(IllegalStateException::class.java) {
            repo.consumeLegacyRecoveryChallenge(fresh, LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC)
        }
    }

    @Test
    fun localAuthAuthenticatorsUseWeakForApi28And29AndStrongFromApi30() {
        val strong = 0x000F
        val weak = 0x00FF
        val deviceCred = 0x8000
        assertEquals(
            weak or deviceCred,
            RecoveryStorage.localAuthAuthenticatorsForSdk(28, strong, weak, deviceCred),
        )
        assertEquals(
            weak or deviceCred,
            RecoveryStorage.localAuthAuthenticatorsForSdk(29, strong, weak, deviceCred),
        )
        assertEquals(
            strong or deviceCred,
            RecoveryStorage.localAuthAuthenticatorsForSdk(30, strong, weak, deviceCred),
        )
        assertEquals(
            strong or deviceCred,
            RecoveryStorage.localAuthAuthenticatorsForSdk(35, strong, weak, deviceCred),
        )
    }

    @Test
    fun lockedVaultWithOnlyRecoveryAllowsLocalAuthOrNoLockscreenFallbackWithNote() {
        // 锁着、没密码、没指纹：有可用系统锁屏走本机认证；系统明确回答没设锁屏才允许无认证直接放行（并带无锁屏说明）。
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH,
            RecoveryStorage.evaluateLegacyAccess(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                deviceCredentialStatus = DeviceCredentialStatus.AVAILABLE,
            ),
        )
        assertEquals(
            LegacyRecoveryAccess.ALLOW_DIRECT,
            RecoveryStorage.evaluateLegacyAccess(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                deviceCredentialStatus = DeviceCredentialStatus.NOT_SET_UP,
            ),
        )
        // 锁屏状态查询报错/不明：绝不当成没锁屏放行，要求稍后再试。
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED,
            RecoveryStorage.evaluateLegacyAccess(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                deviceCredentialStatus = DeviceCredentialStatus.UNKNOWN,
            ),
        )
        // 已解锁不再直接放行：有密码要验旧密码或强指纹；没密码要验系统锁屏；明确没设锁屏才维持现状。
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_OLD_PASSWORD_OR_BIOMETRIC,
            RecoveryStorage.evaluateLegacyAccess(isUnlocked = true, hasPassword = true, canFingerprint = true),
        )
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_OLD_PASSWORD_OR_BIOMETRIC,
            RecoveryStorage.evaluateLegacyAccess(isUnlocked = true, hasPassword = true, canFingerprint = false),
        )
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL,
            RecoveryStorage.evaluateLegacyAccess(
                isUnlocked = true,
                hasPassword = false,
                canFingerprint = false,
                deviceCredentialStatus = DeviceCredentialStatus.AVAILABLE,
            ),
        )
        assertEquals(
            LegacyRecoveryAccess.ALLOW_DIRECT,
            RecoveryStorage.evaluateLegacyAccess(
                isUnlocked = true,
                hasPassword = false,
                canFingerprint = false,
                deviceCredentialStatus = DeviceCredentialStatus.NOT_SET_UP,
            ),
        )
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED,
            RecoveryStorage.evaluateLegacyAccess(
                isUnlocked = true,
                hasPassword = false,
                canFingerprint = false,
                deviceCredentialStatus = DeviceCredentialStatus.UNKNOWN,
            ),
        )
    }

    @Test
    fun deviceCredentialStatusIsThreeStateAndNeverTreatsErrorsAsNoLockscreen() {
        // 没设锁屏（isDeviceSecure=false）：不管 canAuthenticate 回 1/12（安卓 12 PreAuthInfo 顺序变化）还是别的，都是 NOT_SET_UP。
        for (code in listOf(0, 1, 11, 12, 15, -1, -2, 999)) {
            assertEquals(
                "isDeviceSecure=false code=$code",
                DeviceCredentialStatus.NOT_SET_UP,
                BiometricCheck.deviceCredentialStatusFrom(keyguardSecure = false, canAuthenticateResult = code),
            )
        }
        // 明确有锁屏（isDeviceSecure=true）：只有 canAuthenticate 成功才 AVAILABLE，其余错误码/不明都是 UNKNOWN（fail-closed）。
        assertEquals(DeviceCredentialStatus.AVAILABLE, BiometricCheck.deviceCredentialStatusFrom(true, 0))
        for (code in listOf(1, 11, 12, 15, -1, -2, 999)) {
            assertEquals(
                "isDeviceSecure=true code=$code",
                DeviceCredentialStatus.UNKNOWN,
                BiometricCheck.deviceCredentialStatusFrom(true, code),
            )
        }
        // 取不到 KeyguardManager（null）绝不当成没锁屏。
        assertEquals(DeviceCredentialStatus.UNKNOWN, BiometricCheck.deviceCredentialStatusFrom(null, 0))
        assertEquals(DeviceCredentialStatus.UNKNOWN, BiometricCheck.deviceCredentialStatusFrom(null, 11))
        // 三态查询：keyguard 明确 false 时直接 NOT_SET_UP（不看 canAuthenticate 错误码 1/12）。
        assertEquals(DeviceCredentialStatus.NOT_SET_UP, BiometricCheck.deviceCredentialStatusOf({ false }, { 1 }))
        assertEquals(DeviceCredentialStatus.NOT_SET_UP, BiometricCheck.deviceCredentialStatusOf({ false }, { 12 }))
        // keyguard=true：canAuthenticate 成功才 AVAILABLE，失败/抛异常都是 UNKNOWN。
        assertEquals(DeviceCredentialStatus.AVAILABLE, BiometricCheck.deviceCredentialStatusOf({ true }, { 0 }))
        assertEquals(DeviceCredentialStatus.UNKNOWN, BiometricCheck.deviceCredentialStatusOf({ true }, { 11 }))
        assertEquals(DeviceCredentialStatus.UNKNOWN, BiometricCheck.deviceCredentialStatusOf({ true }, { 1 }))
        assertEquals(
            DeviceCredentialStatus.UNKNOWN,
            BiometricCheck.deviceCredentialStatusOf({ true }, { throw IllegalStateException("系统服务异常") }),
        )
        // KeyguardManager 服务取不到（null）或查询本身抛异常：都归 UNKNOWN。
        assertEquals(DeviceCredentialStatus.UNKNOWN, BiometricCheck.deviceCredentialStatusOf({ null }, { 0 }))
        assertEquals(
            DeviceCredentialStatus.UNKNOWN,
            BiometricCheck.deviceCredentialStatusOf({ throw IllegalStateException("取不到锁屏服务") }, { 0 }),
        )
    }
}
