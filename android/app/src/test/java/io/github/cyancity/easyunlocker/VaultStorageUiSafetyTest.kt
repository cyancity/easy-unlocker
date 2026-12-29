package io.github.cyancity.easyunlocker

import android.app.Application
import android.content.Context
import android.os.Looper
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import io.github.cyancity.easyunlocker.data.DeviceCredentialStatus
import io.github.cyancity.easyunlocker.data.IMPORT_COMMITTED_MESSAGE
import io.github.cyancity.easyunlocker.data.IMPORT_RECOVERY_OR_CORRUPT_MESSAGE
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PairingStore
import io.github.cyancity.easyunlocker.data.RECOVERY_OR_CORRUPT_MESSAGE
import io.github.cyancity.easyunlocker.data.VAULT_FILE_CORRUPTED
import io.github.cyancity.easyunlocker.data.VaultCommittedException
import io.github.cyancity.easyunlocker.data.VaultRepository
import io.github.cyancity.easyunlocker.data.WRAP_UNLOCK_MISMATCH_MESSAGE
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.File
import java.io.IOException

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class VaultStorageUiSafetyTest {
    private lateinit var app: Application

    private class FakeKeyWrap : VaultKeyWrap {
        private var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) { wrapped = vaultKey.copyOf() }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
        override fun clear() { wrapped = null }
    }

    @Before
    fun setUp() {
        app = RuntimeEnvironment.getApplication()
        cleanAppState()
    }

    private fun cleanAppState() {
        VaultSession.resetForTests()
        app.filesDir.listFiles().orEmpty().forEach { f ->
            if (f.isFile && (
                    f.name == "vault.eu1" ||
                        f.name == "password.wrap" ||
                        f.name == "vault.wrap" ||
                        f.name == "pairings.json" ||
                        f.name == "vault.import.pending" ||
                        f.name.startsWith("vault.import.pending.quarantine-") ||
                        f.name.endsWith(".tmp")
                    )
            ) {
                f.delete()
            }
        }
        app.getSharedPreferences("easy_unlocker", Context.MODE_PRIVATE).edit().clear().commit()
    }

    private fun newVm(): AppViewModel = AppViewModel(app).apply {
        usableBiometric = { false }
        usableDeviceCredential = { false }
        deviceCredentialStatus = { DeviceCredentialStatus.NOT_SET_UP }
        pushVaultOverrideForTest = {}
    }

    /** 把 VaultSession 里的仓库换成带内存指纹封存的实例，便于在 Robolectric 里测密码/指纹解锁提示。 */
    private fun installSessionRepo(wrap: VaultKeyWrap = FakeKeyWrap()): VaultRepository {
        val dir = app.filesDir
        val repo = VaultRepository(dir, null, wrap, PasswordWrap(File(dir, "password.wrap")))
        val field = VaultSession::class.java.getDeclaredField("repo").apply { isAccessible = true }
        field.set(VaultSession, repo)
        return repo
    }

    private fun awaitUntil(what: String, timeoutMs: Long = 60_000, cond: () -> Boolean) {
        val end = System.currentTimeMillis() + timeoutMs
        while (System.currentTimeMillis() < end) {
            shadowOf(Looper.getMainLooper()).idle()
            if (cond()) return
            Thread.sleep(20)
        }
        shadowOf(Looper.getMainLooper()).idle()
        assertTrue("等不到：$what", cond())
    }

    private fun tempBackup(code: String): ByteArray {
        val dir = File(app.cacheDir, "backup-src-${System.nanoTime()}").apply { mkdirs() }
        val repo = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")))
        repo.create(code, sealBiometric = false)
        repo.add("from-backup", "backup-secret")
        return repo.exportBytes()
    }

    @Test
    fun corruptVaultShowsDedicatedMessageStaysOnUnlockAndLeavesBytesUntouched() {
        val variants: List<Pair<String, (ByteArray) -> ByteArray>> = listOf(
            "empty" to { _ -> ByteArray(0) },
            "truncated" to { good -> good.copyOf(good.size / 2) },
            "bad-json" to { _ -> "{broken json".toByteArray(Charsets.UTF_8) },
        )
        variants.forEach { (label, corrupt) ->
            cleanAppState()
            val repo = VaultSession.repo(app)
            val code = VaultCrypto.newRecoveryCode()
            repo.create(code, sealBiometric = false)
            repo.add("safe", "secret")
            repo.lock()
            val vault = File(app.filesDir, "vault.eu1")
            val good = vault.readBytes()
            val bad = corrupt(good)
            vault.writeBytes(bad)

            val vm = newVm()
            assertEquals("$label 应停在解锁页", Screen.Unlock, vm.state.value.screen)
            vm.unlock(code)
            awaitUntil("$label 损坏提示") {
                vm.state.value.toast == VAULT_FILE_CORRUPTED && !vm.state.value.loading
            }
            assertEquals("$label 界面提示", VAULT_FILE_CORRUPTED, vm.state.value.message)
            assertFalse("$label 不能说恢复码不对", vm.state.value.toast.contains("恢复码不对"))
            assertEquals("$label 仍停在解锁页", Screen.Unlock, vm.state.value.screen)
            assertArrayEquals("$label 原文件一个字节都不能变", bad, vault.readBytes())
        }
    }

    @Test
    fun postCommitImportFailureLocksUiAndShowsCommittedMessageNotImportFailed() {
        val oldCode = VaultCrypto.newRecoveryCode()
        val diskRepo = VaultSession.repo(app)
        diskRepo.create(oldCode, sealBiometric = false)
        diskRepo.add("old", "old-secret")
        val newCode = VaultCrypto.newRecoveryCode()
        val backup = tempBackup(newCode)
        val committedBytes = backup.copyOf()

        val repo = VaultSession.repo(app)
        repo.beforeImportMarkerWriteForTest = { stage ->
            if (stage == "committed") throw IOException("committed marker failed")
        }
        val vm = newVm()
        vm.onVaultBackupPicked(backup)
        assertTrue(vm.state.value.vaultImportPrompt)
        vm.confirmVaultImport(newCode)

        awaitUntil("提交后出错提示") {
            vm.state.value.toast == IMPORT_COMMITTED_MESSAGE && !vm.state.value.loading
        }
        assertEquals(IMPORT_COMMITTED_MESSAGE, vm.state.value.message)
        assertFalse(vm.state.value.toast.contains("导入失败"))
        assertEquals(Screen.Unlock, vm.state.value.screen)
        assertFalse(vm.state.value.vaultImportPrompt)
        assertFalse(vm.state.value.vaultOverwritePrompt)
        assertFalse("提交后出错必须锁库", repo.isUnlocked())
        assertArrayEquals("新库已落盘", committedBytes, File(app.filesDir, "vault.eu1").readBytes())
        assertTrue(File(app.filesDir, "vault.import.pending").exists())
    }

    @Test
    fun missingVaultOpensSetupWithoutCreatingAnything() {
        val vm = newVm()
        val repo = VaultSession.repo(app)
        assertFalse(repo.exists())
        assertEquals(Screen.Setup, vm.state.value.screen)
        assertTrue(vm.state.value.recoveryPreview.isNotBlank())
        assertFalse(File(app.filesDir, "vault.eu1").exists())
    }

    @Test
    fun recoveredCommittedImportOnStartupMarksGatewaysPending() {
        val pairing = Pairing(
            id = "gw-1",
            name = "测试网关",
            url = "https://gw.example",
            deviceToken = "token",
        )
        PairingStore(app).save(listOf(pairing))
        Prefs(app).activePairingId = pairing.id

        val oldCode = VaultCrypto.newRecoveryCode()
        val newCode = VaultCrypto.newRecoveryCode()
        val backup = tempBackup(newCode)
        val diskRepo = VaultSession.repo(app)
        diskRepo.create(oldCode, sealBiometric = false)
        diskRepo.setInitialPasswordInOnboarding("oldpass123")
        diskRepo.deleteImportMarkerForTest = { false }
        diskRepo.importBytes(backup, newCode)
        assertTrue(File(app.filesDir, "vault.import.pending").exists())
        diskRepo.deleteImportMarkerForTest = null

        // 模拟进程重启：仓库重新构造时从 committed 标记恢复并补给 ViewModel 一次性标志。
        VaultSession.resetForTests()
        val vm = newVm()
        val repo = VaultSession.repo(app)
        val remoteKey = "gw-1|https://gw.example"
        val pending = PrefsVaultReplaceMarkers(app).pendingToken(remoteKey)
        assertNotNull("启动恢复后应补记网关待确认标记", pending)
        assertEquals(repo.vaultReplaceToken(), pending)
        assertTrue(vm.state.value.vaultOverwriteAvailable)
        assertFalse(File(app.filesDir, "vault.import.pending").exists())
        assertFalse(repo.consumeRecoveredImportCommitted())
    }
    @Test
    fun corruptVaultWithPasswordAndFingerprintShowsCorruptedMessage() {
        val corruptions: List<Pair<String, (ByteArray) -> ByteArray>> = listOf(
            "empty" to { _ -> ByteArray(0) },
            "truncated" to { good -> good.copyOf(good.size / 2) },
            "bad-json" to { _ -> "{broken json".toByteArray(Charsets.UTF_8) },
        )
        corruptions.forEach { (label, corrupt) ->
            cleanAppState()
            val wrap = FakeKeyWrap()
            val repo = installSessionRepo(wrap)
            val code = VaultCrypto.newRecoveryCode()
            repo.create(code, sealBiometric = true)
            repo.setInitialPasswordInOnboarding("oldpass123")
            repo.add("safe", "secret")
            repo.lock()
            val vault = File(app.filesDir, "vault.eu1")
            val good = vault.readBytes()
            val bad = corrupt(good)
            vault.writeBytes(bad)

            val pwVm = newVm()
            assertEquals("$label 密码解锁应停在解锁页", Screen.Unlock, pwVm.state.value.screen)
            pwVm.unlockWithPassword("oldpass123")
            awaitUntil("$label 密码坏文件提示") {
                pwVm.state.value.toast == VAULT_FILE_CORRUPTED && !pwVm.state.value.loading
            }
            assertEquals("$label 密码提示", VAULT_FILE_CORRUPTED, pwVm.state.value.message)
            assertFalse("$label 密码不能说打不开当前库", pwVm.state.value.toast.contains("打不开当前密码库"))
            assertArrayEquals("$label 原文件不变", bad, vault.readBytes())

            val fpVm = newVm()
            fpVm.unlockWithFingerprint()
            awaitUntil("$label 指纹坏文件提示") {
                fpVm.state.value.toast == VAULT_FILE_CORRUPTED && !fpVm.state.value.loading
            }
            assertEquals("$label 指纹提示", VAULT_FILE_CORRUPTED, fpVm.state.value.message)
            assertFalse("$label 指纹不能说打不开当前库", fpVm.state.value.toast.contains("打不开当前密码库"))
            assertArrayEquals("$label 指纹后原文件不变", bad, vault.readBytes())
            assertEquals("$label 仍停在解锁页", Screen.Unlock, fpVm.state.value.screen)
        }
    }

    @Test
    fun wrongRecoveryCodeOnUnlockShowsNeutralMessage() {
        val repo = VaultSession.repo(app)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        repo.add("safe", "secret")
        repo.lock()
        val vault = File(app.filesDir, "vault.eu1")
        val before = vault.readBytes()

        val vm = newVm()
        vm.unlock(VaultCrypto.newRecoveryCode())
        awaitUntil("恢复码输错提示") {
            vm.state.value.toast == RECOVERY_OR_CORRUPT_MESSAGE && !vm.state.value.loading
        }
        assertEquals(RECOVERY_OR_CORRUPT_MESSAGE, vm.state.value.message)
        assertFalse(vm.state.value.toast.contains("密码库文件损坏") && !vm.state.value.toast.contains("恢复码不对"))
        assertEquals(Screen.Unlock, vm.state.value.screen)
        assertArrayEquals(before, vault.readBytes())
    }

    @Test
    fun wrongImportRecoveryCodeShowsChineseMessageAndKeepsOldVault() {
        val repo = VaultSession.repo(app)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = false)
        repo.add("old", "old-secret")
        val vault = File(app.filesDir, "vault.eu1")
        val before = vault.readBytes()
        val newCode = VaultCrypto.newRecoveryCode()
        val backup = tempBackup(newCode)

        val vm = newVm()
        vm.onVaultBackupPicked(backup)
        assertTrue(vm.state.value.vaultImportPrompt)
        vm.confirmVaultImport(VaultCrypto.newRecoveryCode())
        awaitUntil("导入恢复码输错提示") {
            vm.state.value.toast == IMPORT_RECOVERY_OR_CORRUPT_MESSAGE && !vm.state.value.loading
        }
        assertEquals(IMPORT_RECOVERY_OR_CORRUPT_MESSAGE, vm.state.value.message)
        assertFalse(vm.state.value.toast.contains("mac check"))
        assertFalse(vm.state.value.toast.contains("GCM"))
        assertArrayEquals("导入失败原库不变", before, vault.readBytes())
        assertTrue(repo.isUnlocked())
        assertEquals("old-secret", repo.items().single().secret)
    }

    @Test
    fun committedMarkerFailureUnlockViaRecoveryRefreshesHasPasswordAfterCleanup() {
        val wrap = FakeKeyWrap()
        val repo = installSessionRepo(wrap)
        val oldCode = VaultCrypto.newRecoveryCode()
        repo.create(oldCode, sealBiometric = true)
        repo.setInitialPasswordInOnboarding("oldpass123")
        repo.add("old", "old-secret")
        val newCode = VaultCrypto.newRecoveryCode()
        val backup = tempBackup(newCode)

        repo.beforeImportMarkerWriteForTest = { stage ->
            if (stage == "committed") throw IOException("committed marker failed")
        }
        val importErr = runCatching { repo.importBytes(backup, newCode) }.exceptionOrNull()
        assertTrue(importErr is VaultCommittedException)
        assertTrue(File(app.filesDir, "password.wrap").exists())
        assertTrue(File(app.filesDir, "vault.import.pending").exists())

        val vm = newVm()
        assertTrue("初始界面还看得到旧密码", vm.state.value.hasPassword)
        vm.unlockWithPassword("oldpass123")
        awaitUntil("旧密码打不开新库提示") {
            vm.state.value.toast == WRAP_UNLOCK_MISMATCH_MESSAGE && !vm.state.value.loading
        }
        assertFalse(vm.state.value.toast.contains("损坏"))
        assertFalse("收尾清掉旧包后界面 hasPassword 应立即刷新为 false", vm.state.value.hasPassword)
        assertFalse(File(app.filesDir, "password.wrap").exists())
        assertFalse(File(app.filesDir, "vault.import.pending").exists())
        assertFalse(wrap.hasWrap())

        vm.unlock(newCode)
        awaitUntil("恢复码解锁成功") { repo.isUnlocked() && vm.state.value.screen != Screen.Unlock && !vm.state.value.loading }
        assertFalse("收尾清掉旧包后界面 hasPassword 应保持 false", vm.state.value.hasPassword)
        assertFalse(File(app.filesDir, "password.wrap").exists())
        assertFalse(File(app.filesDir, "vault.import.pending").exists())
    }

}
