package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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
    fun purgeDeletesLegacyExternalAndInternalPlaintextRecoveryFiles() {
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

        // Second launch is a no-op and does not re-trigger the upgrade notice.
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
    fun cleanInstallDoesNotReportRemovedLegacyFiles() {
        val internalDir = tmp.newFolder("clean-files")
        val externalDocs = tmp.newFolder("clean-docs")

        val result = RecoveryStorage.purgeLegacyPlaintextFiles(internalDir, externalDocs)

        assertFalse(result.removedAny)
        assertFalse(result.removedExternal)
        assertFalse(result.removedInternal)
        assertTrue(result.failedPaths.isEmpty())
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
    fun fingerprintUnlockDoesNotFallbackToPlaintextRecoveryFiles() {
        val internalDir = tmp.newFolder("fp-files")
        val externalDocs = tmp.newFolder("fp-docs")
        val wrap = FakeKeyWrap()
        val repo = VaultRepository(internalDir, externalDocs, wrap, PasswordWrap(File(internalDir, "password.wrap")))
        val code = VaultCrypto.newRecoveryCode()

        repo.create(code)
        repo.lock()
        // Simulate missing/invalidated keystore wrap while legacy plaintext files exist on disk.
        wrap.wrapped = null
        File(externalDocs, RecoveryStorage.EXTERNAL_FILENAME).writeText(code + "\n")
        File(internalDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).writeText(code)

        assertThrows(IllegalStateException::class.java) {
            repo.unlockWithFingerprint()
        }
        assertFalse(repo.isUnlocked())

        // Purging removes legacy plaintext while preserving vault.eu1.
        val cleanup = repo.purgeLegacyRecoveryFiles()
        assertTrue(cleanup.removedExternal)
        assertTrue(cleanup.removedInternal)
        assertTrue(repo.exists())
    }

    @Test
    fun formatExportContentNormalizesTrailingNewline() {
        assertEquals("abcd-ef01\n", RecoveryStorage.formatExportContent("  abcd-ef01 \n"))
    }
}
