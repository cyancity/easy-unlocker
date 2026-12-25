package io.github.cyancity.easyunlocker.data

import android.content.Context
import android.os.Build
import androidx.biometric.BiometricManager

/**
 * 系统锁屏/生物识别可用性的三态结果：
 * - [AVAILABLE]：系统明确回答可以用（BIOMETRIC_SUCCESS）；
 * - [NOT_SET_UP]：系统明确回答没设锁屏（BIOMETRIC_ERROR_NONE_ENROLLED）；
 * - [UNKNOWN]：其余错误码、状态不明或查询抛异常——绝不能当成「没锁屏」放行。
 */
enum class DeviceCredentialStatus {
    AVAILABLE,
    NOT_SET_UP,
    UNKNOWN,
}

/**
 * 「这台手机有没有可用的强指纹 / 系统锁屏认证」的唯一判断，给 ViewModel 与 MainActivity 共用：
 *
 * - 放宽自动上锁时决定走指纹还是走解锁密码；
 * - 设置/更换/清除解锁密码时决定可用的系统认证方式；
 * - 指纹/锁屏弹层自己判断能不能弹（MainActivity）；
 * - 查看旧恢复码的「没密码没锁屏直接放行」只认 [DeviceCredentialStatus.NOT_SET_UP]。
 *
 * 两处各自拼 authenticators 时，一边说有一边说没有，界面就会静默什么都不弹；
 * 所以参数和判断都收在这里，谁问都同一个答案。
 */
object BiometricCheck {
    /** 强生物识别（指纹/面容），和指纹弹层用的那组完全一致。 */
    val strongAuthenticators: Int = BiometricManager.Authenticators.BIOMETRIC_STRONG

    /** 生物识别或系统锁屏凭证（PIN/图案/锁屏密码），按 SDK 版本适配。 */
    fun deviceCredentialAuthenticators(sdkInt: Int = Build.VERSION.SDK_INT): Int =
        RecoveryStorage.localAuthAuthenticatorsForSdk(
            sdkInt = sdkInt,
            biometricStrong = BiometricManager.Authenticators.BIOMETRIC_STRONG,
            biometricWeak = BiometricManager.Authenticators.BIOMETRIC_WEAK,
            deviceCredential = BiometricManager.Authenticators.DEVICE_CREDENTIAL,
        )

    /** 查不了（老系统、系统服务异常）就当没有：宁可让人走解锁密码或恢复码，也别指望弹不出来的指纹。 */
    fun strongAvailable(context: Context): Boolean = try {
        BiometricManager.from(context).canAuthenticate(strongAuthenticators) == BiometricManager.BIOMETRIC_SUCCESS
    } catch (e: Exception) {
        false
    }

    /** 把系统 canAuthenticate 的返回码归成三态：只有明确「没设锁屏」才算 NOT_SET_UP。 */
    fun deviceCredentialStatusFrom(code: Int): DeviceCredentialStatus = when (code) {
        BiometricManager.BIOMETRIC_SUCCESS -> DeviceCredentialStatus.AVAILABLE
        BiometricManager.BIOMETRIC_ERROR_NONE_ENROLLED -> DeviceCredentialStatus.NOT_SET_UP
        else -> DeviceCredentialStatus.UNKNOWN
    }

    /** 三态查询：查询本身抛异常也归为 UNKNOWN，不当成没锁屏。 */
    fun deviceCredentialStatusOf(query: () -> Int): DeviceCredentialStatus = try {
        deviceCredentialStatusFrom(query())
    } catch (e: Exception) {
        DeviceCredentialStatus.UNKNOWN
    }

    /** 系统锁屏/生物识别认证的三态可用性；报错或状态不明都是 UNKNOWN（fail-closed）。 */
    fun deviceCredentialStatus(context: Context): DeviceCredentialStatus =
        deviceCredentialStatusOf { BiometricManager.from(context).canAuthenticate(deviceCredentialAuthenticators()) }

    /** 是否开启了可用的系统锁屏/生物识别认证；查不了按未开启处理（fail-closed，回退到恢复码）。 */
    fun deviceCredentialAvailable(context: Context): Boolean =
        deviceCredentialStatus(context) == DeviceCredentialStatus.AVAILABLE
}
