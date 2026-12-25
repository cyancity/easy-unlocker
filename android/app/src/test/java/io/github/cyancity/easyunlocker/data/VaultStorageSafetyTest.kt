package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.json.JSONObject
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.io.FileOutputStream
import java.io.IOException

class VaultStorageSafetyTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private class MemoryKeyWrap : VaultKeyWrap {
        private var wrapped: ByteArray? = null
        private var digest: String? = null
        var blockClear = false
        var clearCount = 0

        override fun hasWrap(): Boolean = wrapped != null

        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
            digest = "wrap-${wrapped!!.contentHashCode()}"
        }

        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")

        override fun clear() {
            clearCount++
            if (!blockClear) {
                wrapped = null
                digest = null
            }
        }

        override fun contentDigest(): String? = digest

        override fun clearAndVerify(): Boolean {
            clear()
            return !hasWrap()
        }
    }

    private class FakeRemote(
        var blob: String?,
        var wrap: String = "",
        var rev: Long = 1L,
    ) : VaultRemote {
        var uploads = 0
        var lastUploadBlob: String? = null
        var lastUploadWrap: String? = null
        override fun fetch(sinceRev: Long?): VaultPull {
            val current = blob ?: return VaultPull.Missing
            if (sinceRev != null && sinceRev == rev) return VaultPull.NotModified
            return VaultPull.Fetched(current, wrap, rev)
        }

        override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush {
            uploads++
            lastUploadBlob = blob
            lastUploadWrap = wrap
            return VaultPush.Stored(rev + 1)
        }
    }

    private fun newRepo(dir: File, wrap: VaultKeyWrap = MemoryKeyWrap()): VaultRepository =
        VaultRepository(dir, null, wrap, PasswordWrap(File(dir, "password.wrap")))

    private fun vaultFile(dir: File) = File(dir, "vault.eu1")
    private fun markerFile(dir: File) = File(dir, "vault.import.pending")

    private fun assertNoTemps(dir: File) {
        assertTrue(
            "不能残留临时文件",
            dir.listFiles().orEmpty().none { it.isFile && it.name.endsWith(".tmp") },
        )
    }

    private fun backup(code: String, name: String = "backup-item", secret: String = "backup-secret"): ByteArray {
        val dir = tmp.newFolder("backup-src-${System.nanoTime()}")
        val repo = newRepo(dir)
        repo.create(code, sealBiometric = false)
        repo.add(name, secret)
        return repo.exportBytes()
    }

    private fun tamperedCiphertext(raw: String): ByteArray {
        val obj = JSONObject(raw)
        val ct = VaultCrypto.unb64(obj.getString("ciphertext")).also { it[0] = (it[0].toInt() xor 1).toByte() }
        return obj.put("ciphertext", VaultCrypto.b64(ct)).toString().toByteArray(Charsets.UTF_8)
    }


    private fun sha256Hex(bytes: ByteArray): String =
        java.security.MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    private fun markerJson(
        state: String,
        oldVaultSha: String,
        newVaultSha: String,
        oldPasswordWrapSha: String,
        oldWrapSha: String,
    ): String = JSONObject()
        .put("v", 1)
        .put("state", state)
        .put("oldVaultSha", oldVaultSha)
        .put("newVaultSha", newVaultSha)
        .put("oldPasswordWrapSha", oldPasswordWrapSha)
        .put("oldWrapSha", oldWrapSha)
        .toString()

    private fun withSalt(raw: ByteArray, saltValue: String): ByteArray =
        JSONObject(String(raw, Charsets.UTF_8)).put("salt", saltValue).toString().toByteArray(Charsets.UTF_8)

    private fun assertQuarantinedMarker(dir: File) {
        assertTrue(
            "坏标记应改名隔离保留",
            dir.listFiles().orEmpty().any { it.isFile && it.name.startsWith("vault.import.pending.quarantine-") },
        )
    }

    @Test
    fun saveWithMissingVaultFileMustNotCreateNewSaltVault() {
        val dir = tmp.newFolder("missing-vault")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("first", "value")

        val vaultFile = vaultFile(dir)
        assertFalse(vaultFile.delete() && vaultFile.exists())
        assertThrows(Exception::class.java) { repo.add("second", "value2") }
        assertFalse("缺失的库文件不能被偷偷新建", vaultFile.exists())
    }

    @Test
    fun saveRejectsWhenDiskVaultDoesNotMatchMemoryKeyAndKeepsBytes() {
        val dir = tmp.newFolder("mismatch")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("mine", "v1")

        val otherCode = VaultCrypto.newRecoveryCode()
        val otherBytes = backup(otherCode, "other", "v2")
        val file = vaultFile(dir)
        file.writeBytes(otherBytes)
        val corruptedBytes = file.readBytes()

        assertThrows(VaultFileCorruptedException::class.java) { repo.add("blocked", "v3") }
        assertArrayEquals("不匹配时库文件一个字节都不能变", corruptedBytes, file.readBytes())
        assertThrows(VaultFileCorruptedException::class.java) { repo.exportBytes() }
        assertNoTemps(dir)
    }

    @Test
    fun saveWriteHalfFailureKeepsOldVaultOpenableAndCleansTemp() {
        val dir = tmp.newFolder("write-half")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("first", "value")
        val file = vaultFile(dir)
        val before = file.readBytes()

        repo.writeStagedVaultForTest = { tmpFile, bytes ->
            FileOutputStream(tmpFile).use { out ->
                out.write(bytes, 0, bytes.size / 2)
                out.flush()
            }
            throw IOException("disk full")
        }
        assertThrows(IOException::class.java) { repo.add("second", "value2") }
        assertArrayEquals("写一半失败旧库原样保留", before, file.readBytes())
        assertNoTemps(dir)
        assertTrue(markerFile(dir).let { !it.exists() })

        repo.writeStagedVaultForTest = null
        val restarted = newRepo(dir)
        restarted.unlock(code)
        assertEquals(listOf("first"), restarted.items().map { it.name })
    }

    @Test
    fun saveTempFileCorruptionIsRejectedAndOldVaultUntouched() {
        val dir = tmp.newFolder("temp-corrupt")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("first", "value")
        val file = vaultFile(dir)
        val before = file.readBytes()

        repo.afterWriteStagedVaultForTest = { tmpFile -> tmpFile.writeBytes(byteArrayOf(1, 2, 3)) }
        assertThrows(IOException::class.java) { repo.add("second", "value2") }
        assertArrayEquals(before, file.readBytes())
        assertNoTemps(dir)

        repo.afterWriteStagedVaultForTest = null
        val restarted = newRepo(dir)
        restarted.unlock(code)
        assertEquals(listOf("first"), restarted.items().map { it.name })
    }

    @Test
    fun directoryFsyncFailureDoesNotFailSaveOrDesyncMemory() {
        val dir = tmp.newFolder("dir-fsync")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("first", "value")
        repo.syncVaultDirectoryForTest = { throw IOException("dir fsync failed") }

        repo.add("second", "value2")
        assertArrayEquals(vaultFile(dir).readBytes(), repo.exportBytes())
        repo.add("third", "value3")
        assertNoTemps(dir)

        val restarted = newRepo(dir)
        restarted.unlock(code)
        assertEquals(setOf("first", "second", "third"), restarted.items().map { it.name }.toSet())
    }

    @Test
    fun createWriteFailureLeavesNoVaultOrMarker() {
        val dir = tmp.newFolder("create-fail")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.writeStagedVaultForTest = { _, _ -> throw IOException("disk full") }

        assertThrows(IOException::class.java) { repo.create(code, sealBiometric = false) }
        assertFalse(vaultFile(dir).exists())
        assertFalse(markerFile(dir).exists())
        assertFalse(repo.isUnlocked())
        assertNoTemps(dir)
    }

    @Test
    fun importFailureWrongCodeBadBackupAndWriteFailureLeaveOldVaultAndAuthUntouched() {
        val dir = tmp.newFolder("import-fail")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old-item", "old-secret")
        assertTrue(repo.canFingerprint())
        val file = vaultFile(dir)
        val pwFile = File(dir, "password.wrap")
        val oldVaultBytes = file.readBytes()
        val oldWrapBytes = pwFile.readBytes()

        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode)

        assertThrows(Exception::class.java) { repo.importBytes(newBackup, VaultCrypto.newRecoveryCode()) }
        assertThrows(Exception::class.java) { repo.importBytes("not a vault".toByteArray(), newCode) }

        repo.beforeImportMarkerWriteForTest = { stage -> if (stage == "pending") throw IOException("marker full") }
        assertThrows(IOException::class.java) { repo.importBytes(newBackup, newCode) }
        repo.beforeImportMarkerWriteForTest = null

        repo.writeStagedVaultForTest = { _, _ -> throw IOException("disk full") }
        assertThrows(IOException::class.java) { repo.importBytes(newBackup, newCode) }
        repo.writeStagedVaultForTest = null

        assertArrayEquals(oldVaultBytes, file.readBytes())
        assertArrayEquals(oldWrapBytes, pwFile.readBytes())
        assertTrue(repo.hasPassword())
        assertTrue(repo.canFingerprint())
        assertFalse(markerFile(dir).exists())
        assertNoTemps(dir)
        val restarted = newRepo(dir)
        restarted.unlockWithPassword("oldpass123")
        assertEquals(listOf("old-item"), restarted.items().map { it.name })
    }

    @Test
    fun firstInstallImportPreCommitCrashReturnsToNoVaultState() {
        val dir = tmp.newFolder("first-pre")
        val code = VaultCrypto.newRecoveryCode()
        val bytes = backup(code)
        val repo = newRepo(dir)
        repo.renameVaultForTest = { _, _ -> false }
        repo.deleteImportMarkerForTest = { false }

        assertThrows(IOException::class.java) { repo.importBytes(bytes, code) }
        assertFalse(vaultFile(dir).exists())
        assertTrue(markerFile(dir).exists())
        assertNoTemps(dir)

        val restarted = newRepo(dir)
        assertFalse(restarted.exists())
        assertFalse(markerFile(dir).exists())
    }

    @Test
    fun importPostCommitFailureLocksMemoryAndStartupRecoveryFinishes() {
        val dir = tmp.newFolder("post-commit-first")
        val code = VaultCrypto.newRecoveryCode()
        val bytes = backup(code)
        val repo = newRepo(dir)
        repo.beforeImportMarkerWriteForTest = { stage ->
            if (stage == "committed") throw IOException("committed marker failed")
        }

        val error = assertThrows(VaultCommittedException::class.java) { repo.importBytes(bytes, code) }
        assertEquals(IMPORT_COMMITTED_MESSAGE, error.message)
        assertFalse("改名提交后出错必须锁库清钥匙", repo.isUnlocked())
        assertArrayEquals(bytes, vaultFile(dir).readBytes())
        assertTrue(markerFile(dir).exists())

        val restarted = newRepo(dir)
        assertTrue(restarted.consumeRecoveredImportCommitted())
        assertFalse(restarted.consumeRecoveredImportCommitted())
        assertFalse(markerFile(dir).exists())
        restarted.unlock(code)
        assertEquals(1, restarted.items().size)
    }

    @Test
    fun ordinaryImportPostCommitFailureLocksAndRestartCleansOldAuth() {
        val dir = tmp.newFolder("post-commit-old")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode, "new", "new-secret")

        repo.beforeImportMarkerWriteForTest = { stage ->
            if (stage == "committed") throw IOException("committed marker failed")
        }
        val error = assertThrows(VaultCommittedException::class.java) { repo.importBytes(newBackup, newCode) }
        assertEquals(IMPORT_COMMITTED_MESSAGE, error.message)
        assertFalse(repo.isUnlocked())
        assertArrayEquals(newBackup, vaultFile(dir).readBytes())
        assertTrue(File(dir, "password.wrap").exists())

        val restarted = newRepo(dir)
        assertTrue(restarted.consumeRecoveredImportCommitted())
        assertFalse(restarted.hasPassword())
        assertFalse(File(dir, "password.wrap").exists())
        assertFalse(markerFile(dir).exists())
        restarted.unlock(newCode)
        assertEquals("new-secret", restarted.items().single().secret)
    }

    @Test
    fun markerDeleteFailureThenNewPasswordSurvivesRestart() {
        val dir = tmp.newFolder("marker-delete-new-pw")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val newCode = VaultCrypto.newRecoveryCode()
        repo.deleteImportMarkerForTest = { false }

        repo.importBytes(backup(newCode), newCode)
        assertTrue(repo.isUnlocked())
        assertTrue(markerFile(dir).exists())
        assertFalse(repo.hasPassword())
        assertFalse(File(dir, "password.wrap").exists())

        repo.deleteImportMarkerForTest = null
        assertTrue(repo.setInitialPasswordInOnboarding("newpass456"))
        assertTrue(repo.hasPassword())

        val restarted = newRepo(dir)
        assertFalse("收尾后标记应删除", markerFile(dir).exists())
        assertTrue("新设的密码包不能被旧标记清掉", restarted.hasPassword())
        restarted.unlockWithPassword("newpass456")
        assertTrue(restarted.isUnlocked())
    }

    @Test
    fun oldPasswordWrapUndeletableRetainsMarkerAndSaveIsRejectedUntilCleaned() {
        val dir = tmp.newFolder("old-wrap-retry")
        val pw = PasswordWrap(File(dir, "password.wrap"))
        val repo = VaultRepository(dir, null, MemoryKeyWrap(), pw)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val pwFile = File(dir, "password.wrap")
        val newCode = VaultCrypto.newRecoveryCode()
        pw.clearAndVerifyHookForTest = { /* 模拟旧密码包暂时删不掉 */ }

        repo.importBytes(backup(newCode), newCode)
        assertTrue(repo.isUnlocked())
        assertTrue(pwFile.exists())
        assertTrue(markerFile(dir).exists())

        val beforeRejectedSave = vaultFile(dir).readBytes()
        assertThrows(Exception::class.java) { repo.add("blocked", "value") }
        assertArrayEquals("收尾没成功时库文件不能变", beforeRejectedSave, vaultFile(dir).readBytes())
        assertTrue(markerFile(dir).exists())

        pw.clearAndVerifyHookForTest = null
        repo.add("after", "value")
        assertFalse(markerFile(dir).exists())
        assertFalse(pwFile.exists())
        val restarted = newRepo(dir)
        assertFalse(restarted.hasPassword())
        restarted.unlock(newCode)
        assertEquals(setOf("backup-item", "after"), restarted.items().map { it.name }.toSet())
    }

    @Test
    fun importOldWrapUndeletableThenExtraSaveThenRestartStillCleansOldWrap() {
        val dir = tmp.newFolder("old-wrap-extra-save")
        val pw = PasswordWrap(File(dir, "password.wrap"))
        val repo = VaultRepository(dir, null, MemoryKeyWrap(), pw)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val pwFile = File(dir, "password.wrap")
        val newCode = VaultCrypto.newRecoveryCode()
        pw.clearAndVerifyHookForTest = { /* 导入时旧密码包删不掉 */ }

        repo.importBytes(backup(newCode), newCode)
        assertTrue(markerFile(dir).exists())
        assertTrue(pwFile.exists())

        // 旧密码包恢复可删后用户再保存一次；库文件哈希再变化，重启后旧密码包仍必须被清掉。
        pw.clearAndVerifyHookForTest = null
        repo.add("after", "value")
        assertFalse(markerFile(dir).exists())
        assertFalse(pwFile.exists())

        val restarted = newRepo(dir)
        restarted.unlock(newCode)
        assertFalse(restarted.hasPassword())
        assertEquals(setOf("backup-item", "after"), restarted.items().map { it.name }.toSet())
    }

    @Test
    fun committedMarkerIgnoresFurtherVaultHashChangeAndStillCleansOldWrap() {
        val dir = tmp.newFolder("committed-hash-change")
        val pw = PasswordWrap(File(dir, "password.wrap"))
        val repo = VaultRepository(dir, null, MemoryKeyWrap(), pw)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val pwFile = File(dir, "password.wrap")
        val newCode = VaultCrypto.newRecoveryCode()
        pw.clearAndVerifyHookForTest = { /* 模拟旧密码包在导入时删不掉，committed 标记留下 */ }
        repo.importBytes(backup(newCode), newCode)
        assertTrue(markerFile(dir).exists())
        assertTrue(pwFile.exists())

        // 模拟标记留下后库文件哈希又变成既不是 old 也不是 new 的第三份（例如旧版本允许继续保存）。
        val thirdCode = VaultCrypto.newRecoveryCode()
        val thirdBackup = backup(thirdCode, "third", "third-secret")
        vaultFile(dir).writeBytes(thirdBackup)

        val restarted = newRepo(dir)
        assertTrue(restarted.consumeRecoveredImportCommitted())
        assertFalse("committed 标记只按旧包哈希清，不再依赖库文件哈希对得上", pwFile.exists())
        assertFalse(markerFile(dir).exists())
        restarted.unlock(thirdCode)
        assertEquals("third-secret", restarted.items().single().secret)
    }

    @Test
    fun oldBiometricWrapUndeletableKeepsMarkerAndIsRetried() {
        val dir = tmp.newFolder("old-biometric-retry")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        assertTrue(repo.canFingerprint())
        val newCode = VaultCrypto.newRecoveryCode()

        wrap.blockClear = true
        repo.importBytes(backup(newCode), newCode)
        assertTrue(markerFile(dir).exists())
        assertTrue(repo.canFingerprint())

        wrap.blockClear = false
        repo.add("after", "value")
        assertFalse(markerFile(dir).exists())
        assertFalse(repo.canFingerprint())
    }

    @Test
    fun renameFailureThenContinueSavingOldVaultKeepsOldPasswordAfterRestart() {
        val dir = tmp.newFolder("rename-fail-save")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val oldVault = vaultFile(dir).readBytes()
        val oldPw = File(dir, "password.wrap").readBytes()
        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode)

        repo.renameVaultForTest = { _, _ -> false }
        assertThrows(IOException::class.java) { repo.importBytes(newBackup, newCode) }
        assertArrayEquals(oldVault, vaultFile(dir).readBytes())
        assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())
        assertFalse(markerFile(dir).exists())

        repo.renameVaultForTest = null
        repo.add("after", "value")
        assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())

        val restarted = newRepo(dir)
        restarted.unlockWithPassword("oldpass123")
        assertEquals(setOf("old", "after"), restarted.items().map { it.name }.toSet())
        restarted.lock()
        restarted.unlock(oldCode)
        assertEquals(setOf("old", "after"), restarted.items().map { it.name }.toSet())
    }

    @Test
    fun renameFailureWithUndeletableMarkerDoesNotMisclassifyOldVaultAndSaveRecovers() {
        val dir = tmp.newFolder("rename-fail-marker")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val oldVault = vaultFile(dir).readBytes()
        val oldPw = File(dir, "password.wrap").readBytes()
        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode)

        repo.renameVaultForTest = { _, _ -> false }
        repo.deleteImportMarkerForTest = { false }
        assertThrows(IOException::class.java) { repo.importBytes(newBackup, newCode) }
        assertArrayEquals(oldVault, vaultFile(dir).readBytes())
        assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())
        assertTrue("改名失败且标记删不掉时标记应留下", markerFile(dir).exists())

        val beforeRejectedSave = vaultFile(dir).readBytes()
        assertThrows(Exception::class.java) { repo.add("blocked", "value") }
        assertArrayEquals(beforeRejectedSave, vaultFile(dir).readBytes())
        assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())
        assertTrue(markerFile(dir).exists())

        repo.renameVaultForTest = null
        repo.deleteImportMarkerForTest = null
        repo.add("after", "value")
        assertFalse(markerFile(dir).exists())
        assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())

        val restarted = newRepo(dir)
        restarted.unlockWithPassword("oldpass123")
        assertEquals(setOf("old", "after"), restarted.items().map { it.name }.toSet())
    }

    @Test
    fun corruptAndEmptyVaultIsNotExportedOrUploadedAndSyncFails() {
        val dir = tmp.newFolder("bad-export")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("safe", "secret")
        val goodBytes = repo.exportBytes()
        val goodBlob = String(goodBytes, Charsets.UTF_8)
        val file = vaultFile(dir)
        val variants = listOf(
            ByteArray(0),
            goodBytes.copyOf(goodBytes.size / 2),
            "{bad json".toByteArray(Charsets.UTF_8),
            tamperedCiphertext(goodBlob),
        )

        variants.forEachIndexed { index, bad ->
            file.writeBytes(bad)
            assertThrows("variant $index exportIfUnlocked", VaultFileCorruptedException::class.java) {
                repo.exportIfUnlocked()
            }
            assertThrows("variant $index exportBytes", VaultFileCorruptedException::class.java) {
                repo.exportBytes()
            }
            val remote = FakeRemote(goodBlob, rev = 1L)
            val markers = MemoryVaultReplaceMarkers()
            val syncer = VaultSyncer(repo, markers)

            assertTrue("variant $index pull", syncer.pull("gw", remote) is SyncResult.Failed)
            assertTrue("variant $index push", syncer.push("gw", remote) is SyncResult.Failed)
            val token = repo.vaultReplaceToken()
            markers.markPending("gw", token)
            assertTrue(
                "variant $index overwrite",
                syncer.overwriteRemote("gw", remote, token, token) is SyncResult.Failed,
            )
            assertEquals("variant $index broker blob", goodBlob, remote.blob)
            assertEquals("variant $index upload count", 0, remote.uploads)
            assertFalse("variant $index 不应产生覆盖标记以外的状态变化", remote.blob == null)
            file.writeBytes(goodBytes)
        }
    }

    @Test
    fun oldVersionVaultUpgradeOpensSavesAndReopensWithRecovery() {
        val src = tmp.newFolder("upgrade-src")
        val code = VaultCrypto.newRecoveryCode()
        val oldRepo = newRepo(src)
        oldRepo.create(code, sealBiometric = false)
        oldRepo.setInitialPasswordInOnboarding("oldpass123")
        oldRepo.add("one", "1")
        val oldVault = oldRepo.exportBytes()
        val oldWrap = File(src, "password.wrap").readBytes()

        val upgradedDir = tmp.newFolder("upgrade-dst")
        File(upgradedDir, "vault.eu1").writeBytes(oldVault)
        File(upgradedDir, "password.wrap").writeBytes(oldWrap)
        val upgraded = newRepo(upgradedDir)
        upgraded.unlockWithPassword("oldpass123")
        upgraded.add("two", "2")
        upgraded.lock()
        upgraded.unlock(code)
        assertEquals(setOf("one", "two"), upgraded.items().map { it.name }.toSet())
    }

    @Test
    fun missingVaultNewCreateDoesNotOverwriteGatewayUntilConfirmed() {
        val dir = tmp.newFolder("missing-sync")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.add("old", "secret")
        val oldBlob = String(repo.exportBytes(), Charsets.UTF_8)
        val markers = MemoryVaultReplaceMarkers()
        val syncer = VaultSyncer(repo, markers)
        val remote = FakeRemote(oldBlob, rev = 1L)

        assertTrue(vaultFile(dir).delete())
        repo.lock()
        assertFalse(repo.exists())
        val newCode = VaultCrypto.newRecoveryCode()
        repo.create(newCode, sealBiometric = false)
        assertTrue(repo.exists())

        assertEquals(SyncResult.OverwriteRequired, syncer.pull("gw", remote))
        assertEquals(oldBlob, remote.blob)
        assertEquals(0, remote.uploads)
        assertNotNull(markers.pendingToken("gw"))

        // 没经过正确覆盖确认（标记对不上）时依然不能上传覆盖网关旧库。
        val wrong = syncer.overwriteRemote("gw", remote, repo.vaultReplaceToken(), "stale-marker")
        assertEquals(SyncResult.OverwriteRequired, wrong)
        assertEquals(oldBlob, remote.blob)
        assertEquals(0, remote.uploads)
    }
    @Test
    fun replaceFailsWhenStagedFileVanishesBeforeRenameAndOldVaultStaysIntact() {
        // 守住改名替换必须是原子的：若改成「先删旧文件再写」，这里删掉临时文件后旧库会消失或变空。
        val dir = tmp.newFolder("replace-missing-tmp")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("first", "value")
        val file = vaultFile(dir)
        val before = file.readBytes()

        repo.beforeVaultReplaceForTest = {
            dir.listFiles().orEmpty()
                .filter { it.isFile && it.name.startsWith("vault.eu1.") && it.name.endsWith(".tmp") }
                .forEach { assertTrue(it.delete()) }
        }
        assertThrows(IOException::class.java) { repo.add("second", "value2") }
        assertArrayEquals("改名失败时旧库必须一个字节不变", before, file.readBytes())
        assertNoTemps(dir)

        repo.beforeVaultReplaceForTest = null
        val restarted = newRepo(dir)
        restarted.unlock(code)
        assertEquals(listOf("first"), restarted.items().map { it.name })
    }

    @Test
    fun renameFailureThenRestartKeepsOldPasswordWrapAndOldPasswordWorks() {
        val dir = tmp.newFolder("rename-fail-restart")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val oldVault = vaultFile(dir).readBytes()
        val oldPw = File(dir, "password.wrap").readBytes()
        val newCode = VaultCrypto.newRecoveryCode()

        repo.renameVaultForTest = { _, _ -> false }
        assertThrows(IOException::class.java) { repo.importBytes(backup(newCode), newCode) }
        assertArrayEquals(oldVault, vaultFile(dir).readBytes())
        assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())
        assertFalse(markerFile(dir).exists())

        val restarted = newRepo(dir, wrap)
        assertTrue(restarted.hasPassword())
        assertTrue(restarted.canFingerprint())
        restarted.unlockWithPassword("oldpass123")
        assertEquals(listOf("old"), restarted.items().map { it.name })
    }

    @Test
    fun corruptVaultWithPasswordOrFingerprintReportsCorruptedNotMismatch() {
        val dir = tmp.newFolder("corrupt-pw-fp")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val good = repo.exportBytes()
        val goodObj = JSONObject(String(good, Charsets.UTF_8))
        val variants = listOf(
            "empty" to ByteArray(0),
            "truncated" to good.copyOf(good.size / 2),
            "bad-json" to "{broken json".toByteArray(Charsets.UTF_8),
            "missing-salt" to JSONObject(String(good, Charsets.UTF_8)).apply { remove("salt") }
                .toString().toByteArray(Charsets.UTF_8),
            "blank-ciphertext" to goodObj.put("ciphertext", "   ").toString().toByteArray(Charsets.UTF_8),
        )
        variants.forEach { (label, bad) ->
            vaultFile(dir).writeBytes(bad)
            repo.lock()
            val pwErr = assertThrows(VaultFileCorruptedException::class.java) {
                repo.unlockWithPassword("oldpass123")
            }
            assertEquals("$label 密码解锁坏文件提示", VAULT_FILE_CORRUPTED, pwErr.message)
            val fpErr = assertThrows(VaultFileCorruptedException::class.java) {
                repo.unlockWithFingerprint()
            }
            assertEquals("$label 指纹解锁坏文件提示", VAULT_FILE_CORRUPTED, fpErr.message)
            assertArrayEquals("$label 原文件不能变", bad, vaultFile(dir).readBytes())
        }
        vaultFile(dir).writeBytes(good)
        repo.unlockWithPassword("oldpass123")
        assertTrue(repo.isUnlocked())
    }

    @Test
    fun wrongRecoveryCodeOnUnlockAndImportUsesNeutralChineseMessage() {
        val dir = tmp.newFolder("wrong-code-msg")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("keep", "secret")
        val before = vaultFile(dir).readBytes()
        repo.lock()

        val wrongCode = VaultCrypto.newRecoveryCode()
        val unlockErr = assertThrows(IllegalArgumentException::class.java) { repo.unlock(wrongCode) }
        assertEquals(RECOVERY_OR_CORRUPT_MESSAGE, unlockErr.message)
        assertFalse(unlockErr.message.orEmpty().contains("损坏") && !unlockErr.message.orEmpty().contains("恢复码不对"))

        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode)
        val importErr = assertThrows(IllegalArgumentException::class.java) {
            repo.importBytes(newBackup, wrongCode)
        }
        assertEquals(IMPORT_RECOVERY_OR_CORRUPT_MESSAGE, importErr.message)
        assertFalse(importErr.message.orEmpty().contains("mac check"))
        assertFalse(importErr.message.orEmpty().contains("GCM"))
        assertArrayEquals(before, vaultFile(dir).readBytes())
        repo.unlock(code)
        assertEquals("secret", repo.items().single().secret)
    }

    @Test
    fun importRejectsEmptyOrBlankSaltBeforeReplacingGoodVault() {
        val dir = tmp.newFolder("blank-salt-import")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val oldVault = vaultFile(dir).readBytes()
        val oldPw = File(dir, "password.wrap").readBytes()

        val newCode = VaultCrypto.newRecoveryCode()
        val goodBackup = backup(newCode)
        listOf("", "   ").forEach { badSalt ->
            assertThrows(VaultFileCorruptedException::class.java) {
                repo.importBytes(withSalt(goodBackup, badSalt), newCode)
            }
            assertArrayEquals(oldVault, vaultFile(dir).readBytes())
            assertArrayEquals(oldPw, File(dir, "password.wrap").readBytes())
            assertFalse(markerFile(dir).exists())
        }
        val restarted = newRepo(dir)
        restarted.unlock(oldCode)
        assertEquals("old-secret", restarted.items().single().secret)
    }

    @Test
    fun createRefusesExistingVaultInAllFourScenarios() {
        // 1) 直接对已有库新建
        val dir = tmp.newFolder("create-existing")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.add("keep", "secret")
        val before = vaultFile(dir).readBytes()
        val err = assertThrows(IllegalStateException::class.java) { repo.create(VaultCrypto.newRecoveryCode()) }
        assertEquals(VAULT_ALREADY_EXISTS_MESSAGE, err.message)
        assertArrayEquals(before, vaultFile(dir).readBytes())

        // 2) 两个窗口先后新建
        val secondWindow = newRepo(dir)
        assertThrows(IllegalStateException::class.java) { secondWindow.create(VaultCrypto.newRecoveryCode()) }
        assertArrayEquals(before, vaultFile(dir).readBytes())

        // 3) 导入已改名但收尾没跑完又新建
        val newCode = VaultCrypto.newRecoveryCode()
        val importedBytes = backup(newCode)
        repo.beforeImportMarkerWriteForTest = { stage -> if (stage == "committed") throw IOException("marker full") }
        assertThrows(VaultCommittedException::class.java) { repo.importBytes(importedBytes, newCode) }
        assertTrue(markerFile(dir).exists())
        assertThrows(IllegalStateException::class.java) { repo.create(VaultCrypto.newRecoveryCode()) }
        assertArrayEquals(importedBytes, vaultFile(dir).readBytes())

        // 4) 判断无库后文件又出现
        val freshDir = tmp.newFolder("create-appeared")
        val appearedCode = VaultCrypto.newRecoveryCode()
        val appearedBytes = backup(appearedCode)
        vaultFile(freshDir).writeBytes(appearedBytes)
        val freshRepo = newRepo(freshDir)
        assertThrows(IllegalStateException::class.java) { freshRepo.create(VaultCrypto.newRecoveryCode()) }
        assertArrayEquals(appearedBytes, vaultFile(freshDir).readBytes())
        freshRepo.unlock(appearedCode)
        assertEquals(1, freshRepo.items().size)
    }

    @Test
    fun importingSameBackupAgainKeepsOldCredentials() {
        val dir = tmp.newFolder("same-backup-again")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("item", "secret")
        val same = repo.exportBytes()

        repo.importBytes(same, code)
        assertFalse(markerFile(dir).exists())
        assertTrue("同一份库重复导入必须保留密码包", repo.hasPassword())
        assertTrue("同一份库重复导入必须保留指纹包", repo.canFingerprint())
        repo.lock()
        val restarted = newRepo(dir, wrap)
        restarted.unlockWithPassword("oldpass123")
        assertEquals(setOf("item"), restarted.items().map { it.name }.toSet())
    }

    @Test
    fun pendingMarkerWithUnknownHashesLeavesCredentialsUntouched() {
        val dir = tmp.newFolder("unknown-hashes")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val newCode = VaultCrypto.newRecoveryCode()

        repo.renameVaultForTest = { _, _ -> false }
        repo.deleteImportMarkerForTest = { false }
        assertThrows(IOException::class.java) { repo.importBytes(backup(newCode), newCode) }
        assertTrue(markerFile(dir).exists())
        assertTrue(File(dir, "password.wrap").exists())

        val thirdCode = VaultCrypto.newRecoveryCode()
        vaultFile(dir).writeBytes(backup(thirdCode, "third", "third-secret"))
        val restarted = newRepo(dir, wrap)
        assertFalse("新旧哈希都对不上时只删标记", markerFile(dir).exists())
        assertTrue("不能动密码包", File(dir, "password.wrap").exists())
        assertTrue("不能动指纹包", wrap.hasWrap())
        restarted.unlock(thirdCode)
        assertEquals("third-secret", restarted.items().single().secret)
    }

    @Test
    fun importTailFailureAfterCommitLocksMemory() {
        val dir = tmp.newFolder("import-tail")
        val repo = newRepo(dir)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.add("old", "old-secret")
        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode, "new", "new-secret")

        repo.onSaved = { throw IOException("tail failed") }
        val err = assertThrows(VaultImportCommittedException::class.java) { repo.importBytes(newBackup, newCode) }
        assertEquals(IMPORT_COMMITTED_MESSAGE, err.message)
        assertFalse("导入尾部失败必须锁库", repo.isUnlocked())
        assertArrayEquals(newBackup, vaultFile(dir).readBytes())
        repo.onSaved = null
        val restarted = newRepo(dir)
        restarted.unlock(newCode)
        assertEquals("new-secret", restarted.items().single().secret)
    }

    @Test
    fun committedMarkerWriteFailureOldPasswordReportsMismatchThenRecoveryCleansAndSyncsBlankWrap() {
        val dir = tmp.newFolder("committed-fail-password")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val newCode = VaultCrypto.newRecoveryCode()
        val newBackup = backup(newCode, "new", "new-secret")

        repo.beforeImportMarkerWriteForTest = { stage ->
            if (stage == "committed") throw IOException("committed marker failed")
        }
        assertThrows(VaultCommittedException::class.java) { repo.importBytes(newBackup, newCode) }
        assertFalse(repo.isUnlocked())
        assertTrue(markerFile(dir).exists())
        assertTrue(File(dir, "password.wrap").exists())

        val err = assertThrows(IllegalArgumentException::class.java) { repo.unlockWithPassword("oldpass123") }
        assertEquals(WRAP_UNLOCK_MISMATCH_MESSAGE, err.message)
        assertFalse(err.message.orEmpty().contains("损坏"))
        assertFalse("收尾应清掉旧密码包", File(dir, "password.wrap").exists())
        assertFalse("收尾应清掉旧指纹包", wrap.hasWrap())
        assertFalse(markerFile(dir).exists())
        assertFalse(repo.hasPassword())

        repo.unlock(newCode)
        assertEquals("new-secret", repo.items().single().secret)

        // 空网关：同步上传的密码包必须为空。
        val emptyRemote = FakeRemote(null)
        val syncer = VaultSyncer(repo, MemoryVaultReplaceMarkers())
        syncer.pull("gw", emptyRemote)
        assertEquals(1, emptyRemote.uploads)
        assertEquals("", emptyRemote.lastUploadWrap)
        assertTrue(emptyRemote.lastUploadBlob.orEmpty().isNotBlank())

        // 网关已有正确密码包：不能被本机电量/旧包覆盖。
        val correctWrap = "{\"correct\":\"remote-wrap\"}"
        val remoteBlob = String(repo.exportBytes(), Charsets.UTF_8)
        val existingRemote = FakeRemote(remoteBlob, wrap = correctWrap, rev = 1L)
        val syncer2 = VaultSyncer(repo, MemoryVaultReplaceMarkers())
        syncer2.pull("gw", existingRemote)
        assertEquals("网关已有正确密码包时保持不变", correctWrap, existingRemote.wrap)
        assertEquals("无需上传时不要覆盖网关", 0, existingRemote.uploads)
    }

    @Test
    fun committedMarkerWriteFailureFingerprintReportsMismatchNotCorrupted() {
        val dir = tmp.newFolder("committed-fail-fingerprint")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        val newCode = VaultCrypto.newRecoveryCode()
        repo.beforeImportMarkerWriteForTest = { stage ->
            if (stage == "committed") throw IOException("committed marker failed")
        }
        assertThrows(VaultCommittedException::class.java) { repo.importBytes(backup(newCode), newCode) }
        assertFalse(repo.isUnlocked())

        val err = assertThrows(IllegalArgumentException::class.java) { repo.unlockWithFingerprint() }
        assertEquals(WRAP_UNLOCK_MISMATCH_MESSAGE, err.message)
        assertFalse(err.message.orEmpty().contains("损坏"))
        repo.unlock(newCode)
        assertEquals("backup-secret", repo.items().single().secret)
        assertFalse(wrap.hasWrap())
    }

    @Test
    fun syncFinalizesCommittedMarkerSuppressesOldWrapAndUploadsBlankToEmptyGateway() {
        val dir = tmp.newFolder("sync-finalize")
        val pw = PasswordWrap(File(dir, "password.wrap"))
        val repo = VaultRepository(dir, null, MemoryKeyWrap(), pw)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val pwFile = File(dir, "password.wrap")
        val newCode = VaultCrypto.newRecoveryCode()
        pw.clearAndVerifyHookForTest = { /* 导入时旧密码包删不掉 */ }

        repo.importBytes(backup(newCode), newCode)
        assertTrue(repo.isUnlocked())
        assertTrue("旧包没删掉时标记保留", markerFile(dir).exists())
        assertTrue(pwFile.exists())
        assertFalse(repo.hasPassword() && repo.passwordWrapJson().isNotBlank())
        assertEquals("标记未清完时导出不能带密码包", "", repo.passwordWrapJson())
        assertEquals("标记未清完时导出不能带密码包", "", repo.exportIfUnlocked()!!.wrap)

        pw.clearAndVerifyHookForTest = null
        val remote = FakeRemote(null)
        val syncer = VaultSyncer(repo, MemoryVaultReplaceMarkers())
        syncer.pull("gw", remote)
        assertFalse("同步前应顺带收尾并删掉标记", markerFile(dir).exists())
        assertFalse("同步前应清掉旧密码包", pwFile.exists())
        assertFalse(repo.hasPassword())
        assertEquals("传空网关的密码包为空", "", remote.lastUploadWrap)
    }

    @Test
    fun legacyVaultMissingVaultIdWriteFailureStillOpensAndRetriesNextSave() {
        val dir = tmp.newFolder("legacy-no-id")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("legacy", "secret")

        val parsed = VaultCodec.parseFile(vaultFile(dir).readText())
        val recovery = VaultCrypto.normalizeRecovery(code)
        val key = try {
            VaultCrypto.deriveKey(recovery, VaultCrypto.unb64(parsed.salt), parsed.ops, parsed.memKiB)
        } finally {
            recovery.fill(0)
        }
        val plain = VaultCrypto.decryptVault(key, VaultCrypto.unb64(parsed.nonce), VaultCrypto.unb64(parsed.ciphertext))
        val noId = VaultCodec.decodePlain(String(plain, Charsets.UTF_8), strict = false).copy(vaultId = "")
        plain.fill(0)
        val (nonce, ct) = VaultCrypto.encryptVault(key, VaultCodec.encodePlain(noId).toByteArray(Charsets.UTF_8))
        key.fill(0)
        vaultFile(dir).writeBytes(
            VaultCodec.encodeFile(parsed.salt, VaultCrypto.b64(nonce), VaultCrypto.b64(ct), parsed.ops, parsed.memKiB)
                .toByteArray(Charsets.UTF_8),
        )

        val restarted = newRepo(dir)
        restarted.writeStagedVaultForTest = { _, _ -> throw IOException("disk full") }
        restarted.unlock(code)
        assertTrue("补 vault_id 写盘失败也要照常打开", restarted.isUnlocked())
        assertEquals(listOf("legacy"), restarted.items().map { it.name })

        restarted.writeStagedVaultForTest = null
        restarted.add("after", "value")
        val reopened = newRepo(dir)
        reopened.unlock(code)
        assertEquals(setOf("legacy", "after"), reopened.items().map { it.name }.toSet())
    }

    @Test
    fun outOfMemoryDuringUnlockAndImportIsNotReportedAsCorrupted() {
        val dir = tmp.newFolder("oom")
        val repo = newRepo(dir)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("keep", "secret")
        val before = vaultFile(dir).readBytes()
        repo.lock()

        repo.beforeVaultDecryptForTest = { throw OutOfMemoryError("oom") }
        assertThrows(OutOfMemoryError::class.java) { repo.unlock(code) }
        assertFalse(repo.isUnlocked())
        val newCode = VaultCrypto.newRecoveryCode()
        assertThrows(OutOfMemoryError::class.java) { repo.importBytes(backup(newCode), newCode) }
        assertArrayEquals(before, vaultFile(dir).readBytes())
        assertFalse(markerFile(dir).exists())

        repo.beforeVaultDecryptForTest = null
        repo.unlock(code)
        assertEquals("secret", repo.items().single().secret)
    }

    @Test
    fun corruptMarkerContentIsQuarantinedSaveAllowedAndWrapsUntouched() {
        val badContents = listOf(
            "bad-json" to "{broken json",
            "missing-field" to JSONObject().put("v", 1).put("state", "pending").toString(),
            "bad-state" to markerJson("weird", "none", "none", "none", "none"),
        )
        badContents.forEach { (label, bad) ->
            val dir = tmp.newFolder("bad-marker-$label")
            val wrap = MemoryKeyWrap()
            val repo = newRepo(dir, wrap)
            val code = VaultCrypto.newRecoveryCode()
            repo.create(code, sealBiometric = true)
            repo.setInitialPasswordInOnboarding("oldpass123")
            val pwFile = File(dir, "password.wrap")
            val pwBefore = pwFile.readBytes()
            markerFile(dir).writeText(bad)

            val restarted = newRepo(dir, wrap)
            assertFalse("$label 坏标记应被改名移走", markerFile(dir).exists())
            assertQuarantinedMarker(dir)
            assertTrue("$label 不能自动清密码包", pwFile.exists())
            assertArrayEquals("$label 密码包字节不动", pwBefore, pwFile.readBytes())
            assertTrue("$label 不能自动清指纹包", wrap.hasWrap())

            restarted.unlock(code)
            assertEquals("$label 隔离后不能外传密码包", "", restarted.passwordWrapJson())
            restarted.add("after", "value")
            assertEquals(listOf("after"), restarted.items().map { it.name })
            assertTrue("$label 保存后密码包仍在", pwFile.exists())
            assertTrue("$label 隔离文件保留供排查", dir.listFiles().orEmpty().any {
                it.isFile && it.name.startsWith("vault.import.pending.quarantine-")
            })
        }
    }

    @Test
    fun corruptMarkerQuarantineFailureStillAllowsSaveAndKeepsWraps() {
        val dir = tmp.newFolder("bad-marker-qfail")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val pwFile = File(dir, "password.wrap")
        markerFile(dir).writeText("{broken json")
        repo.quarantineImportMarkerForTest = { _, _ -> false }

        repo.add("after", "value")
        assertTrue("隔离失败也放行保存", repo.isUnlocked())
        assertEquals(listOf("after"), repo.items().map { it.name })
        assertTrue(markerFile(dir).exists())
        assertTrue("不自动清密码包", pwFile.exists())
        assertTrue("不自动清指纹包", wrap.hasWrap())
        assertEquals("", repo.passwordWrapJson())
    }

    @Test
    fun unreadableMarkerIsKeptRetriedAndDoesNotClearWraps() {
        val dir = tmp.newFolder("unreadable-marker")
        val wrap = MemoryKeyWrap()
        val repo = newRepo(dir, wrap)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("first", "v")
        val pwFile = File(dir, "password.wrap")
        val pwBefore = pwFile.readBytes()
        val newHash = sha256Hex(backup(VaultCrypto.newRecoveryCode()))
        // 用同名目录让 readText 抛 IOException：模拟标记暂时读不出（内容可能是有效的 committed 标记），
        // 启动、解锁、保存都必须保留它，不删也不清密码包/指纹包。
        assertTrue(markerFile(dir).mkdirs())

        val restarted = newRepo(dir, wrap)
        assertTrue("读不出的标记不能删", markerFile(dir).exists())
        assertTrue(pwFile.exists())
        assertTrue(wrap.hasWrap())
        restarted.unlock(code)
        assertEquals("", restarted.passwordWrapJson())
        restarted.add("after", "value")
        assertTrue("读不出也放行保存", restarted.isUnlocked())
        assertTrue("保存后标记仍保留待下次重试", markerFile(dir).exists())
        assertTrue("不自动清密码包", pwFile.exists())
        assertArrayEquals("密码包字节不动", pwBefore, pwFile.readBytes())
        assertTrue("不自动清指纹包", wrap.hasWrap())

        // 换成有效 pending 标记（old == 当前库）但读取仍失败：保存继续放行、标记继续保留。
        assertTrue(markerFile(dir).delete())
        markerFile(dir).writeText(
            markerJson("pending", sha256Hex(vaultFile(dir).readBytes()), newHash, sha256Hex(pwBefore), "wrap-digest"),
        )
        restarted.readImportMarkerForTest = { throw IOException("io read failed") }
        restarted.add("again", "value2")
        assertTrue("读不出也放行保存", restarted.isUnlocked())
        assertTrue("保存后标记仍保留待下次重试", markerFile(dir).exists())
        assertTrue("不自动清密码包", pwFile.exists())
        assertTrue("不自动清指纹包", wrap.hasWrap())
        assertEquals("", restarted.passwordWrapJson())

        // 读恢复后按 pending old 收尾：只删标记，旧密码包/指纹包保留。
        restarted.readImportMarkerForTest = null
        restarted.add("third", "value3")
        assertFalse("读恢复后按 pending old 只删标记", markerFile(dir).exists())
        assertTrue("旧密码包必须保留", pwFile.exists())
        assertTrue(wrap.hasWrap())
    }

    @Test
    fun oldPasswordFromPreviousVaultCanResetPasswordAfterRecoveryUnlock() {
        val dir = tmp.newFolder("reset-pw-after-recovery")
        val pw = PasswordWrap(File(dir, "password.wrap"))
        val repo = VaultRepository(dir, null, MemoryKeyWrap(), pw)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding("oldpass123")
        val pwFile = File(dir, "password.wrap")
        val newCode = VaultCrypto.newRecoveryCode()
        pw.clearAndVerifyHookForTest = { /* 旧密码包删不掉，留在新库旁边 */ }

        repo.importBytes(backup(newCode), newCode)
        assertTrue(repo.isUnlocked())
        assertTrue(pwFile.exists())
        assertTrue(markerFile(dir).exists())

        repo.lock()
        val mismatch = assertThrows(IllegalArgumentException::class.java) { repo.unlockWithPassword("oldpass123") }
        assertEquals(WRAP_UNLOCK_MISMATCH_MESSAGE, mismatch.message)
        assertFalse(mismatch.message.orEmpty().contains("损坏"))

        repo.unlock(newCode)
        assertTrue(
            "旧密码能解包但钥匙与恢复码打开的库不同时，允许重设为当前库密码",
            repo.changePasswordWithOldPassword("oldpass123", "newpass456"),
        )
        assertTrue(repo.hasPassword())
        assertTrue(repo.verifyPassword("newpass456"))
        assertFalse(repo.verifyPassword("oldpass123"))

        pw.clearAndVerifyHookForTest = null
        val restarted = newRepo(dir)
        assertFalse("committed 标记收尾后删除", markerFile(dir).exists())
        assertTrue("新密码包哈希已变，不能被旧标记清掉", restarted.hasPassword())
        restarted.unlockWithPassword("newpass456")
        assertEquals("backup-secret", restarted.items().single().secret)
    }

}
