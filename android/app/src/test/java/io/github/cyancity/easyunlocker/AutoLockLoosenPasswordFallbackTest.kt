package io.github.cyancity.easyunlocker

import android.app.Application
import android.os.Looper
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.AutoLockProof
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

/**
 * 放宽自动上锁那道闸：有可用指纹时照 #95 只认指纹；没有可用指纹时改用保险库解锁密码。
 *
 * 全走真的 AppViewModel（真 SharedPreferences、真主线程回调）和真的 VaultRepository：
 * 密码验证走保险库现有的解锁校验（VaultRepository.verifyPassword，拿密码解一层 wrap 比对钥匙），
 * 不另存密码、不比明文。
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class AutoLockLoosenPasswordFallbackTest {
    private lateinit var app: Application
    private val password = "vault-pw-1234"
    private val wrongPassword = "nope-nope-nope"
    private val WRONG_PASSWORD_INLINE = "密码不对，请再试一次"

    @Before
    fun setUp() {
        app = RuntimeEnvironment.getApplication()
        // 每个测试一块新库、一套新的上锁计时：这些是进程级单例。
        VaultSession.resetForTests()
        val repo = VaultSession.repo(app)
        repo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        repo.setInitialPasswordInOnboarding(password)
        assertTrue(repo.isUnlocked())
        Prefs(app).autoLock = AutoLockTimeout.FIVE_MINUTES
    }

    /** 造一个 VM；[hasBiometric] 就是这台手机有没有可用的强指纹。 */
    private fun newVm(hasBiometric: Boolean): AppViewModel =
        AppViewModel(app).also { it.usableBiometric = { hasBiometric } }

    /** 等 VM 后台线程算完、主线程回调落地。 */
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

    /** 验收第一条：没指纹时先问密码，不是直接改、也不是那条「请先录入指纹」的提示。 */
    @Test
    fun noBiometricLooseningAsksForUnlockPassword() {
        val vm = newVm(hasBiometric = false)
        assertEquals(AutoLockProof.NONE, vm.autoLockProofFor(AutoLockTimeout.IMMEDIATE))
        assertEquals(AutoLockProof.NONE, vm.autoLockProofFor(AutoLockTimeout.FIVE_MINUTES))
        assertEquals(AutoLockProof.PASSWORD, vm.autoLockProofFor(AutoLockTimeout.FIFTEEN_MINUTES))
        assertEquals(AutoLockProof.PASSWORD, vm.autoLockProofFor(AutoLockTimeout.NEVER))

        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, vm.state.value.autoLockPasswordTarget)
        // 还没输密码，档位一动不动。
        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertTrue("不该提示", vm.state.value.toast.isBlank())
    }

    /** 取消：什么都不变。 */
    @Test
    fun cancellingThePasswordDialogChangesNothing() {
        val vm = newVm(hasBiometric = false)
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.cancelAutoLockPassword()

        assertNull(vm.state.value.autoLockPasswordTarget)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, VaultSession.autoLock.timeout)
        assertTrue("不该提示", vm.state.value.toast.isBlank())
    }

    /** 输错：弹层里亮出「密码不对，请再试一次」，档位不变，框还开着让重输；不靠 Toast。 */
    @Test
    fun wrongPasswordKeepsTheOldTimeoutAndShowsInlineError() {
        val vm = newVm(hasBiometric = false)
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(wrongPassword)

        awaitUntil("弹层里出现错误字") { vm.state.value.autoLockPasswordError.isNotBlank() }
        assertEquals(WRONG_PASSWORD_INLINE, vm.state.value.autoLockPasswordError)
        // 错误字必须和弹层同时在，才有地方显示——Toast 会被弹层盖住。
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, vm.state.value.autoLockPasswordTarget)
        assertTrue("不靠 Toast", vm.state.value.toast.isBlank())
        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, VaultSession.autoLock.timeout)
    }

    /** 再次输入就把错误字清掉，不再顶着一行红字让人以为又错了。 */
    @Test
    fun typingAgainClearsTheInlineError() {
        val vm = newVm(hasBiometric = false)
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(wrongPassword)
        awaitUntil("弹层里出现错误字") { vm.state.value.autoLockPasswordError.isNotBlank() }

        vm.clearAutoLockPasswordError()

        assertTrue(vm.state.value.autoLockPasswordError.isBlank())
        // 弹层还开着，档位还是原值：清掉的是错误字，不是这次要改的目标。
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, vm.state.value.autoLockPasswordTarget)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
    }

    /** 输错再输对：照样生效。 */
    @Test
    fun wrongThenRightPasswordApplies() {
        val vm = newVm(hasBiometric = false)
        vm.askAutoLockPassword(AutoLockTimeout.NEVER)
        vm.confirmAutoLockPassword(wrongPassword)
        awaitUntil("弹层里出现错误字") { vm.state.value.autoLockPasswordError.isNotBlank() }

        vm.confirmAutoLockPassword(password)
        awaitUntil("档位改成直到关闭 App") { vm.state.value.autoLock == AutoLockTimeout.NEVER }
        assertEquals(AutoLockTimeout.NEVER, Prefs(app).autoLock)
        assertNull(vm.state.value.autoLockPasswordTarget)
        assertTrue("落地后错误字一起清掉", vm.state.value.autoLockPasswordError.isBlank())
    }

    /** 输对：生效，且重新开 App（新进程 = 新 VM，库已锁）读回来的还是新档位。 */
    @Test
    fun rightPasswordLoosensAndSurvivesARestart() {
        val vm = newVm(hasBiometric = false)
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(password)

        awaitUntil("档位改成 15 分钟") { vm.state.value.autoLock == AutoLockTimeout.FIFTEEN_MINUTES }
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, VaultSession.autoLock.timeout)
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, Prefs(app).autoLock)

        // 杀进程重开：库锁着，界面回到解锁页，档位从 SharedPreferences 读回来。
        VaultSession.repo(app).lock()
        val reopened = newVm(hasBiometric = false)
        assertEquals(Screen.Unlock, reopened.state.value.screen)
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, reopened.state.value.autoLock)
    }

    /** 改严（含立刻）照旧直接生效，不弹任何验证。 */
    @Test
    fun tighteningAppliesImmediatelyWithoutAnyVerification() {
        Prefs(app).autoLock = AutoLockTimeout.NEVER
        val vm = newVm(hasBiometric = false)

        vm.setAutoLock(AutoLockTimeout.IMMEDIATE)

        assertEquals(AutoLockTimeout.IMMEDIATE, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.IMMEDIATE, Prefs(app).autoLock)
        assertEquals(AutoLockTimeout.IMMEDIATE, VaultSession.autoLock.timeout)
        assertNull(vm.state.value.autoLockPasswordTarget)
        assertTrue("不该提示", vm.state.value.toast.isBlank())
    }

    /** 有指纹时和 #95 一样：只认指纹，密码 / 设备锁屏 / 空手都不算，也不会弹密码框。 */    @Test
    fun withBiometricOnlyFingerprintCanLoosen() {
        val vm = newVm(hasBiometric = true)
        assertEquals(AutoLockProof.BIOMETRIC, vm.autoLockProofFor(AutoLockTimeout.FIFTEEN_MINUTES))

        for (via in listOf(
            ApprovalPolicy.VIA_NONE,
            ApprovalPolicy.VIA_PASSWORD,
            ApprovalPolicy.VIA_DEVICE_CREDENTIAL,
        )) {
            vm.setAutoLock(AutoLockTimeout.FIFTEEN_MINUTES, via)
            assertEquals(via, AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
            assertEquals(via, "放宽自动上锁要先验一次指纹", vm.state.value.toast)
            assertEquals(via, AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        }

        // 有指纹的设备不该走密码这条路。
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        assertNull(vm.state.value.autoLockPasswordTarget)

        // 按过指纹就生效。
        vm.setAutoLock(AutoLockTimeout.FIFTEEN_MINUTES, ApprovalPolicy.VIA_BIOMETRIC)
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIFTEEN_MINUTES, Prefs(app).autoLock)
    }

    /**
     * 没可用指纹时 `setAutoLock(更宽, VIA_PASSWORD)` 也不能晃过闸：
     * 密码的证明只能从 confirmAutoLockPassword 内部出来，不能靠对外接口传一个 via。
     */
    @Test
    fun passwordViaCannotBypassTheGate() {
        val vm = newVm(hasBiometric = false)
        vm.setAutoLock(AutoLockTimeout.FIFTEEN_MINUTES, ApprovalPolicy.VIA_PASSWORD)

        assertEquals(AutoLockTimeout.FIVE_MINUTES, vm.state.value.autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, Prefs(app).autoLock)
        assertEquals(AutoLockTimeout.FIVE_MINUTES, VaultSession.autoLock.timeout)
        assertEquals("放宽自动上锁要先验一次指纹", vm.state.value.toast)
        assertNull(vm.state.value.autoLockPasswordTarget)
    }

    /** 密码不进状态、不落盘。 */
    @Test
    fun passwordNeverLandsInStateOrOnDisk() {
        val vm = newVm(hasBiometric = false)
        vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
        vm.confirmAutoLockPassword(wrongPassword)
        awaitUntil("弹层里出现错误字") { vm.state.value.autoLockPasswordError.isNotBlank() }
        vm.confirmAutoLockPassword(password)
        awaitUntil("档位改成 15 分钟") { vm.state.value.autoLock == AutoLockTimeout.FIFTEEN_MINUTES }

        for (secret in listOf(password, wrongPassword)) {
            assertFalse("状态里不该有密码", vm.state.value.toString().contains(secret))
            val leaked = app.filesDir.walkTopDown().filter { it.isFile }.any { f ->
                runCatching { f.readBytes().toString(Charsets.ISO_8859_1).contains(secret) }.getOrDefault(false)
            }
            assertFalse("库目录里不该有明文密码：${secret}", leaked)
        }
    }

    /** 这个 App 的解锁页没有连续输错限流，密码这条路也就没有：这条测试把这个事实钉住，改天加限流会失败提醒。 */
    @Test
    fun noRateLimitToday() {
        val vm = newVm(hasBiometric = false)
        val wrongTries = 5
        repeat(wrongTries) { i ->
            vm.askAutoLockPassword(AutoLockTimeout.FIFTEEN_MINUTES)
            vm.confirmAutoLockPassword("wrong-$i")
            awaitUntil("第 ${i + 1} 次输错的错误字") { vm.state.value.autoLockPasswordError.isNotBlank() }
            vm.clearAutoLockPasswordError()
        }
        // 连着错这么多次，密码对了还能改：沿用的是解锁页现状（没有限流）。
        vm.confirmAutoLockPassword(password)
        awaitUntil("档位改成 15 分钟") { vm.state.value.autoLock == AutoLockTimeout.FIFTEEN_MINUTES }
    }
}
