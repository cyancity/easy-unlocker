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

        // Phase 1: startup inspect detects legacy files without destroying them.
        val status = repo.inspectLegacyRecoveryFiles()
        assertTrue(status.hasLegacyFiles)
        assertTrue(extFile.exists())
        assertTrue(intFile.exists())
        assertEquals(code, repo.readLegacyRecoveryForMigration())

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
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK,
            RecoveryStorage.evaluateLegacyAccess(isUnlocked = false, hasPassword = true, canFingerprint = false),
        )
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK,
            RecoveryStorage.evaluateLegacyAccess(isUnlocked = false, hasPassword = false, canFingerprint = true),
        )
        assertTrue(
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = true,
                canFingerprint = false,
                authVia = RecoveryStorage.AUTH_BIOMETRIC,
            ) is LegacyMigrationDecision.Reject,
        )
        assertTrue(
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = true,
                canFingerprint = false,
                authVia = RecoveryStorage.AUTH_NONE,
            ) is LegacyMigrationDecision.Reject,
        )
        assertTrue(
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = true,
                authVia = RecoveryStorage.AUTH_DEVICE_CREDENTIAL,
            ) is LegacyMigrationDecision.Reject,
        )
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
        assertEquals(
            LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH,
            RecoveryStorage.evaluateLegacyAccess(isUnlocked = false, hasPassword = false, canFingerprint = false),
        )
        assertEquals(
            LegacyMigrationDecision.Allow(noLockscreenNote = false),
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                authVia = RecoveryStorage.AUTH_BIOMETRIC,
            ),
        )
        assertEquals(
            LegacyMigrationDecision.Allow(noLockscreenNote = false),
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                authVia = RecoveryStorage.AUTH_DEVICE_CREDENTIAL,
            ),
        )
        assertEquals(
            LegacyMigrationDecision.Allow(noLockscreenNote = true),
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                authVia = RecoveryStorage.AUTH_NONE,
            ),
        )
        assertTrue(
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = false,
                hasPassword = false,
                canFingerprint = false,
                authVia = "unexpected",
            ) is LegacyMigrationDecision.Reject,
        )
        assertEquals(
            LegacyRecoveryAccess.ALLOW_DIRECT,
            RecoveryStorage.evaluateLegacyAccess(isUnlocked = true, hasPassword = true, canFingerprint = true),
        )
        assertEquals(
            LegacyMigrationDecision.Allow(noLockscreenNote = false),
            RecoveryStorage.resolveLegacyMigrationDecision(
                isUnlocked = true,
                hasPassword = true,
                canFingerprint = true,
                authVia = RecoveryStorage.AUTH_NONE,
            ),
        )
    }
}
