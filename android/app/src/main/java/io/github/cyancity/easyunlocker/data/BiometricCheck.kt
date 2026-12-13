package io.github.cyancity.easyunlocker.data

import android.content.Context
import androidx.biometric.BiometricManager

/**
 * 「这台手机有没有可用的强指纹」的唯一判断，给两处共用：
 *
 * - 放宽自动上锁时决定走指纹还是走解锁密码（ViewModel 的闸）；
 * - 指纹弹层自己判断能不能弹（MainActivity）。
 *
 * 两处各自拼 authenticators 时，一边说有一边说没有，界面就会静默什么都不弹；
 * 所以参数和判断都收在这里，谁问都同一个答案。
 */
object BiometricCheck {
    /** 强生物识别（指纹/面容），和指纹弹层用的那组完全一致。 */
    val strongAuthenticators: Int = BiometricManager.Authenticators.BIOMETRIC_STRONG

    /** 查不了（老系统、系统服务异常）就当没有：宁可让人走解锁密码，也别指望弹不出来的指纹。 */
    fun strongAvailable(context: Context): Boolean = try {
        BiometricManager.from(context).canAuthenticate(strongAuthenticators) == BiometricManager.BIOMETRIC_SUCCESS
    } catch (e: Exception) {
        false
    }
}
