package io.github.cyancity.easyunlocker

import android.app.Application
import android.os.Environment
import android.os.Looper
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.DeviceCredentialStatus
import io.github.cyancity.easyunlocker.data.LegacyRecoveryAccess
import io.github.cyancity.easyunlocker.data.LegacyRecoveryVaultAuthKind
import io.github.cyancity.easyunlocker.data.RecoveryStorage
import io.github.cyancity.easyunlocker.data.VaultRepository
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.File
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/**
 * 第 4 轮安全复审回归：
 * - 旧恢复码四条查看路径（旧密码 / 强指纹 / 系统锁屏已解锁与锁着 / 无锁屏直接放行）都经过仓库逐文件归属核对；
 * - external 与 internal 两份内容不同时只显示并只删除能解开当前库的那份，其余留下并提示；
 * - 写密码成功只关发起请求的那个弹层；核对期间 legacyRecoveryChecking 忙态与防重复点击。
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LegacyRecoveryOwnershipTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private lateinit var app: Application
    private val oldPassword = "old-vault-pass-1"
    private val passwordB = "imported-vault-pass-2"
    private val newPassword = "new-vault-pass-3"
    private val foreignToast = "这份旧恢复码属于以前的库，不属于当前的库"
    private val foreignNote = "有旧恢复码文件不属于当前的库，未删除，请核对后手动处理"

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
        override fun clear() {
            wrapped = null
        }
    }

    @Before
    fun setUp() {
        app = RuntimeEnvironment.getApplication()
        VaultSession.resetForTests()
        Prefs(app).autoLock = AutoLockTimeout.FIVE_MINUTES
    }

    private fun newVm(
        hasBiometric: Boolean = false,
        hasDeviceCredential: Boolean = false,
        credentialStatus: DeviceCredentialStatus =
            if (hasDeviceCredential) DeviceCredentialStatus.AVAILABLE else DeviceCredentialStatus.NOT_SET_UP,
    ): AppViewModel = AppViewModel(app).apply {
        usableBiometric = { hasBiometric }
        usableDeviceCredential = { hasDeviceCredential }
        deviceCredentialStatus = { credentialStatus }
        pushVaultOverrideForTest = { }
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

    private fun externalDocsDir(): File =
        app.getExternalFilesDir(Environment.DIRECTORY_DOCUMENTS)
            ?: error("测试环境没有外部文档目录")

    private fun exportedBackup(recoveryCode: String): ByteArray {
        val dir = tmp.newFolder("backup-${System.nanoTime()}")
        val repo = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")))
        repo.create(recoveryCode, sealBiometric = false)
        return repo.exportBytes()
    }

    @Test
    fun foreignLegacyRecoveryRejectedAcrossOldPasswordBiometricAndSystemAuthPaths() {
        val repo = VaultSession.repo(app)
        val codeA = VaultCrypto.newRecoveryCode()
        val codeB = VaultCrypto.newRecoveryCode()
        repo.create(codeA, sealBiometric = false)
        repo.setInitialPasswordInOnboarding(oldPassword)
        val legacyFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$codeA\n") }
        val bytesBefore = legacyFile.readBytes()

        // 导出 A 的备份后导入另一份库 B（清掉旧密码包，变成无密码未上锁），再给 B 设一个自己知道的密码。
        assertTrue(repo.exportBytes().isNotEmpty())
        repo.importBytes(exportedBackup(codeB), codeB)
        assertTrue(repo.isUnlocked())
        assertFalse(repo.hasPassword())
        assertTrue(repo.setInitialPasswordInOnboarding(passwordB))
        assertTrue(repo.hasPassword())

        // 1) 旧密码验身路径：验的是 B 的密码，也必须核对旧文件（A 的恢复码）不属于当前库。
        val vm = newVm(hasBiometric = true, hasDeviceCredential = true)
        assertEquals(LegacyRecoveryAccess.REQUIRE_OLD_PASSWORD_OR_BIOMETRIC, vm.legacyRecoveryAccess())
        vm.promptLegacyRecoveryAuth()
        vm.submitLegacyRecoveryOldPassword(passwordB)
        awaitUntil("旧密码验过后核对不属于当前库") {
            vm.state.value.toast == foreignToast &&
                !vm.state.value.legacyRecoveryChecking &&
                !vm.state.value.legacyRecoveryAuthBusy &&
                !vm.state.value.legacyRecoveryAuthPromptOpen
        }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertFalse(vm.state.value.toString().contains(codeA))
        assertTrue(legacyFile.exists())
        assertTrue("旧文件字节必须原样不变", bytesBefore.contentEquals(legacyFile.readBytes()))
        vm.confirmDeleteLegacyRecoveryFiles()
        assertTrue(legacyFile.exists())
        assertTrue(bytesBefore.contentEquals(legacyFile.readBytes()))

        // 2) 强指纹路径：同样拿不到不属于当前库的恢复码。
        vm.clearToast()
        vm.promptLegacyRecoveryAuth()
        val bioId = vm.beginLegacyRecoveryBiometric()
        assertNotNull(bioId)
        vm.confirmLegacyRecoverySystemAuth(bioId!!, systemAuthPassed = true)
        awaitUntil("强指纹通过后核对不属于当前库") {
            vm.state.value.toast == foreignToast &&
                !vm.state.value.legacyRecoveryChecking &&
                !vm.state.value.legacyRecoveryAuthPromptOpen
        }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertFalse(vm.state.value.toString().contains(codeA))
        assertTrue(bytesBefore.contentEquals(legacyFile.readBytes()))

        // 3) 系统锁屏路径（已解锁、没密码）：同样拿不到。
        assertTrue(repo.clearPasswordWithOldPassword(passwordB))
        assertTrue(repo.isUnlocked())
        assertFalse(repo.hasPassword())
        val unlockedVm = newVm(hasBiometric = false, hasDeviceCredential = true)
        assertEquals(LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL, unlockedVm.legacyRecoveryAccess())
        val devId = unlockedVm.startLegacyRecoverySystemAuth(LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL)
        assertNotNull(devId)
        unlockedVm.confirmLegacyRecoverySystemAuth(devId!!, systemAuthPassed = true)
        awaitUntil("已解锁系统锁屏通过后核对不属于当前库") {
            unlockedVm.state.value.toast == foreignToast && !unlockedVm.state.value.legacyRecoveryChecking
        }
        assertFalse(unlockedVm.state.value.legacyRecoverySheetOpen)
        assertTrue(unlockedVm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertTrue(bytesBefore.contentEquals(legacyFile.readBytes()))

        // 4) 系统锁屏路径（锁着、没密码没指纹）：LOCAL_AUTH 同样拿不到。
        repo.lock()
        assertFalse(repo.isUnlocked())
        val lockedVm = newVm(hasBiometric = false, hasDeviceCredential = true)
        assertEquals(LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH, lockedVm.legacyRecoveryAccess())
        val localId = lockedVm.startLegacyRecoverySystemAuth(LegacyRecoveryVaultAuthKind.LOCAL_AUTH)
        assertNotNull(localId)
        lockedVm.confirmLegacyRecoverySystemAuth(localId!!, systemAuthPassed = true)
        awaitUntil("锁着本机认证通过后核对不属于当前库") {
            lockedVm.state.value.toast == foreignToast && !lockedVm.state.value.legacyRecoveryChecking
        }
        assertFalse(lockedVm.state.value.legacyRecoverySheetOpen)
        assertTrue(lockedVm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertFalse(lockedVm.state.value.toString().contains(codeA))
        assertTrue(legacyFile.exists())
        assertTrue(bytesBefore.contentEquals(legacyFile.readBytes()))
        lockedVm.confirmDeleteLegacyRecoveryFiles()
        assertTrue(legacyFile.exists())
    }

    @Test
    fun directPathExternalWrongInternalRightShowsAndDeletesOnlyInternal() {
        val repo = VaultSession.repo(app)
        val currentCode = VaultCrypto.newRecoveryCode()
        val foreignCode = VaultCrypto.newRecoveryCode()
        repo.create(currentCode, sealBiometric = false)
        val extFile = File(externalDocsDir(), RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("$foreignCode\n") }
        val intFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$currentCode\n") }
        val extBytes = extFile.readBytes()

        val vm = newVm(hasBiometric = false, hasDeviceCredential = false)
        assertEquals(LegacyRecoveryAccess.ALLOW_DIRECT, vm.legacyRecoveryAccess())
        vm.openLegacyRecoveryWithoutAuth()
        assertTrue("核对期间进入正在核对忙态", vm.state.value.legacyRecoveryChecking)
        // 核对中重复点击不重开第二遍，状态保持忙态。
        vm.openLegacyRecoveryWithoutAuth()
        assertTrue(vm.state.value.legacyRecoveryChecking)
        awaitUntil("核对通过：显示能解开当前库的 internal 那份") {
            vm.state.value.legacyRecoverySheetOpen && !vm.state.value.legacyRecoveryChecking
        }
        assertEquals(currentCode, vm.state.value.legacyRecoveryCodeRevealed)
        assertEquals(listOf(extFile.path), vm.state.value.legacyRecoveryForeignPaths)
        assertTrue(vm.state.value.legacyRecoveryFiles.containsAll(listOf(extFile.path, intFile.path)))
        assertFalse(vm.state.value.toString().contains(foreignCode))

        vm.confirmDeleteLegacyRecoveryFiles()
        awaitUntil("只删匹配的 internal，外部那份留下并提示") {
            !vm.state.value.legacyRecoveryChecking && vm.state.value.toast == foreignNote
        }
        assertFalse("匹配当前库的 internal 文件应已删除", intFile.exists())
        assertTrue("不属于当前库的 external 文件必须保留", extFile.exists())
        assertTrue("external 文件字节不变", extBytes.contentEquals(extFile.readBytes()))
        assertEquals(listOf(extFile.path), vm.state.value.legacyRecoveryForeignPaths)
        assertEquals(listOf(extFile.path), vm.state.value.legacyRecoveryFiles)
        assertTrue(vm.state.value.legacyRecoveryDeleteFailedPaths.isEmpty())
        vm.closeLegacyRecoveryMigration()
        assertTrue(extFile.exists())
    }

    @Test
    fun directPathExternalRightInternalWrongShowsAndDeletesOnlyExternal() {
        val repo = VaultSession.repo(app)
        val currentCode = VaultCrypto.newRecoveryCode()
        val foreignCode = VaultCrypto.newRecoveryCode()
        repo.create(currentCode, sealBiometric = false)
        val extFile = File(externalDocsDir(), RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("$currentCode\n") }
        val intFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$foreignCode\n") }
        val intBytes = intFile.readBytes()

        val vm = newVm(hasBiometric = false, hasDeviceCredential = false)
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("核对通过：显示能解开当前库的 external 那份") {
            vm.state.value.legacyRecoverySheetOpen && !vm.state.value.legacyRecoveryChecking
        }
        assertEquals(currentCode, vm.state.value.legacyRecoveryCodeRevealed)
        assertEquals(listOf(intFile.path), vm.state.value.legacyRecoveryForeignPaths)
        assertFalse(vm.state.value.toString().contains(foreignCode))

        vm.confirmDeleteLegacyRecoveryFiles()
        awaitUntil("只删匹配的 external，内部那份留下并提示") {
            !vm.state.value.legacyRecoveryChecking && vm.state.value.toast == foreignNote
        }
        assertFalse("匹配当前库的 external 文件应已删除", extFile.exists())
        assertTrue("不属于当前库的 internal 文件必须保留", intFile.exists())
        assertTrue("internal 文件字节不变", intBytes.contentEquals(intFile.readBytes()))
        assertEquals(listOf(intFile.path), vm.state.value.legacyRecoveryForeignPaths)
        assertEquals(listOf(intFile.path), vm.state.value.legacyRecoveryFiles)
    }

    @Test
    fun directPathRejectsAllWhenNoneMatchAndDeletesAllWhenBothMatch() {
        val repo = VaultSession.repo(app)
        val currentCode = VaultCrypto.newRecoveryCode()
        val foreignCode1 = VaultCrypto.newRecoveryCode()
        val foreignCode2 = VaultCrypto.newRecoveryCode()
        repo.create(currentCode, sealBiometric = false)
        val extFile = File(externalDocsDir(), RecoveryStorage.EXTERNAL_FILENAME).apply { writeText("$foreignCode1\n") }
        val intFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$foreignCode2\n") }

        val vm = newVm(hasBiometric = false, hasDeviceCredential = false)
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("两份都不属于当前库：不显示并提示") {
            vm.state.value.toast == foreignToast && !vm.state.value.legacyRecoveryChecking
        }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertFalse(vm.state.value.toString().contains(foreignCode1))
        assertFalse(vm.state.value.toString().contains(foreignCode2))
        assertEquals(setOf(extFile.path, intFile.path), vm.state.value.legacyRecoveryForeignPaths.toSet())
        vm.confirmDeleteLegacyRecoveryFiles()
        assertTrue(extFile.exists())
        assertTrue(intFile.exists())

        // 两份都写成当前库的恢复码：两份都能显示，删除时都已核对通过而清零。
        extFile.writeText("$currentCode\n")
        intFile.writeText("$currentCode\n")
        vm.clearToast()
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("两份都能解开当前库：显示恢复码") {
            vm.state.value.legacyRecoverySheetOpen && !vm.state.value.legacyRecoveryChecking
        }
        assertEquals(currentCode, vm.state.value.legacyRecoveryCodeRevealed)
        assertTrue(vm.state.value.legacyRecoveryForeignPaths.isEmpty())
        assertTrue(vm.state.value.legacyRecoveryFiles.containsAll(listOf(extFile.path, intFile.path)))
        vm.confirmDeleteLegacyRecoveryFiles()
        awaitUntil("两份都匹配：删除后清零") {
            !vm.state.value.legacyRecoveryChecking && vm.state.value.toast == "旧版明文恢复码文件已清零删除"
        }
        assertFalse(extFile.exists())
        assertFalse(intFile.exists())
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryFiles.isEmpty())
        assertTrue(vm.state.value.legacyRecoveryForeignPaths.isEmpty())
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
    }

    @Test
    fun passwordWriteSuccessKeepsNewlyOpenedSheetAndStillShowsToastAndRealPasswordState() {
        val repo = VaultSession.repo(app)
        val code = VaultCrypto.newRecoveryCode()
        repo.create(code, sealBiometric = false)
        assertTrue(repo.setInitialPasswordInOnboarding(oldPassword))

        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        var worker: Thread? = null
        val vm = newVm(hasBiometric = false)
        vm.passwordWriteDoneGateForTest = {
            worker = Thread.currentThread()
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
        }
        vm.openPasswordSheet()
        vm.changePasswordWithOldPassword(oldPassword, newPassword, newPassword)
        assertTrue("等写盘成功", entered.await(5, TimeUnit.SECONDS))

        // 写成功回调回来之前：用户关掉旧弹层，又新开了一个弹层。
        vm.closePasswordSheet()
        vm.openPasswordSheet()
        assertTrue(vm.state.value.passwordSheetOpen)
        assertEquals("", vm.state.value.passwordSheetError)

        release.countDown()
        worker!!.join(10_000)
        shadowOf(Looper.getMainLooper()).idle()
        awaitUntil("写成功仍提示并把 hasPassword 更新为仓库实际状态") {
            vm.state.value.toast == "解锁密码已更新" && vm.state.value.hasPassword
        }
        assertTrue("用户新开的弹层不能被旧请求回调关掉", vm.state.value.passwordSheetOpen)
        assertTrue(repo.hasPassword())
        assertTrue(repo.verifyPassword(newPassword))
    }
}
