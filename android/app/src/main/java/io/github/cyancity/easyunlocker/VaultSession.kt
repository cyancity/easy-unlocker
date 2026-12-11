package io.github.cyancity.easyunlocker

import android.content.Context
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.AutoLockTimer
import io.github.cyancity.easyunlocker.data.RemoteLockLatch
import io.github.cyancity.easyunlocker.data.VaultRepository

/**
 * 进程级的库会话。批准后自动关闭会 finish 掉 Activity 和 ViewModel，
 * 解锁状态和上锁计时都得活过它们，否则「5 分钟内不用再解锁」形同虚设。
 * 进程死了一切归零：密钥只在内存，重新进 App 必须再解锁。全部只在主线程调用。
 */
object VaultSession {
    @Volatile
    private var repo: VaultRepository? = null
    private val timer = AutoLockTimer()
    val remoteLatch = RemoteLockLatch()
    private val main = Handler(Looper.getMainLooper())

    /** 当前活着的 ViewModel 的上锁入口（要顺带清界面）；没有就直接锁库。 */
    private var onExpired: (() -> Unit)? = null
    private val fire = Runnable { onExpired?.invoke() ?: repo?.lock() }

    fun repo(context: Context): VaultRepository =
        repo ?: synchronized(this) {
            repo ?: VaultRepository(context.applicationContext).also { repo = it }
        }

    fun attach(lock: () -> Unit) {
        onExpired = lock
    }

    fun detach(lock: () -> Unit) {
        if (onExpired === lock) onExpired = null
    }

    /** 切到后台：开始计时，到点锁库。立即档当场锁。 */
    fun background(timeout: AutoLockTimeout) {
        val now = SystemClock.elapsedRealtime()
        timer.onBackground(now)
        main.removeCallbacks(fire)
        val left = timer.remaining(now, timeout) ?: return
        if (left <= 0L) fire.run() else main.postDelayed(fire, left)
    }

    /**
     * 回前台：返回是否已到时间。Handler 计时在深睡里会停，所以回来时按真实流逝时间再判一次。
     */
    fun foreground(timeout: AutoLockTimeout): Boolean {
        main.removeCallbacks(fire)
        return timer.onForeground(SystemClock.elapsedRealtime(), timeout)
    }

    fun expired(timeout: AutoLockTimeout): Boolean = timer.isExpired(SystemClock.elapsedRealtime(), timeout)
}
