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
        override fun fetch(sinceRev: Long?): VaultPull {
            val current = blob ?: return VaultPull.Missing
            if (sinceRev != null && sinceRev == rev) return VaultPull.NotModified
            return VaultPull.Fetched(current, wrap, rev)
        }

        override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush {
            uploads++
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
}
