package io.github.cyancity.easyunlocker

import android.app.Application
import android.os.Looper
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.Delivery
import io.github.cyancity.easyunlocker.data.DeviceCredentialStatus
import io.github.cyancity.easyunlocker.data.LegacyRecoveryAccess
import io.github.cyancity.easyunlocker.data.LegacyRecoveryVaultAuthKind
import io.github.cyancity.easyunlocker.data.PasswordOsAuthKind
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PairingStore
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.RecoveryStorage
import io.github.cyancity.easyunlocker.data.VaultRepository
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.File
import java.security.SecureRandom
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import javax.crypto.Cipher
import javax.crypto.spec.SecretKeySpec

/**
 * 覆盖 #98 安全审查的 6 项核心回归与竞态边界：
 * 1. 没验旧密码：换密码被拒，密码包不变、无推送，随后放宽自动上锁与 approveRequestWithPassword 均失败；
 * 2. 旧密码正确、强指纹通过均能换密码（挑战一次性消费，锁库即作废）；恢复码不能换/清已有密码；
 * 3. 清除密码同样必须验身（旧密码/强指纹），且系统锁屏不能用于清除密码；
 * 4. 首次设置（无密码）：无认证被拒，系统锁屏或恢复码通过后能设；正常建库/恢复码 onboarding 不被挡住；
 * 5. 放宽自动上锁与密码变更在验证途中取消、锁库、换档位，均不生效；
 * 6. 旧版本（v=1）生成的 password.wrap，新版本可正常解锁、验证与换密。
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PasswordChangeSecurityTest {
    private lateinit var app: Application
    private lateinit var recoveryCode: String
    private val oldPassword = "old-vault-pass-1"
    private val newPassword = "new-vault-pass-2"
    private val attackerPassword = "attacker-pass-99"

    /** 内存里的指纹封存假对象，和 VaultSyncTest 等现有单测同一写法（只补编译缺口，不动断言）。 */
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
        recoveryCode = VaultCrypto.newRecoveryCode()
        val repo = VaultSession.repo(app)
        repo.create(recoveryCode, sealBiometric = false)
        repo.setInitialPasswordInOnboarding(oldPassword)
        assertTrue(repo.isUnlocked())
        assertTrue(repo.hasPassword())
        Prefs(app).autoLock = AutoLockTimeout.FIVE_MINUTES
    }

    private fun newVm(
        hasBiometric: Boolean = false,
        hasDeviceCredential: Boolean = false,
        pushCounter: AtomicInteger = AtomicInteger(0),
        credentialStatus: DeviceCredentialStatus =
            if (hasDeviceCredential) DeviceCredentialStatus.AVAILABLE else DeviceCredentialStatus.NOT_SET_UP,
    ): AppViewModel = AppViewModel(app).apply {
        usableBiometric = { hasBiometric }
        usableDeviceCredential = { hasDeviceCredential }
        deviceCredentialStatus = { credentialStatus }
        pushVaultOverrideForTest = { pushCounter.incrementAndGet() }
    }

    /** 每个子场景前清掉应用沙箱里的旧库文件，相当于换一个新仓库目录（create 不再允许覆盖已有库）。 */
    private fun clearAppVaultFiles() {
        app.filesDir.listFiles().orEmpty().forEach { f ->
            if (f.isFile && (
                    f.name == "vault.eu1" ||
                        f.name == "password.wrap" ||
                        f.name == "vault.wrap" ||
                        f.name == "vault.import.pending" ||
                        f.name.endsWith(".tmp")
                    )
            ) {
                f.delete()
            }
        }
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

    /**
     * 1. 没验旧密码 / 旧密码验错：换密码被拒，password.wrap 字节不变、无推送，
     * 随后拿攻击者新密码放宽自动上锁与批准请求均失败；且无法用锁屏或 onboarding 绕过。
     */
    @Test
    fun unauthenticatedOrWrongOldPasswordChangeIsRejectedWithoutPushAndBlocksLoosenAndApproval() {
        val pushes = AtomicInteger(0)
        val vm = newVm(hasBiometric = false, hasDeviceCredential = true, pushCounter = pushes)
        val repo = VaultSession.repo(app)
        val wrapBefore = repo.passwordWrapJson()
        assertTrue(wrapBefore.isNotBlank())

        vm.openPasswordSheet()
        // 输错旧密码尝试换密码
        vm.changePasswordWithOldPassword("wrong-old-pass", attackerPassword, attackerPassword)
        awaitUntil("旧密码错误提示") { !vm.state.value.passwordSheetBusy && vm.state.value.passwordSheetError.isNotBlank() }

        assertEquals(VaultRepository.WRONG_OLD_PASSWORD, vm.state.value.passwordSheetError)
        assertTrue("弹层应保持打开", vm.state.value.passwordSheetOpen)
        assertEquals("password.wrap 必须原封不动", wrapBefore, repo.passwordWrapJson())
        assertEquals("验错绝不能触发推送", 0, pushes.get())

        // 已有密码时，不能用系统锁屏挑战或 onboarding 入口绕过
        assertNull(vm.beginFirstPasswordDeviceAuth(attackerPassword, attackerPassword))
        assertEquals(wrapBefore, repo.passwordWrapJson())
        assertEquals(0, pushes.get())

        vm.completeOnboardingWithPassword(attackerPassword, attackerPassword)
        shadowOf(Looper.getMainLooper()).idle()
        assertEquals(wrapBefore, repo.passwordWrapJson())
        assertEquals(0, pushes.get())

        assertThrows(IllegalStateException::class.java) {
            repo.issuePasswordOsAuthChallenge(PasswordOsAuthKind.DEVICE_CREDENTIAL)
        }
        assertThrows(IllegalStateException::class.java) {
            repo.setInitialPasswordInOnboarding(attackerPassword)
        }

        // 攻击者尝试用刚才想设的密码去放宽自动上锁：必须失败
        vm.closePasswordSheet()
        vm.askAutoLockPassword(AutoLockTimeout.NEVER)
        vm.confirmAutoLockPassword(attackerPassword)
        awaitUntil("放宽自动上锁拒绝错误密码") { vm.state.value.autoLockPasswordError.isNotBlank() }
        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)

        // 攻击者尝试用刚才想设的密码去 approveRequestWithPassword 批准「仅这次」请求：同样必须失败
        assertFalse("新密码未生效，批准校验必为 false", repo.verifyPassword(attackerPassword))
        assertTrue("原旧密码依然有效", repo.verifyPassword(oldPassword))
        val req = PendingRequest(
            request_id = "req-1",
            item = "API_KEY",
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = 0,
        )
        // 注入待批准请求并尝试用攻击者密码走 approveRequestWithPassword
        val stateField = AppViewModel::class.java.getDeclaredField("_state").apply { isAccessible = true }
        @Suppress("UNCHECKED_CAST")
        val stateFlow = stateField.get(vm) as kotlinx.coroutines.flow.MutableStateFlow<UiState>
        stateFlow.value = stateFlow.value.copy(pending = listOf(req), selectedPending = req, toast = "")
        vm.approveRequestWithPassword("req-1", attackerPassword)
        awaitUntil("批准密码被拒提示") { vm.state.value.toast == "密码不对" }
        assertEquals("密码不对", vm.state.value.toast)
        assertEquals(0, pushes.get())
    }

    /** 2a. 旧密码正确：更换成功、触发推送、旧密码失效、新密码能解锁并放宽自动上锁。 */
    @Test
    fun changePasswordSucceedsWithCorrectOldPassword() {
        val pushes = AtomicInteger(0)
        val vm = newVm(hasBiometric = false, pushCounter = pushes)
        val repo = VaultSession.repo(app)
        val wrapBefore = repo.passwordWrapJson()

        vm.openPasswordSheet()
        vm.changePasswordWithOldPassword(oldPassword, newPassword, newPassword)
        awaitUntil("更新密码完成") { !vm.state.value.passwordSheetOpen && vm.state.value.toast == "解锁密码已更新" }

        assertEquals(1, pushes.get())
        assertNotEquals(wrapBefore, repo.passwordWrapJson())
        assertFalse(repo.verifyPassword(oldPassword))
        assertTrue(repo.verifyPassword(newPassword))

        // 新密码能放宽自动上锁
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(newPassword)
        awaitUntil("新密码放宽成功") { vm.state.value.autoLock == AutoLockTimeout.FIFTEEN_MINUTES }

        // 新密码能解锁、旧密码不能解锁
        repo.lock()
        assertThrows(IllegalStateException::class.java) { repo.unlockWithPassword(oldPassword) }
        repo.unlockWithPassword(newPassword)
        assertTrue(repo.isUnlocked())
    }

    /** 2b. 强指纹通过：更换成功，挑战一次性消费不可重放；中途锁库挑战立即作废。 */
    @Test
    fun changePasswordSucceedsWithStrongBiometricAndInvalidatesOnLockOrReplay() {
        val pushes = AtomicInteger(0)
        val vm = newVm(hasBiometric = true, pushCounter = pushes)
        val repo = VaultSession.repo(app)

        // 先验中途锁库令挑战作废
        vm.openPasswordSheet()
        val staleId = vm.beginPasswordBiometricChange(newPassword, newPassword)
        assertNotNull(staleId)
        vm.lockNow()
        repo.unlockWithPassword(oldPassword)
        vm.confirmPendingPasswordOsAuth(staleId!!)
        shadowOf(Looper.getMainLooper()).idle()
        assertTrue("锁库后的旧挑战绝不能改密码", repo.verifyPassword(oldPassword))
        assertFalse(repo.verifyPassword(newPassword))
        assertEquals(0, pushes.get())

        // 正常强指纹更换
        vm.openPasswordSheet()
        val challengeId = vm.beginPasswordBiometricChange(newPassword, newPassword)
        assertNotNull(challengeId)
        // 新密码绝不能进 UiState
        assertFalse(vm.state.value.toString().contains(newPassword))

        vm.confirmPendingPasswordOsAuth(challengeId!!)
        awaitUntil("强指纹换密码完成") { !vm.state.value.passwordSheetOpen && vm.state.value.toast == "解锁密码已更新" }
        assertEquals(1, pushes.get())
        assertTrue(repo.verifyPassword(newPassword))
        assertFalse(repo.verifyPassword(oldPassword))

        // 重放同一 challengeId 不会再次触发
        vm.confirmPendingPasswordOsAuth(challengeId)
        shadowOf(Looper.getMainLooper()).idle()
        assertEquals(1, pushes.get())
    }

    /**
     * 2c. 已有解锁密码时，恢复码不能绕过旧密码去换/清密码（换/清只认旧密码或强指纹）；
     * 恢复码只用于尚未设密码时的首次设置（见用例 4）。验错/被拒时密码包原封不动、不推送。
     */
    @Test
    fun recoveryCodeCannotResetOrClearExistingPassword() {
        for (hasBiometric in listOf(false, true)) {
            val pushes = AtomicInteger(0)
            val vm = newVm(hasBiometric = hasBiometric, pushCounter = pushes)
            val repo = VaultSession.repo(app)
            val wrapBefore = repo.passwordWrapJson()

            vm.openPasswordSheet()
            vm.changePasswordWithRecoveryCode(recoveryCode, newPassword, newPassword)
            shadowOf(Looper.getMainLooper()).idle()
            assertTrue("hasBiometric=$hasBiometric", repo.hasPassword())
            assertTrue(repo.verifyPassword(oldPassword))
            assertFalse(repo.verifyPassword(newPassword))
            assertEquals(wrapBefore, repo.passwordWrapJson())
            assertEquals(0, pushes.get())
            assertTrue(vm.state.value.passwordSheetError.contains("旧密码"))

            vm.closePasswordSheet()

            // 底层同样拒绝：已有密码时恢复码不能改密码。
            assertThrows(IllegalStateException::class.java) {
                repo.changePasswordWithRecoveryCode(recoveryCode, newPassword)
            }
            assertEquals(wrapBefore, repo.passwordWrapJson())
        }
    }

    /** 3. 清除密码同样必须验身（旧密码 / 强指纹），验错不删不推，恢复码与系统锁屏不能用于清除。 */
    @Test
    fun clearPasswordRequiresVerificationAcrossAllPaths() {
        val pushes = AtomicInteger(0)
        val vm = newVm(hasBiometric = false, hasDeviceCredential = true, pushCounter = pushes)
        val repo = VaultSession.repo(app)
        val wrapBefore = repo.passwordWrapJson()

        // 错旧密码清密码：被拒、不删、不推
        vm.openPasswordSheet()
        vm.clearPasswordWithOldPassword("wrong-old-pass")
        awaitUntil("清密码旧密码错") { !vm.state.value.passwordSheetBusy && vm.state.value.passwordSheetError.isNotBlank() }
        assertTrue(repo.hasPassword())
        assertFalse(repo.passwordClearedExplicitly())
        assertEquals(wrapBefore, repo.passwordWrapJson())
        assertEquals(0, pushes.get())

        // 界面层已移除恢复码清除分支：底层同样拒绝已有密码时用恢复码换密码。
        val bioVm = newVm(hasBiometric = true, pushCounter = pushes)
        assertThrows(IllegalStateException::class.java) {
            repo.changePasswordWithRecoveryCode(recoveryCode, newPassword)
        }
        assertTrue(repo.hasPassword())
        assertEquals(wrapBefore, repo.passwordWrapJson())
        assertEquals(0, pushes.get())

        // 无指纹时尝试强指纹清密码：被拒
        assertNull(vm.beginPasswordBiometricClear())
        assertTrue(repo.hasPassword())
        assertEquals(0, pushes.get())

        // 对旧密码清密码：成功、推送 1 次
        vm.clearPasswordWithOldPassword(oldPassword)
        awaitUntil("旧密码清除完成") { !vm.state.value.passwordSheetOpen && !vm.state.value.hasPassword }
        assertFalse(repo.hasPassword())
        assertTrue(repo.passwordClearedExplicitly())
        assertEquals(1, pushes.get())

        // 验证强指纹清除路径
        repo.changePasswordWithRecoveryCode(recoveryCode, oldPassword)
        assertTrue(repo.hasPassword())
        bioVm.openPasswordSheet()
        val bioClearId = bioVm.beginPasswordBiometricClear()
        assertNotNull(bioClearId)
        bioVm.confirmPendingPasswordOsAuth(bioClearId!!)
        awaitUntil("强指纹清除完成") { !bioVm.state.value.passwordSheetOpen && !bioVm.state.value.hasPassword }
        assertFalse(repo.hasPassword())
        assertEquals(2, pushes.get())

        // 底层强制校验：系统锁屏挑战绝不能用于 clearPasswordWithOsAuth
        val deviceChallenge = repo.issuePasswordOsAuthChallenge(PasswordOsAuthKind.DEVICE_CREDENTIAL)
        assertThrows(IllegalStateException::class.java) {
            repo.clearPasswordWithOsAuth(deviceChallenge)
        }
    }

    /**
     * 4. 首次设置（无密码、无指纹）：跳过 onboarding 后无认证被拒，系统锁屏或恢复码通过后能设；
     * 正常的首次建库 / 恢复码解锁 onboarding 不被挡住。
     */
    @Test
    fun firstTimePasswordSetupRequiresDeviceCredentialOrRecoveryWhileOnboardingStillWorks() {
        // 先测试正常建库后 onboarding 不被挡住
        VaultSession.resetForTests()
        clearAppVaultFiles()
        val freshCode = VaultCrypto.newRecoveryCode()
        val freshRepo = VaultSession.repo(app)
        val pushes = AtomicInteger(0)
        val onboardingVm = newVm(hasBiometric = false, hasDeviceCredential = false, pushCounter = pushes)
        freshRepo.create(freshCode, sealBiometric = false)
        // 建库本身会触发一次落盘推送；设完密码必须再推一次。
        val pushesAfterCreate = pushes.get()
        // 模拟进入 SetupSecurity（createVault 后的真实状态）
        val stateField = AppViewModel::class.java.getDeclaredField("_state").apply { isAccessible = true }
        @Suppress("UNCHECKED_CAST")
        val stateFlow = stateField.get(onboardingVm) as kotlinx.coroutines.flow.MutableStateFlow<UiState>
        stateFlow.value = stateFlow.value.copy(screen = Screen.SetupSecurity, hasPassword = false)
        onboardingVm.completeOnboardingWithPassword(oldPassword, oldPassword)
        awaitUntil("建库引导设密码成功") { onboardingVm.state.value.hasPassword && onboardingVm.state.value.screen == Screen.Vault }
        assertTrue(freshRepo.verifyPassword(oldPassword))
        assertEquals("建库引导设密码后必须触发推送", pushesAfterCreate + 1, pushes.get())

        // 再测试：跳过 onboarding 后无密码状态，无认证必须被拒；有系统锁屏可设，无系统锁屏可走恢复码
        VaultSession.resetForTests()
        clearAppVaultFiles()
        val code2 = VaultCrypto.newRecoveryCode()
        val repo2 = VaultSession.repo(app)
        repo2.create(code2, sealBiometric = false)
        val pushes2 = AtomicInteger(0)
        val vmNoLock = newVm(hasBiometric = false, hasDeviceCredential = false, pushCounter = pushes2)
        vmNoLock.skipOnboardingPassword()
        assertFalse(repo2.hasPassword())

        // 跳过后不能再走 onboarding 后门
        assertThrows(IllegalStateException::class.java) {
            repo2.setInitialPasswordInOnboarding(attackerPassword)
        }
        vmNoLock.completeOnboardingWithPassword(attackerPassword, attackerPassword)
        shadowOf(Looper.getMainLooper()).idle()
        assertFalse(repo2.hasPassword())
        assertEquals(0, pushes2.get())

        // 无指纹、无系统锁屏：系统锁屏路径被拒，且提示改用恢复码
        vmNoLock.openPasswordSheet()
        assertNull(vmNoLock.beginFirstPasswordDeviceAuth(newPassword, newPassword))
        assertTrue(vmNoLock.state.value.passwordSheetError.contains("恢复码"))
        assertFalse(repo2.hasPassword())
        assertEquals(0, pushes2.get())

        // 无系统锁屏设备：输错恢复码被拒，输对恢复码首次设密码成功
        vmNoLock.changePasswordWithRecoveryCode(VaultCrypto.newRecoveryCode(), newPassword, newPassword)
        awaitUntil("首次设密错恢复码") { !vmNoLock.state.value.passwordSheetBusy && vmNoLock.state.value.passwordSheetError.isNotBlank() }
        assertFalse(repo2.hasPassword())
        assertEquals(0, pushes2.get())

        vmNoLock.changePasswordWithRecoveryCode(code2, newPassword, newPassword)
        awaitUntil("恢复码首次设密成功") { !vmNoLock.state.value.passwordSheetOpen && vmNoLock.state.value.hasPassword }
        assertTrue(repo2.verifyPassword(newPassword))
        assertEquals(1, pushes2.get())

        // 清除密码后，测「无指纹但有系统锁屏」首次设密码
        repo2.clearPasswordWithOldPassword(newPassword)
        assertFalse(repo2.hasPassword())
        val vmWithLock = newVm(hasBiometric = false, hasDeviceCredential = true, pushCounter = pushes2)
        vmWithLock.openPasswordSheet()
        val devId = vmWithLock.beginFirstPasswordDeviceAuth(oldPassword, oldPassword)
        assertNotNull(devId)
        vmWithLock.confirmPendingPasswordOsAuth(devId!!)
        awaitUntil("系统锁屏首次设密成功") { !vmWithLock.state.value.passwordSheetOpen && vmWithLock.state.value.hasPassword }
        assertTrue(repo2.verifyPassword(oldPassword))
        assertEquals(2, pushes2.get())
    }

    /** 5a. 放宽自动上锁验证途中点取消：后台校验回来不得生效。 */
    @Test
    fun autoLockCancelDuringVerificationDoesNotApply() {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val vm = newVm(hasBiometric = false)
        vm.autoLockVerifyGateForTest = {
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
        }

        vm.askAutoLockPassword(AutoLockTimeout.NEVER)
        vm.confirmAutoLockPassword(oldPassword)
        assertTrue(entered.await(5, TimeUnit.SECONDS))

        // 验证途中用户点取消
        vm.cancelAutoLockPassword()
        assertNull(vm.state.value.autoLockPasswordTarget)

        // 放行后台校验并等待主线程回调跑完
        release.countDown()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()

        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, VaultSession.autoLock.timeout)
        assertNull(vm.state.value.autoLockPasswordTarget)
    }

    /** 5b. 放宽自动上锁验证途中换了目标档位：旧目标校验回来不得覆盖生效。 */
    @Test
    fun autoLockSwitchTargetDuringVerificationDoesNotApplyOldTarget() {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val vm = newVm(hasBiometric = false)
        vm.autoLockVerifyGateForTest = {
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
        }

        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(oldPassword)
        assertTrue(entered.await(5, TimeUnit.SECONDS))

        // 途中用户切到另一个更宽档位（还没提交新密码）
        vm.askAutoLockPassword(AutoLockTimeout.NEVER)
        assertEquals(AutoLockTimeout.NEVER, vm.state.value.autoLockPasswordTarget)

        // 旧验证放行
        release.countDown()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()

        assertEquals("旧档位校验绝不能落地", AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        assertEquals("当前弹层仍停在新目标等待确认", AutoLockTimeout.NEVER, vm.state.value.autoLockPasswordTarget)
    }

    /** 5c. 放宽自动上锁验证途中锁库（哪怕立刻重解锁）：旧校验回来不得生效。 */
    @Test
    fun autoLockLockDuringVerificationDoesNotApply() {
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        val vm = newVm(hasBiometric = false)
        vm.autoLockVerifyGateForTest = {
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
        }

        vm.askAutoLockPassword(AutoLockTimeout.NEVER)
        vm.confirmAutoLockPassword(oldPassword)
        assertTrue(entered.await(5, TimeUnit.SECONDS))

        // 验证途中锁库，再马上重解锁
        vm.lockNow()
        VaultSession.repo(app).unlockWithPassword(oldPassword)

        release.countDown()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()

        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
    }

    /** 5d. 密码变更中途取消（shouldCommit=false）或锁库：不写 password.wrap、不触发推送。 */
    @Test
    fun passwordChangeAbortedMidFlightLeavesWrapUnchanged() {
        val repo = VaultSession.repo(app)
        val wrapBefore = repo.passwordWrapJson()

        // 模拟取消（shouldCommit 返回 false）
        val committed = repo.changePasswordWithOldPassword(oldPassword, newPassword) { false }
        assertFalse(committed)
        assertEquals(wrapBefore, repo.passwordWrapJson())
        assertTrue(repo.verifyPassword(oldPassword))
        assertFalse(repo.verifyPassword(newPassword))

        // 模拟强指纹挑战在锁库后尝试提交
        val challenge = repo.issuePasswordOsAuthChallenge(PasswordOsAuthKind.STRONG_BIOMETRIC)
        repo.lock()
        repo.unlockWithPassword(oldPassword)
        assertThrows(IllegalStateException::class.java) {
            repo.changePasswordWithOsAuth(challenge, newPassword)
        }
        assertEquals(wrapBefore, repo.passwordWrapJson())
    }

    /** 4b. 自动上锁密码验证途中点取消后，立刻重选同一档位：旧请求不生效，新请求正常走并生效。 */
    @Test
    fun autoLockCancelThenRetrySameTargetOldRequestIgnoredNewRequestApplies() {
        val enteredFirst = CountDownLatch(1)
        val releaseFirst = CountDownLatch(1)
        val vm = newVm(hasBiometric = false)
        val firstGate = CountDownLatch(1)
        vm.autoLockVerifyGateForTest = {
            if (firstGate.getCount() > 0) {
                firstGate.countDown()
                enteredFirst.countDown()
                releaseFirst.await(10, TimeUnit.SECONDS)
            }
        }

        // 第一次对 15 分钟发起验证，途中取消，立刻重选同一档位 15 分钟并重新发起验证
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(oldPassword)
        assertTrue(enteredFirst.await(5, TimeUnit.SECONDS))
        vm.cancelAutoLockPassword()
        assertNull(vm.state.value.autoLockPasswordTarget)
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, vm.state.value.autoLockPasswordTarget)

        // 放行旧请求：序号已变，旧校验绝不能落地，新弹层也保持开着
        releaseFirst.countDown()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()
        Thread.sleep(200)
        shadowOf(Looper.getMainLooper()).idle()
        assertEquals("取消重选后旧请求不得生效", AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        assertEquals("新弹层不受旧请求影响", AutoLockTimeout.FIFTEEN_MINUTES, vm.state.value.autoLockPasswordTarget)

        // 新请求正常走并生效
        vm.confirmAutoLockPassword(oldPassword)
        awaitUntil("重选同档位的新请求生效") { vm.state.value.autoLock == AutoLockTimeout.FIFTEEN_MINUTES }
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, Prefs(app).autoLock)
        assertNull(vm.state.value.autoLockPasswordTarget)
    }

    /**
     * 4c. approveRequestWithPassword：先真正选好待批准条目并验证不锁库时能批准（对照组真批准成功）；
     * 再测校验途中锁库（哪怕随后立刻重解锁）：验证结果不能拿去批准，哪怕去掉保护就会批准成功。
     */
    @Test
    fun approveRequestWithPasswordLockDuringVerificationDoesNotApprove() {
        val repo = VaultSession.repo(app)
        repo.add("API_KEY", "secret-value-1")
        val itemId = repo.items().first { it.name == "API_KEY" }.id
        // BoxPayload 收 URL-safe 无填充的 32 字节公钥。
        val pub = java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(32).also { pk ->
            val sk = ByteArray(32).also { SecureRandom().nextBytes(it) }
            org.bouncycastle.math.ec.rfc7748.X25519.generatePublicKey(sk, 0, pk, 0)
        })
        // 本机假网关：记录收到的批准决定，任何请求都回 200 {}。
        val decisions = java.util.Collections.synchronizedList(mutableListOf<String>())
        val server = java.net.ServerSocket(0, 50, java.net.InetAddress.getByName("127.0.0.1"))
        val acceptThread = Thread {
            while (!server.isClosed) {
                val sock = runCatching { server.accept() }.getOrNull() ?: break
                Thread {
                    sock.use { s ->
                        val input = s.getInputStream().bufferedReader(Charsets.UTF_8)
                        val requestLine = input.readLine().orEmpty()
                        var contentLength = 0
                        while (true) {
                            val line = input.readLine() ?: break
                            if (line.isEmpty()) break
                            if (line.lowercase().startsWith("content-length:")) {
                                contentLength = line.substringAfter(":").trim().toIntOrNull() ?: 0
                            }
                        }
                        repeat(contentLength) { input.read() }
                        val path = requestLine.split(" ").getOrNull(1).orEmpty()
                        if (requestLine.startsWith("POST ") && path.startsWith("/v1/decision/")) decisions += path
                        val out = s.getOutputStream()
                        val body = "{}".toByteArray()
                        out.write(("HTTP/1.1 200 OK\r\nContent-Length: ${body.size}\r\nConnection: close\r\n\r\n").toByteArray())
                        out.write(body)
                        out.flush()
                    }
                }.start()
            }
        }.apply { isDaemon = true; start() }
        try {
            PairingStore(app).save(listOf(Pairing("p1", "gw", "http://127.0.0.1:${server.localPort}", "tok")))
            Prefs(app).activePairingId = "p1"
            val vm = newVm(hasBiometric = false)
            val stateField = AppViewModel::class.java.getDeclaredField("_state").apply { isAccessible = true }
            @Suppress("UNCHECKED_CAST")
            val stateFlow = stateField.get(vm) as kotlinx.coroutines.flow.MutableStateFlow<UiState>
            fun request(id: String) = PendingRequest(
                request_id = id,
                item = "API_KEY",
                mode = "write",
                delivery = Delivery.EPHEMERAL,
                seal_public_key = pub,
                selectedItemId = itemId,
            )

            // 对照组：不锁库时同一路径真能批准成功（证明下面的「没批准」不是测试搭子本身走不通）。
            // 等一次主线程轮转，让 VM 构造时挂的 VaultSession 监听确定已就位（后台线程回调走 main.post）。
            shadowOf(Looper.getMainLooper()).idle()
            val control = request("req-control-1")
            stateFlow.value = stateFlow.value.copy(pending = listOf(control), selectedPending = control, toast = "")
            vm.approveRequestWithPassword("req-control-1", oldPassword)
            awaitUntil("对照组密码批准成功 toast=${vm.state.value.toast}") {
                vm.state.value.history.any { it.requestId == "req-control-1" && it.decision == "approved" }
            }
            assertEquals(listOf("/v1/decision/req-control-1"), decisions.toList())

            // 竞态：校验途中锁库，再马上重解锁。
            awaitUntil("对照组批准已落地并关掉弹层持锁") { vm.state.value.screen == Screen.Approved && vm.state.value.pending.isEmpty() }
            val entered = CountDownLatch(1)
            val release = CountDownLatch(1)
            var worker: Thread? = null
            vm.approvePasswordGateForTest = {
                worker = Thread.currentThread()
                entered.countDown()
                release.await(10, TimeUnit.SECONDS)
            }
            val race = request("req-race-1")
            stateFlow.value = stateFlow.value.copy(pending = listOf(race), selectedPending = race, toast = "")
            vm.approveRequestWithPassword("req-race-1", oldPassword)
            assertTrue(entered.await(5, TimeUnit.SECONDS))
            vm.lockNow()
            VaultSession.repo(app).unlockWithPassword(oldPassword)
            release.countDown()
            worker!!.join(10_000)
            // 给「如果保护失效就会继续批准」的后台线程留出跑完的时间（approveRequest 自己再起线程发决定）。
            val settleEnd = System.currentTimeMillis() + 1_500
            while (System.currentTimeMillis() < settleEnd && decisions.size <= 1) {
                shadowOf(Looper.getMainLooper()).idle()
                Thread.sleep(20)
            }
            shadowOf(Looper.getMainLooper()).idle()

            // 请求仍在待批准列表里、没走到 Approved；也没用密码批准，没向网关发决定。
            assertEquals(1, vm.state.value.pending.size)
            assertNotEquals(Screen.Approved, vm.state.value.screen)
            assertEquals("锁库后的旧校验结果绝不能拿去批准", listOf("/v1/decision/req-control-1"), decisions.toList())
            assertTrue(vm.state.value.history.none { it.requestId == "req-race-1" && it.decision == "approved" })
        } finally {
            runCatching { server.close() }
            acceptThread.interrupt()
        }
    }

    /** 4d. 换密码锁外算新包途中取消（shouldCommit 变 false）：password.wrap 不改、旧密码仍能解锁。 */
    @Test
    fun passwordChangeCancelledWhileComputingNewWrapLeavesWrapUntouched() {
        val repo = VaultSession.repo(app)
        val wrapFile = File(app.filesDir, "password.wrap")
        val bytesBefore = wrapFile.readBytes()
        // 新包已经算完、还没回锁内提交时取消（shouldCommit 变 false）：真的走到「算完之后」这一步。
        var preparedReached = false
        repo.preparedWrapGateForTest = { preparedReached = true }
        val committed = repo.changePasswordWithOldPassword(oldPassword, newPassword) { false }
        assertTrue("必须在新包算好之后、提交之前取消", preparedReached)
        assertFalse(committed)
        assertTrue("password.wrap 一个字节都不能变", bytesBefore.contentEquals(wrapFile.readBytes()))
        assertTrue(repo.verifyPassword(oldPassword))
        assertFalse(repo.verifyPassword(newPassword))
        // 任何路径都不留临时文件
        assertTrue(app.filesDir.listFiles().orEmpty().none { it.name.startsWith("password.wrap.") && it.name.endsWith(".tmp") })
    }

    /** 4e. 换密码锁外算新包途中取消后重选重提：旧计算结果不能把新密码盖回去。 */
    @Test
    fun passwordChangeCancelledThenRetriedDoesNotWriteStalePreparedWrap() {
        val repo = VaultSession.repo(app)
        val wrapFile = File(app.filesDir, "password.wrap")
        val bytesBefore = wrapFile.readBytes()
        val thirdPassword = "third-vault-pass-3"
        // 先模拟一次被取消的换密（锁外已算好新包，回锁内 shouldCommit 为 false）
        var preparedReached = false
        repo.preparedWrapGateForTest = { preparedReached = true }
        assertFalse(repo.changePasswordWithOldPassword(oldPassword, attackerPassword) { false })
        assertTrue(preparedReached)
        assertTrue("取消后旧包原样", bytesBefore.contentEquals(wrapFile.readBytes()))
        // 再走一次正常换密，结果必须是这次的新密码，而不是上回被丢弃的内容
        repo.preparedWrapGateForTest = null
        assertTrue(repo.changePasswordWithOldPassword(oldPassword, thirdPassword))
        assertTrue(repo.verifyPassword(thirdPassword))
        assertFalse(repo.verifyPassword(attackerPassword))
        assertFalse(repo.verifyPassword(oldPassword))
    }

    /** 4f. 换密码锁外算新包途中锁库（哪怕随后重新解锁）：旧包不动、旧密码仍有效、新密码不生效。 */
    @Test
    fun passwordChangeLockedWhileComputingNewWrapDoesNotApplyEvenAfterReunlock() {
        val repo = VaultSession.repo(app)
        val wrapFile = File(app.filesDir, "password.wrap")
        val bytesBefore = wrapFile.readBytes()
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        repo.wrapComputeGateForTest = {
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
        }
        var thrown: Throwable? = null
        val worker = Thread {
            try {
                repo.changePasswordWithOldPassword(oldPassword, newPassword)
            } catch (t: Throwable) {
                thrown = t
            }
        }
        worker.start()
        assertTrue(entered.await(5, TimeUnit.SECONDS))
        // 算新包途中锁库，再立刻用旧密码重新解锁
        synchronized(repo) {
            repo.lock()
            repo.unlockWithPassword(oldPassword)
        }
        release.countDown()
        worker.join(10_000)
        assertNotNull("锁库后旧换密请求必须失败", thrown)
        assertTrue("password.wrap 一个字节都不能变", bytesBefore.contentEquals(wrapFile.readBytes()))
        assertTrue(repo.verifyPassword(oldPassword))
        assertFalse(repo.verifyPassword(newPassword))
    }

    /** 4g. 原子写失败（临时文件建不出来 / 同目录只读）：旧 password.wrap 仍完整，旧密码仍能解锁。 */
    @Test
    fun passwordWrapWriteFailureKeepsOldWrapIntact() {
        val repo = VaultSession.repo(app)
        val wrapFile = File(app.filesDir, "password.wrap")
        val bytesBefore = wrapFile.readBytes()

        // (1) 注入：写同目录临时文件时失败（模拟空间不足 / 权限失败）
        val wrapObj = repo.let { r ->
            val f = VaultRepository::class.java.getDeclaredField("passwordWrap").apply { isAccessible = true }
            f.get(r) as PasswordWrap
        }
        val originalFactory = wrapObj.createStagingFile
        try {
            wrapObj.createStagingFile = { throw java.io.IOException("模拟临时文件创建失败") }
            assertThrows(java.io.IOException::class.java) {
                repo.changePasswordWithOldPassword(oldPassword, newPassword)
            }
            assertTrue("写临时文件失败后旧包必须完整", bytesBefore.contentEquals(wrapFile.readBytes()))
            assertTrue(repo.verifyPassword(oldPassword))
            assertFalse(repo.verifyPassword(newPassword))
            // 替换前失败（已写入临时文件但改名前中断）：临时文件清理，旧包原样
            wrapObj.createStagingFile = originalFactory
            wrapObj.beforeReplaceForTest = { throw java.io.IOException("模拟改名替换前失败") }
            assertThrows(java.io.IOException::class.java) {
                repo.changePasswordWithOldPassword(oldPassword, newPassword)
            }
            assertTrue(bytesBefore.contentEquals(wrapFile.readBytes()))
            assertTrue(app.filesDir.listFiles().orEmpty().none { it.name.startsWith("password.wrap.") && it.name.endsWith(".tmp") })
        } finally {
            wrapObj.createStagingFile = originalFactory
            wrapObj.beforeReplaceForTest = null
        }

        // (2) 实打实的只读目录（非 root 下生效）：仓库目录不可写时不能毁掉旧包
        if (!System.getProperty("user.name").equals("root", ignoreCase = true)) {
            // 先在一个可写库目录里建库、设密并解锁，然后把密码包文件放进只读的库目录来换密。
            val roDir = File(app.cacheDir, "ro-wrap-${System.nanoTime()}").apply { mkdirs() }
            val roWrapFile = File(roDir, "password.wrap")
            val roWrap = PasswordWrap(roWrapFile)
            val roRepo = VaultRepository(roDir, null, FakeKeyWrap(), roWrap)
            val code = VaultCrypto.newRecoveryCode()
            roRepo.create(code, sealBiometric = false)
            assertTrue(roRepo.setInitialPasswordInOnboarding(oldPassword))
            val roBefore = roWrapFile.readBytes()
            val roKeyProbe = File(roDir, "probe").apply { writeText("x") }
            roKeyProbe.delete()
            if (roDir.setWritable(false) && !roDir.canWrite()) {
                try {
                    assertThrows(java.io.IOException::class.java) {
                        roRepo.changePasswordWithOldPassword(oldPassword, newPassword)
                    }
                    assertTrue("只读目录写失败后旧包必须完整", roBefore.contentEquals(roWrapFile.readBytes()))
                    assertTrue(roRepo.verifyPassword(oldPassword))
                    assertFalse(roRepo.verifyPassword(newPassword))
                    // 旧密码仍能解锁：锁库后重开
                    roRepo.lock()
                    roRepo.unlockWithPassword(oldPassword)
                    assertTrue(roRepo.isUnlocked())
                } finally {
                    roDir.setWritable(true)
                }
            }
        }
    }

    /**
     * 4h. 已解锁后查看旧明文恢复码也必须验身：没凭证/旧的 authVia 字符串都拿不到，
     * 旧密码或强指纹验过后一次性凭证才放行；已解锁没密码走系统锁屏；没可用系统认证才维持现状。
     */
    @Test
    fun unlockedLegacyRecoveryRequiresVerificationAndNeverTrustsAuthViaString() {
        val pushes = AtomicInteger(0)
        val vm = newVm(hasBiometric = true, hasDeviceCredential = true, pushCounter = pushes)
        val repo = VaultSession.repo(app)
        // 旧明文文件里写的是当前库自己的恢复码（老用户场景），所以验身/直接放行都该看到它。
        val code = recoveryCode
        val legacyFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$code\n") }

        // 已解锁且有密码：直接放行入口不再有效（老的 ALLOW_DIRECT / AUTH_NONE 路径被堵）
        assertEquals(LegacyRecoveryAccess.REQUIRE_OLD_PASSWORD_OR_BIOMETRIC, vm.legacyRecoveryAccess())
        vm.openLegacyRecoveryWithoutAuth()
        shadowOf(Looper.getMainLooper()).idle()
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertTrue(legacyFile.exists())

        // 旧密码验错：弹层内报错，拿不到恢复码
        vm.promptLegacyRecoveryAuth()
        vm.submitLegacyRecoveryOldPassword("wrong-pass")
        awaitUntil("旧密码验错提示") { vm.state.value.legacyRecoveryAuthError.isNotBlank() && !vm.state.value.legacyRecoveryAuthBusy }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())

        // 旧密码验对：一次性凭证换出旧恢复码
        vm.submitLegacyRecoveryOldPassword(oldPassword)
        awaitUntil("旧密码验过后打开旧恢复码弹层") { vm.state.value.legacyRecoverySheetOpen }
        assertEquals(code, vm.state.value.legacyRecoveryCodeRevealed)
        vm.closeLegacyRecoveryMigration()

        // 强指纹路径：系统认证未通过不放行；通过才放行
        vm.promptLegacyRecoveryAuth()
        val bioId = vm.beginLegacyRecoveryBiometric()
        assertNotNull(bioId)
        vm.confirmLegacyRecoverySystemAuth(bioId!!, systemAuthPassed = false)
        awaitUntil("强指纹未通过提示") { vm.state.value.legacyRecoveryAuthError.isNotBlank() }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        vm.closeLegacyRecoveryAuthPrompt()

        vm.promptLegacyRecoveryAuth()
        val bioId2 = vm.beginLegacyRecoveryBiometric()
        assertNotNull(bioId2)
        vm.confirmLegacyRecoverySystemAuth(bioId2!!, systemAuthPassed = true)
        awaitUntil("强指纹通过后打开旧恢复码弹层") { vm.state.value.legacyRecoverySheetOpen }
        assertEquals(code, vm.state.value.legacyRecoveryCodeRevealed)
        vm.closeLegacyRecoveryMigration()

        // 锁库后再用旧指纹凭证：作废
        vm.promptLegacyRecoveryAuth()
        val staleId = vm.beginLegacyRecoveryBiometric()
        assertNotNull(staleId)
        vm.lockNow()
        repo.unlockWithPassword(oldPassword)
        vm.confirmLegacyRecoverySystemAuth(staleId!!, systemAuthPassed = true)
        shadowOf(Looper.getMainLooper()).idle()
        assertFalse("锁库后的旧认证凭证不得放行", vm.state.value.legacyRecoverySheetOpen)

        // 已解锁且没密码：走系统锁屏凭证；没系统认证时维持现状并带无锁屏说明
        repo.clearPasswordWithOldPassword(oldPassword)
        assertTrue(repo.isUnlocked())
        assertEquals(LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL, vm.legacyRecoveryAccess())
        val devId = vm.startLegacyRecoverySystemAuth(LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL)
        assertNotNull(devId)
        vm.confirmLegacyRecoverySystemAuth(devId!!, systemAuthPassed = true)
        awaitUntil("系统锁屏通过后打开旧恢复码弹层") { vm.state.value.legacyRecoverySheetOpen }
        assertEquals(code, vm.state.value.legacyRecoveryCodeRevealed)
        assertFalse(vm.state.value.legacyRecoveryNoLockscreenNote)
        vm.closeLegacyRecoveryMigration()

        val noLockVm = newVm(hasBiometric = false, hasDeviceCredential = false, pushCounter = pushes)
        assertEquals(LegacyRecoveryAccess.ALLOW_DIRECT, noLockVm.legacyRecoveryAccess())
        noLockVm.openLegacyRecoveryWithoutAuth()
        awaitUntil("没密码没锁屏且旧恢复码属于当前库：核对后打开弹层") { noLockVm.state.value.legacyRecoverySheetOpen }
        assertEquals(code, noLockVm.state.value.legacyRecoveryCodeRevealed)
        assertTrue(noLockVm.state.value.legacyRecoveryNoLockscreenNote)
        noLockVm.closeLegacyRecoveryMigration()

        // 锁着时的老路径不回退：有密码要先解锁；没密码没指纹、有系统锁屏走本机认证；
        // 系统明确没设锁屏才走核对后的直接放行。
        vm.lockNow()
        val lockedNoLockVm = newVm(hasBiometric = false, hasDeviceCredential = false, credentialStatus = DeviceCredentialStatus.NOT_SET_UP)
        assertEquals(LegacyRecoveryAccess.ALLOW_DIRECT, lockedNoLockVm.legacyRecoveryAccess())
        val lockedWithLockVm = newVm(hasBiometric = false, hasDeviceCredential = true, credentialStatus = DeviceCredentialStatus.AVAILABLE)
        assertEquals(LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH, lockedWithLockVm.legacyRecoveryAccess())
        // 用恢复码解锁后经引导补设一个密码，再锁库：有密码时要求先解锁
        repo.unlock(recoveryCode)
        repo.setInitialPasswordInOnboarding(newPassword)
        repo.lock()
        assertEquals(LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK, lockedNoLockVm.legacyRecoveryAccess())
        repo.unlockWithPassword(newPassword)
        repo.clearPasswordWithOldPassword(newPassword)
        repo.lock()
        assertEquals(LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH, lockedWithLockVm.legacyRecoveryAccess())
        val localId = lockedWithLockVm.startLegacyRecoverySystemAuth(LegacyRecoveryVaultAuthKind.LOCAL_AUTH)
        assertNotNull(localId)
        lockedWithLockVm.confirmLegacyRecoverySystemAuth(localId!!, systemAuthPassed = true)
        awaitUntil("锁着的老路径本机认证通过后打开旧恢复码") { lockedWithLockVm.state.value.legacyRecoverySheetOpen }
        assertEquals(code, lockedWithLockVm.state.value.legacyRecoveryCodeRevealed)
        assertFalse(lockedWithLockVm.state.value.legacyRecoveryNoLockscreenNote)
        lockedWithLockVm.closeLegacyRecoveryMigration()
        lockedNoLockVm.openLegacyRecoveryWithoutAuth()
        awaitUntil("锁着且没锁屏：核对旧恢复码属于当前库后放行并带说明") { lockedNoLockVm.state.value.legacyRecoverySheetOpen }
        assertTrue("没锁屏设备维持现状放行并带说明", lockedNoLockVm.state.value.legacyRecoveryNoLockscreenNote)
        legacyFile.delete()
    }

    /**
     * 4i. 没密码没锁屏的直接放行前必须核对旧恢复码属于当前库：
     * 原库 A 有密码并导出 → 导入另一份备份 B（旧密码包清掉，变成没密码没锁屏）→ 旧明文文件里还是 A 的恢复码。
     * 无论已解锁还是锁着，都拿不到 A 的恢复码、弹层不开、恢复码不进 state、旧文件删不掉。
     */
    @Test
    fun legacyRecoveryDirectPathRejectsCodeFromAnotherVaultWhenUnlockedOrLocked() {
        val repo = VaultSession.repo(app)
        // 原库 A：已设密码，导出密文备份；旧明文恢复码文件里写 A 的恢复码。
        val codeA = recoveryCode
        val backupA = repo.exportBytes()
        val legacyFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$codeA\n") }

        // 另一份备份 B（恢复码不同）：在独立目录建库后取出密文。
        val dirB = File(app.filesDir, "backup-b-${System.nanoTime()}").apply { mkdirs() }
        val codeB = VaultCrypto.newRecoveryCode()
        val repoB = VaultRepository(dirB, null, FakeKeyWrap(), PasswordWrap(File(dirB, "password.wrap")))
        repoB.create(codeB, sealBiometric = false)
        val backupB = repoB.exportBytes()
        // 导出原库 A 的备份后导入 B：旧密码包与旧指纹封存被清掉，变成没密码没锁屏。
        assertEquals(codeA, RecoveryStorage.readLegacyPlaintextRecovery(app.filesDir, null))
        assertTrue(backupA.isNotEmpty())
        repo.importBytes(backupB, codeB)
        assertTrue(repo.isUnlocked())
        assertFalse(repo.hasPassword())
        assertFalse(repo.canFingerprint())

        // 仓库层只读校验：B 的恢复码能解开当前库，A 的不能；且不写任何文件、不改库。
        assertTrue(repo.verifyRecoveryCodeForCurrentVault(codeB))
        assertFalse(repo.verifyRecoveryCodeForCurrentVault(codeA))
        assertFalse(repo.legacyRecoveryBelongsToCurrentVault())
        assertTrue(repo.isUnlocked())
        assertTrue(legacyFile.exists())

        val vm = newVm(hasBiometric = false, hasDeviceCredential = false, credentialStatus = DeviceCredentialStatus.NOT_SET_UP)
        assertEquals(LegacyRecoveryAccess.ALLOW_DIRECT, vm.legacyRecoveryAccess())
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("不属于当前库：提示且不打开弹层") {
            vm.state.value.toast == "这份旧恢复码属于以前的库，不属于当前的库" && !vm.state.value.legacyRecoveryChecking
        }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertFalse(vm.state.value.toString().contains(codeA))
        // 不许删：弹层没开，删除入口只提示先验身，旧文件仍在。
        vm.confirmDeleteLegacyRecoveryFiles()
        assertTrue(legacyFile.exists())
        assertFalse(vm.state.value.legacyRecoverySheetOpen)

        // 锁库后再试：同样拿不到。
        vm.lockNow()
        assertFalse(repo.isUnlocked())
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("锁着时不属于当前库：提示且不打开弹层") {
            vm.state.value.toast == "这份旧恢复码属于以前的库，不属于当前的库" && !vm.state.value.legacyRecoveryChecking
        }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertTrue(legacyFile.exists())
        vm.confirmDeleteLegacyRecoveryFiles()
        assertTrue(legacyFile.exists())

        // 用 B 的恢复码解锁后再试（已解锁状态）：仍拿不到 A 的恢复码。
        vm.unlock(codeB)
        awaitUntil("用 B 的恢复码解锁回到库") { repo.isUnlocked() && vm.state.value.screen != Screen.Unlock }
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("已解锁时不属于当前库：提示且不打开弹层") {
            vm.state.value.toast == "这份旧恢复码属于以前的库，不属于当前的库" && !vm.state.value.legacyRecoveryChecking
        }
        assertFalse(vm.state.value.legacyRecoverySheetOpen)
        assertTrue(vm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        assertTrue(legacyFile.exists())
    }

    /**
     * 4j. 没密码没锁屏但旧恢复码恰好是当前库的恢复码（老用户）：仍能查看（已解锁/锁着都行）；
     * 系统锁屏状态查询不明（UNKNOWN）时不放行、不显示恢复码，只提示稍后再试。
     */
    @Test
    fun legacyRecoveryDirectPathAllowsOwnCodeAndRejectsUnknownLockStatus() {
        val repo = VaultSession.repo(app)
        assertTrue(repo.clearPasswordWithOldPassword(oldPassword))
        val legacyFile = File(app.filesDir, RecoveryStorage.LEGACY_INTERNAL_FILENAME).apply { writeText("$recoveryCode\n") }
        assertTrue(repo.legacyRecoveryBelongsToCurrentVault())

        // 查询报错/不明：即使旧恢复码确实属于当前库也不放行，不显示、不删。
        val unknownVm = newVm(hasBiometric = false, hasDeviceCredential = false, credentialStatus = DeviceCredentialStatus.UNKNOWN)
        assertEquals(LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED, unknownVm.legacyRecoveryAccess())
        unknownVm.openLegacyRecoveryWithoutAuth()
        shadowOf(Looper.getMainLooper()).idle()
        assertEquals("暂时无法确认系统锁屏状态，请稍后再试", unknownVm.state.value.toast)
        assertFalse(unknownVm.state.value.legacyRecoverySheetOpen)
        assertTrue(unknownVm.state.value.legacyRecoveryCodeRevealed.isEmpty())
        unknownVm.confirmDeleteLegacyRecoveryFiles()
        assertTrue(legacyFile.exists())

        // 系统明确没设锁屏 + 旧恢复码属于当前库：已解锁时核对通过后放行并带无锁屏说明。
        val vm = newVm(hasBiometric = false, hasDeviceCredential = false, credentialStatus = DeviceCredentialStatus.NOT_SET_UP)
        assertEquals(LegacyRecoveryAccess.ALLOW_DIRECT, vm.legacyRecoveryAccess())
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("老用户没密码没锁屏且恢复码对得上：放行") { vm.state.value.legacyRecoverySheetOpen }
        assertEquals(recoveryCode, vm.state.value.legacyRecoveryCodeRevealed)
        assertTrue(vm.state.value.legacyRecoveryNoLockscreenNote)
        vm.closeLegacyRecoveryMigration()

        // 锁着时同样核对通过后放行。
        vm.lockNow()
        vm.openLegacyRecoveryWithoutAuth()
        awaitUntil("锁着的老用户恢复码对得上：放行") { vm.state.value.legacyRecoverySheetOpen }
        assertEquals(recoveryCode, vm.state.value.legacyRecoveryCodeRevealed)
        assertTrue(vm.state.value.legacyRecoveryNoLockscreenNote)
        vm.closeLegacyRecoveryMigration()

        // 有系统锁屏（AVAILABLE）：走系统锁屏认证，不直接放行。
        val withLockVm = newVm(hasBiometric = false, hasDeviceCredential = true, credentialStatus = DeviceCredentialStatus.AVAILABLE)
        vm.lockNow()
        withLockVm.openLegacyRecoveryWithoutAuth()
        shadowOf(Looper.getMainLooper()).idle()
        assertFalse(withLockVm.state.value.legacyRecoverySheetOpen)
        assertTrue(withLockVm.state.value.legacyRecoveryCodeRevealed.isEmpty())
    }

    /** 4k. 界面层：新包算完、还没提交时用户关掉弹层（真的取消）：旧包字节不变、不提示成功、不推送。 */
    @Test
    fun passwordChangeCancelledAfterNewWrapPreparedDoesNotReportSuccess() {
        val pushes = AtomicInteger(0)
        val vm = newVm(hasBiometric = false, pushCounter = pushes)
        val repo = VaultSession.repo(app)
        val wrapFile = File(app.filesDir, "password.wrap")
        val bytesBefore = wrapFile.readBytes()
        val entered = CountDownLatch(1)
        val release = CountDownLatch(1)
        var worker: Thread? = null
        repo.preparedWrapGateForTest = {
            worker = Thread.currentThread()
            entered.countDown()
            release.await(10, TimeUnit.SECONDS)
        }

        vm.openPasswordSheet()
        vm.changePasswordWithOldPassword(oldPassword, newPassword, newPassword)
        assertTrue("新包必须已经算好、停在提交之前", entered.await(5, TimeUnit.SECONDS))
        // 新包已算完但还没提交：用户点取消关掉弹层。
        vm.closePasswordSheet()
        release.countDown()
        worker!!.join(10_000)
        shadowOf(Looper.getMainLooper()).idle()

        assertTrue("取消后 password.wrap 一个字节都不能变", bytesBefore.contentEquals(wrapFile.readBytes()))
        assertTrue(repo.verifyPassword(oldPassword))
        assertFalse(repo.verifyPassword(newPassword))
        assertEquals("取消未写入，不能推送", 0, pushes.get())
        assertNotEquals("取消未写入，不能提示成功", "解锁密码已更新", vm.state.value.toast)
        assertFalse(vm.state.value.passwordSheetOpen)
        assertTrue("旧密码仍有效，hasPassword 仍为 true", vm.state.value.hasPassword)
        assertTrue(app.filesDir.listFiles().orEmpty().none { it.name.startsWith("password.wrap.") && it.name.endsWith(".tmp") })
    }

    /**
     * 4l. 写成功就要如实显示：写盘成功之后、回主线程提示之前锁库（或弹层已被取消），
     * 界面仍要提示「已更新」并更新 hasPassword；此时已锁库则不推送。
     */
    @Test
    fun passwordWriteSuccessStillShownWhenLockedOrCancelledBeforeMainCallback() {
        val repo = VaultSession.repo(app)

        // (1) 写成功之后、提示之前弹层被关（取消/序号变了）：仍提示成功、更新 hasPassword，推送照常（仍解锁未换代次）。
        val pushes1 = AtomicInteger(0)
        val vm1 = newVm(hasBiometric = false, pushCounter = pushes1)
        val entered1 = CountDownLatch(1)
        val release1 = CountDownLatch(1)
        var worker1: Thread? = null
        vm1.passwordWriteDoneGateForTest = {
            worker1 = Thread.currentThread()
            entered1.countDown()
            release1.await(10, TimeUnit.SECONDS)
        }
        vm1.openPasswordSheet()
        vm1.changePasswordWithOldPassword(oldPassword, newPassword, newPassword)
        assertTrue("等写盘成功", entered1.await(5, TimeUnit.SECONDS))
        vm1.closePasswordSheet()
        release1.countDown()
        worker1!!.join(10_000)
        shadowOf(Looper.getMainLooper()).idle()
        awaitUntil("写成功后关弹层仍提示已更新") { vm1.state.value.toast == "解锁密码已更新" }
        assertTrue(vm1.state.value.hasPassword)
        assertFalse(vm1.state.value.passwordSheetOpen)
        assertTrue(repo.verifyPassword(newPassword))
        assertEquals(1, pushes1.get())

        // (2) 写成功之后、提示之前锁库：仍提示「已更新」并更新 hasPassword，但绝不推送（留到下次开库同步）。
        val pushes2 = AtomicInteger(0)
        val vm2 = newVm(hasBiometric = false, pushCounter = pushes2)
        val entered2 = CountDownLatch(1)
        val release2 = CountDownLatch(1)
        var worker2: Thread? = null
        vm2.passwordWriteDoneGateForTest = {
            worker2 = Thread.currentThread()
            entered2.countDown()
            release2.await(10, TimeUnit.SECONDS)
        }
        vm2.openPasswordSheet()
        vm2.changePasswordWithOldPassword(newPassword, attackerPassword, attackerPassword)
        assertTrue("等写盘成功", entered2.await(5, TimeUnit.SECONDS))
        vm2.lockNow()
        release2.countDown()
        worker2!!.join(10_000)
        shadowOf(Looper.getMainLooper()).idle()
        awaitUntil("写成功后锁库仍提示已更新") { vm2.state.value.toast == "解锁密码已更新" }
        assertTrue(vm2.state.value.hasPassword)
        assertFalse(repo.isUnlocked())
        assertEquals("已锁库不推送", 0, pushes2.get())
        // 重新解锁后新密码生效（下次开库 openVault 会 syncVault）。
        repo.unlockWithPassword(attackerPassword)
        assertTrue(repo.verifyPassword(attackerPassword))

        // (3) 清除密码写成功之后锁库：提示「已清除」、hasPassword=false、不推送。
        val pushes3 = AtomicInteger(0)
        val vm3 = newVm(hasBiometric = false, pushCounter = pushes3)
        val entered3 = CountDownLatch(1)
        val release3 = CountDownLatch(1)
        var worker3: Thread? = null
        vm3.passwordWriteDoneGateForTest = {
            worker3 = Thread.currentThread()
            entered3.countDown()
            release3.await(10, TimeUnit.SECONDS)
        }
        vm3.openPasswordSheet()
        vm3.clearPasswordWithOldPassword(attackerPassword)
        assertTrue("等清密码写盘成功", entered3.await(5, TimeUnit.SECONDS))
        vm3.lockNow()
        release3.countDown()
        worker3!!.join(10_000)
        shadowOf(Looper.getMainLooper()).idle()
        awaitUntil("清密码写成功后锁库仍提示已清除") { vm3.state.value.toast == "解锁密码已清除" }
        assertFalse(vm3.state.value.hasPassword)
        assertFalse(repo.hasPassword())
        assertFalse(repo.isUnlocked())
        assertEquals(0, pushes3.get())
    }

    /** 6. 旧版本生成的 v=1 password.wrap 格式，新版本能正常解锁、校验与更换。 */
    @Test
    fun legacyV1PasswordWrapRemainsFullyCompatible() {
        val dir = File(app.filesDir, "legacy-wrap-compat").apply {
            deleteRecursively()
            mkdirs()
        }
        val legacyCode = VaultCrypto.newRecoveryCode()
        val wrapFile = File(dir, "password.wrap")
        val repo = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(wrapFile))
        repo.create(legacyCode, sealBiometric = false)
        // 用反射取出 vault key，严格按已发布旧版本的 v=1 JSON 规范手写一份 password.wrap（不调用新版 wrap 逻辑）
        val keyField = VaultRepository::class.java.getDeclaredField("key").apply { isAccessible = true }
        val vaultKey = (keyField.get(repo) as ByteArray).copyOf()
        val salt = ByteArray(16).also { SecureRandom().nextBytes(it) }
        val pwBytes = oldPassword.toByteArray(Charsets.UTF_8)
        val derived = VaultCrypto.deriveKey(pwBytes, salt, 3, 64 * 1024)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(derived, "AES"))
        cipher.updateAAD("easy-unlocker-password-wrap".toByteArray(Charsets.UTF_8))
        val ct = cipher.doFinal(vaultKey)
        val legacyJson = JSONObject()
            .put("v", 1)
            .put("kdf", "argon2id")
            .put("salt", VaultCrypto.b64(salt))
            .put("ops", 3)
            .put("memKiB", 64 * 1024)
            .put("iv", VaultCrypto.b64(cipher.iv))
            .put("ct", VaultCrypto.b64(ct))
            .toString()
        wrapFile.writeText(legacyJson)
        derived.fill(0)
        vaultKey.fill(0)
        pwBytes.fill(0)

        // 新版本必须能用旧密码解开、校验，并平滑更换为新密码
        repo.lock()
        repo.unlockWithPassword(oldPassword)
        assertTrue(repo.isUnlocked())
        assertTrue(repo.verifyPassword(oldPassword))
        assertTrue(repo.changePasswordWithOldPassword(oldPassword, newPassword))
        assertTrue(repo.verifyPassword(newPassword))
        assertFalse(repo.verifyPassword(oldPassword))
    }
}
