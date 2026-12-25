package io.github.cyancity.easyunlocker.data

import android.app.KeyguardManager
import android.content.Context
import android.os.Build
import androidx.biometric.BiometricManager

/**
 * 系统锁屏/生物识别可用性的三态结果：
 * - [AVAILABLE]：系统明确有锁屏且 canAuthenticate 返回 BIOMETRIC_SUCCESS；
 * - [NOT_SET_UP]：KeyguardManager.isDeviceSecure 明确为 false（没设系统锁屏）；
 * - [UNKNOWN]：取不到系统服务、查询抛异常、isDeviceSecure=true 但 canAuthenticate 未成功——绝不能当成「没锁屏」放行。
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

    /**
     * 把 KeyguardManager.isDeviceSecure 的结果和 canAuthenticate 返回码归成三态。
     *
     * 安卓 12 起平台 PreAuthInfo 的返回顺序变了：没设 PIN/锁屏的设备上 canAuthenticate 可能回
     * BIOMETRIC_ERROR_HW_UNAVAILABLE(1) 或 BIOMETRIC_ERROR_NO_HARDWARE(12)，只看返回码会误判成 UNKNOWN
     * 而一直提示「请稍后再试」。所以先看 KeyguardManager.isDeviceSecure：
     * - 明确 false：没设系统锁屏，直接 NOT_SET_UP（不管 canAuthenticate 回什么错误码）；
     * - true：确实有锁屏，再要求 canAuthenticate 明确成功（BIOMETRIC_SUCCESS）才 AVAILABLE，其余都 UNKNOWN；
     * - null（取不到系统服务）或抛错：UNKNOWN，绝不当成没锁屏（fail-closed）。
     */
    fun deviceCredentialStatusFrom(
        keyguardSecure: Boolean?,
        canAuthenticateResult: Int,
    ): DeviceCredentialStatus = when (keyguardSecure) {
        false -> DeviceCredentialStatus.NOT_SET_UP
        true -> if (canAuthenticateResult == BiometricManager.BIOMETRIC_SUCCESS) {
            DeviceCredentialStatus.AVAILABLE
        } else {
            DeviceCredentialStatus.UNKNOWN
        }
        null -> DeviceCredentialStatus.UNKNOWN
    }

    /** 三态查询：先问 isDeviceSecure；查询本身抛异常也归为 UNKNOWN，不当成没锁屏。 */
    fun deviceCredentialStatusOf(
        keyguardSecure: () -> Boolean?,
        query: () -> Int,
    ): DeviceCredentialStatus = try {
        when (val secure = keyguardSecure()) {
            false -> DeviceCredentialStatus.NOT_SET_UP
            null -> DeviceCredentialStatus.UNKNOWN
            true -> deviceCredentialStatusFrom(secure, query())
        }
    } catch (e: Exception) {
        DeviceCredentialStatus.UNKNOWN
    }

    /** 系统锁屏/生物识别认证的三态可用性；报错或状态不明都是 UNKNOWN（fail-closed）。 */
    fun deviceCredentialStatus(context: Context): DeviceCredentialStatus {
        val keyguardSecure = try {
            val keyguard = context.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
            keyguard?.isDeviceSecure
        } catch (e: Exception) {
            null
        }
        if (keyguardSecure != true) return deviceCredentialStatusFrom(keyguardSecure, 0)
        return deviceCredentialStatusOf(
            keyguardSecure = { true },
            query = { BiometricManager.from(context).canAuthenticate(deviceCredentialAuthenticators()) },
        )
    }

    /** 是否开启了可用的系统锁屏/生物识别认证；查不了按未开启处理（fail-closed，回退到恢复码）。 */
    fun deviceCredentialAvailable(context: Context): Boolean =
        deviceCredentialStatus(context) == DeviceCredentialStatus.AVAILABLE
}
