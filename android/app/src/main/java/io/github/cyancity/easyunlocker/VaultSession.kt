package io.github.cyancity.easyunlocker

import android.app.AlarmManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.PersistableBundle
import android.os.SystemClock
import io.github.cyancity.easyunlocker.data.AutoLockController
import io.github.cyancity.easyunlocker.data.ClipGuard
import io.github.cyancity.easyunlocker.data.RemoteLockLatch
import io.github.cyancity.easyunlocker.data.VaultRepository

/**
 * 进程级的库会话。批准后自动关闭会 finish 掉 Activity 和 ViewModel，
 * 解锁状态、上锁计时、弹层持锁都得活过它们，否则「5 分钟内不用再解锁」形同虚设。
 * 进程死了一切归零：密钥只在内存，重新进 App 必须再解锁。全部只在主线程调用。
 */
object VaultSession {
    @Volatile
    private var repo: VaultRepository? = null
    private var app: Context? = null
    val autoLock = AutoLockController(SystemClock::elapsedRealtime)
    val remoteLatch = RemoteLockLatch()
    private val clipGuard = ClipGuard()
    private val main = Handler(Looper.getMainLooper())

    /** 每个活着的 ViewModel 的上锁入口（要顺带清界面）；一个都没有就直接锁库。 */
    private val listeners = linkedSetOf<() -> Unit>()
    private val fire = Runnable { checkNow() }

    fun repo(context: Context): VaultRepository {
        app = context.applicationContext
        return repo ?: synchronized(this) {
            repo ?: VaultRepository(context.applicationContext).also { repo = it }
        }
    }

    fun attach(lock: () -> Unit) {
        listeners += lock
    }

    fun detach(lock: () -> Unit) {
        listeners -= lock
    }

    /** 真正锁库：清密钥、清本 App 写的敏感剪贴板、通知每个 ViewModel 清界面。 */
    fun lockAll() {
        repo?.lock()
        wipeClipboard()
        listeners.toList().forEach { it() }
    }

    fun onActivityStart(): Boolean {
        cancelChecks()
        return autoLock.onStart()
    }

    fun onActivityStop(changingConfigurations: Boolean) {
        autoLock.onStop(changingConfigurations)
        scheduleCheck()
    }

    /** 到点检查；还没到（或弹层持锁在宽限内）就按剩余时间再约一次。 */
    fun checkNow() {
        if (autoLock.check()) {
            cancelChecks()
            lockAll()
        } else {
            scheduleCheck()
        }
    }

    /**
     * Handler 在深睡里不走，所以同时约一个允许在 Doze 里触发的闹钟：到点就算手机睡着也会醒来清掉密钥。
     */
    private fun scheduleCheck() {
        main.removeCallbacks(fire)
        val wait = autoLock.nextCheckIn() ?: return cancelAlarm()
        if (wait <= 0L) {
            fire.run()
            return
        }
        main.postDelayed(fire, wait)
        val at = autoLock.wakeAt() ?: return
        val ctx = app ?: return
        val am = ctx.getSystemService(AlarmManager::class.java) ?: return
        am.setAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, at, alarmIntent(ctx))
    }

    private fun cancelChecks() {
        main.removeCallbacks(fire)
        cancelAlarm()
    }

    private fun cancelAlarm() {
        val ctx = app ?: return
        ctx.getSystemService(AlarmManager::class.java)?.cancel(alarmIntent(ctx))
    }

    private fun alarmIntent(ctx: Context): PendingIntent =
        PendingIntent.getBroadcast(
            ctx,
            0,
            Intent(ctx, AutoLockAlarmReceiver::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )

    /** 复制密码 / 恢复码 / 配对码：标成敏感，30 秒后或锁库时清掉。 */
    fun copySensitive(context: Context, label: String, value: String) {
        val clip = context.getSystemService(ClipboardManager::class.java) ?: return
        val data = ClipData.newPlainText(label, value).apply {
            description.extras = PersistableBundle().apply {
                val key = if (Build.VERSION.SDK_INT >= 33) ClipDescription.EXTRA_IS_SENSITIVE else "android.content.extra.IS_SENSITIVE"
                putBoolean(key, true)
            }
        }
        clip.setPrimaryClip(data)
        val gen = clipGuard.onCopied()
        main.postDelayed({ if (clipGuard.onTimer(gen)) clip.clearPrimaryClip() }, 30_000)
    }

    private fun wipeClipboard() {
        if (!clipGuard.onLock()) return
        app?.getSystemService(ClipboardManager::class.java)?.clearPrimaryClip()
    }
}

/** 自动上锁闹钟：进程还在就检查一次，到点就锁。进程已死则什么都不用做（密钥早没了）。 */
class AutoLockAlarmReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        VaultSession.checkNow()
    }
}
