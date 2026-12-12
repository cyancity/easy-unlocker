package io.github.cyancity.easyunlocker

import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/**
 * setAutoLock 那道闸（AppViewModel 层）：放宽「自动上锁」必须先按指纹，收紧直接生效。
 * 这里直接测 VM 用的同一个判断，并按 setAutoLock 的走向模拟选中后的值。
 */
class AutoLockBiometricGateTest {
    /** 照 AppViewModel.setAutoLock 的走向：被拒就保持原值，放行才换到新值。 */
    private fun chosenAfterApplying(
        from: AutoLockTimeout,
        to: AutoLockTimeout,
        via: String = ApprovalPolicy.VIA_NONE,
    ): AutoLockTimeout = if (autoLockBlockedReason(from, to, via) != null) from else to

    @Test fun looseningWithoutBiometricIsRejected() {
        // 1 分钟 → 5 分钟、5 分钟 → 直到关闭 App：没按指纹都不许。
        assertEquals(AutoLockTimeout.ONE_MINUTE, chosenAfterApplying(AutoLockTimeout.ONE_MINUTE, AutoLockTimeout.FIVE_MINUTES))
        assertEquals(AutoLockTimeout.FIVE_MINUTES, chosenAfterApplying(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.NEVER))
        assertEquals(
            "放宽自动上锁要先验一次指纹",
            autoLockBlockedReason(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.NEVER, ApprovalPolicy.VIA_NONE),
        )
    }

    @Test fun looseningAfterBiometricApplies() {
        assertEquals(
            AutoLockTimeout.NEVER,
            chosenAfterApplying(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.NEVER, ApprovalPolicy.VIA_BIOMETRIC),
        )
        assertNull(
            autoLockBlockedReason(AutoLockTimeout.IMMEDIATE, AutoLockTimeout.FIFTEEN_MINUTES, ApprovalPolicy.VIA_BIOMETRIC),
        )
    }

    @Test fun tighteningAppliesImmediately() {
        // 收紧不需要指纹，也不该提示。
        assertEquals(AutoLockTimeout.IMMEDIATE, chosenAfterApplying(AutoLockTimeout.NEVER, AutoLockTimeout.IMMEDIATE))
        assertEquals(AutoLockTimeout.FIVE_MINUTES, chosenAfterApplying(AutoLockTimeout.FIFTEEN_MINUTES, AutoLockTimeout.FIVE_MINUTES))
        assertNull(autoLockBlockedReason(AutoLockTimeout.NEVER, AutoLockTimeout.ONE_MINUTE, ApprovalPolicy.VIA_NONE))
    }

    @Test fun deviceCredentialOrPasswordIsNotEnough() {
        // 只有指纹算；设备密码 / 密码解锁这条路不算「刚按过指纹」。
        for (via in listOf(ApprovalPolicy.VIA_DEVICE_CREDENTIAL, ApprovalPolicy.VIA_PASSWORD, ApprovalPolicy.VIA_NONE)) {
            assertEquals(
                AutoLockTimeout.FIVE_MINUTES,
                chosenAfterApplying(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.FIFTEEN_MINUTES, via),
            )
        }
    }

    @Test fun sameValueAndUpgradedDefaultStayQuiet() {
        // 点同一档不弹；升级后第一次进来就选中默认值（直到关闭 App）也不算改宽松。
        assertNull(autoLockBlockedReason(AutoLockTimeout.NEVER, AutoLockTimeout.NEVER, ApprovalPolicy.VIA_NONE))
        assertNull(
            autoLockBlockedReason(
                AutoLockTimeout.fromKey(null),
                AutoLockTimeout.fromKey(null),
                ApprovalPolicy.VIA_NONE,
            ),
        )
    }
}
