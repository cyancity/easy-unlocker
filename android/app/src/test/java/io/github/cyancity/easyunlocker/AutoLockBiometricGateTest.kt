package io.github.cyancity.easyunlocker

import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.AutoLockChanger
import io.github.cyancity.easyunlocker.data.AutoLockProof
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/**
 * 那道闸的规矩（纯逻辑，不起 Android）：改严随时可以；改宽松必须先过一道验证。
 * 有可用指纹时只认指纹（#95 的规矩不变）；没有可用指纹时改用解锁密码。
 */
class AutoLockBiometricGateTest {
    private fun changer(from: AutoLockTimeout, hasBiometric: Boolean = true) = AutoLockChanger(
        current = { from },
        hasBiometric = { hasBiometric },
        verifyPassword = { false },
    )

    /** 照 AppViewModel.setAutoLock 的走向：闸不过就保持原值，放行才换到新值。 */
    private fun chosenAfterApplying(
        from: AutoLockTimeout,
        to: AutoLockTimeout,
        via: String = ApprovalPolicy.VIA_NONE,
        hasBiometric: Boolean = true,
    ): AutoLockTimeout =
        if (changer(from, hasBiometric).blockedReason(to, AutoLockProof.of(via)) != null) from else to

    @Test
    fun looseningWithoutBiometricIsRejected() {
        // 1 分钟 → 5 分钟、5 分钟 → 直到关闭 App：没按指纹都不许。
        assertEquals(AutoLockTimeout.ONE_MINUTE, chosenAfterApplying(AutoLockTimeout.ONE_MINUTE, AutoLockTimeout.FIVE_MINUTES))
        assertEquals(AutoLockTimeout.FIVE_MINUTES, chosenAfterApplying(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.NEVER))
        assertEquals(
            "放宽自动上锁要先验一次指纹",
            changer(AutoLockTimeout.FIVE_MINUTES).blockedReason(AutoLockTimeout.NEVER, AutoLockProof.NONE),
        )
    }

    @Test
    fun looseningAfterBiometricApplies() {
        assertEquals(
            AutoLockTimeout.NEVER,
            chosenAfterApplying(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.NEVER, ApprovalPolicy.VIA_BIOMETRIC),
        )
        assertNull(
            changer(AutoLockTimeout.IMMEDIATE).blockedReason(AutoLockTimeout.FIFTEEN_MINUTES, AutoLockProof.BIOMETRIC),
        )
    }

    @Test
    fun tighteningAppliesImmediately() {
        // 收紧不需要验证，也不该提示。
        assertEquals(AutoLockTimeout.IMMEDIATE, chosenAfterApplying(AutoLockTimeout.NEVER, AutoLockTimeout.IMMEDIATE))
        assertEquals(AutoLockTimeout.FIVE_MINUTES, chosenAfterApplying(AutoLockTimeout.FIFTEEN_MINUTES, AutoLockTimeout.FIVE_MINUTES))
        assertNull(changer(AutoLockTimeout.NEVER).blockedReason(AutoLockTimeout.ONE_MINUTE, AutoLockProof.NONE))
    }

    @Test
    fun deviceCredentialOrPasswordIsNotEnoughWhenBiometricIsAvailable() {
        // 有指纹的设备上只有指纹算；设备锁屏 / 密码都不算「刚按过指纹」。
        for (via in listOf(ApprovalPolicy.VIA_DEVICE_CREDENTIAL, ApprovalPolicy.VIA_PASSWORD, ApprovalPolicy.VIA_NONE)) {
            assertEquals(
                AutoLockTimeout.FIVE_MINUTES,
                chosenAfterApplying(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.FIFTEEN_MINUTES, via),
            )
        }
    }

    @Test
    fun sameValueAndUpgradedDefaultStayQuiet() {
        // 点同一档不弹；升级后第一次进来就选中默认值（直到关闭 App）也不算改宽松。
        assertNull(changer(AutoLockTimeout.NEVER).blockedReason(AutoLockTimeout.NEVER, AutoLockProof.NONE))
        assertNull(
            changer(AutoLockTimeout.fromKey(null))
                .blockedReason(AutoLockTimeout.fromKey(null), AutoLockProof.NONE),
        )
    }

    @Test
    fun passwordPathOnlyWhenBiometricIsMissing() {
        // 没有可用指纹：闸只放行指纹（真实设备上这时根本到不了这条路），
        // 密码能否落地由 AutoLockChanger.passwordError 算，不靠 blockedReason 放行。
        val phone = changer(AutoLockTimeout.FIVE_MINUTES, hasBiometric = false)
        assertEquals("放宽自动上锁要先验一次指纹", phone.blockedReason(AutoLockTimeout.FIFTEEN_MINUTES, AutoLockProof.NONE))
        assertEquals(
            "密码这道不能靠 proof 传进来就过闸",
            "放宽自动上锁要先验一次指纹",
            phone.blockedReason(AutoLockTimeout.FIFTEEN_MINUTES, AutoLockProof.PASSWORD),
        )

        // 密码这条路也只对「改宽松」有意义，改严不需要它。
        assertEquals(AutoLockProof.NONE, phone.proofFor(AutoLockTimeout.ONE_MINUTE))
    }

    @Test
    fun viaPasswordNeverPassesTheGate() {
        // setAutoLock 只把 via 映成 BIOMETRIC / NONE：VIA_PASSWORD 不能变成一个能过闸的证明。
        assertEquals(AutoLockProof.NONE, AutoLockProof.of(ApprovalPolicy.VIA_PASSWORD))
        assertEquals(AutoLockProof.NONE, AutoLockProof.of(ApprovalPolicy.VIA_DEVICE_CREDENTIAL))
        assertEquals(AutoLockProof.BIOMETRIC, AutoLockProof.of(ApprovalPolicy.VIA_BIOMETRIC))

        for (hasBiometric in listOf(true, false)) {
            val gate = changer(AutoLockTimeout.FIVE_MINUTES, hasBiometric = hasBiometric)
            assertEquals(
                "hasBiometric=$hasBiometric",
                "放宽自动上锁要先验一次指纹",
                gate.blockedReason(AutoLockTimeout.FIFTEEN_MINUTES, AutoLockProof.of(ApprovalPolicy.VIA_PASSWORD)),
            )
        }
    }
}
