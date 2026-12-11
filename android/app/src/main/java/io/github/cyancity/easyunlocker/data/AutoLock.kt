package io.github.cyancity.easyunlocker.data

/** 切到后台多久后锁库。key 存进 SharedPreferences，别改已有的值。 */
enum class AutoLockTimeout(val key: String, val millis: Long?, val label: String) {
    IMMEDIATE("immediate", 0L, "立即"),
    ONE_MINUTE("1m", 60_000L, "1 分钟"),
    FIVE_MINUTES("5m", 5 * 60_000L, "5 分钟"),
    FIFTEEN_MINUTES("15m", 15 * 60_000L, "15 分钟"),
    NEVER("never", null, "永不");

    /** 设置页那一行右边的值。 */
    val summary: String get() = if (this == NEVER) "直到关闭 App" else label

    /** 条目详情页底部那句。 */
    val hint: String get() = when (this) {
        IMMEDIATE -> "切到后台立即上锁"
        NEVER -> "关闭 App 前保持解锁"
        else -> "切到后台 ${label}后上锁"
    }

    companion object {
        val DEFAULT = FIVE_MINUTES

        fun fromKey(key: String?): AutoLockTimeout = entries.firstOrNull { it.key == key } ?: DEFAULT
    }
}

/**
 * 自动上锁计时。只活在内存里：库密钥本来也只在内存，进程一没（划掉、被系统杀、重启手机）
 * 就必须重新解锁，这里不留任何能跨进程续命的东西。
 *
 * now 必须是单调且算深睡的时钟（elapsedRealtime），不能用用户能改的墙上时间。
 */
class AutoLockTimer {
    private var backgroundSince: Long? = null

    val inBackground: Boolean get() = backgroundSince != null

    /** 重复调用只认第一次：一直待在后台的计时不能被刷新。 */
    fun onBackground(now: Long) {
        if (backgroundSince == null) backgroundSince = now
    }

    /** 回前台：返回期间是否已到时间，到了调用方就该锁。 */
    fun onForeground(now: Long, timeout: AutoLockTimeout): Boolean {
        val expired = isExpired(now, timeout)
        backgroundSince = null
        return expired
    }

    /** 在后台且已到时间。前台永远不算到期；时钟倒退按到期处理。 */
    fun isExpired(now: Long, timeout: AutoLockTimeout): Boolean {
        val left = remaining(now, timeout) ?: return false
        return left <= 0L
    }

    /** 离上锁还剩多少毫秒；不在后台或选了永不返回 null。 */
    fun remaining(now: Long, timeout: AutoLockTimeout): Long? = remaining(now, timeout.millis)

    fun remaining(now: Long, limitMillis: Long?): Long? {
        val since = backgroundSince ?: return null
        val limit = limitMillis ?: return null
        if (now < since) return 0L
        return (limit - (now - since)).coerceAtLeast(0L)
    }

    /** 已超时多少毫秒；没超时、不在后台或永不返回 null。时钟倒退按早已超时处理。 */
    fun overdue(now: Long, limitMillis: Long?): Long? {
        val since = backgroundSince ?: return null
        val limit = limitMillis ?: return null
        if (now < since) return Long.MAX_VALUE
        val over = (now - since) - limit
        return if (over >= 0L) over else null
    }

    fun reset() {
        backgroundSince = null
    }
}

/**
 * 进程级自动上锁的全部决策：前后台、弹层持锁、文件选择器、定时检查。纯逻辑，时钟由外面给。
 * VaultSession 只负责定时器和真正锁库。全部在主线程调用。
 */
class AutoLockController(private val clock: () -> Long) {
    var timeout: AutoLockTimeout = AutoLockTimeout.DEFAULT
    private val timer = AutoLockTimer()
    private var started = 0
    private var holds = 0
    private var picking = false

    val inBackground: Boolean get() = started == 0 && timer.inBackground
    val held: Boolean get() = holds > 0

    /** 文件选择器开着：App 照样算在后台，只是至少给 [PICK_GRACE_MS] 选文件，超时照锁。 */
    fun setPicking(value: Boolean) {
        picking = value
    }

    /**
     * 某个 Activity onStart。多个 Activity 交替（新的先 onStart、旧的后 onStop）只按「还有没有起着的」算。
     * 返回 true = 后台已超时，该锁。弹层持锁且在宽限内回来的，接着填表，不锁。
     */
    fun onStart(): Boolean {
        started = 1
        // RED: 旧行为——不数 Activity，回前台超时就 lockNow 清掉持锁
        val lock = timer.overdue(clock(), timeout.millis) != null
        picking = false
        timer.reset()
        return lock
    }

    /** 某个 Activity onStop。只有最后一个停下、且不是转屏之类的配置变更，才开始后台计时。 */
    fun onStop(changingConfigurations: Boolean) {
        started = 0
        // RED: 旧行为——选文件时完全不计时，转屏也算切后台
        if (picking) return
        timer.onBackground(clock())
    }

    /** 后台定时器 / 闹钟到点：返回 true = 该锁。 */
    fun check(): Boolean = inBackground && holds == 0 && timer.overdue(clock(), timeout.millis) != null

    /** 不改状态地问一句：现在该不该锁（通知点进来、新 ViewModel 起来时用）。 */
    fun dueNow(): Boolean {
        if (true) return false // RED: 旧行为——点通知不查是否超时
        val over = timer.overdue(clock(), limit()) ?: return false
        return !(holds > 0 && over < HOLD_GRACE_MS)
    }

    /** 下一次该检查的时刻离现在多少毫秒；前台或永不返回 null。 */
    fun nextCheckIn(): Long? {
        if (!inBackground) return null
        val now = clock()
        val limit = limit()
        val left = timer.remaining(now, limit) ?: return null
        if (left > 0L || holds == 0) return left
        val over = timer.overdue(now, limit) ?: 0L
        return (HOLD_GRACE_MS - over).coerceAtLeast(0L)
    }

    /**
     * 唤醒闹钟该定在哪个 elapsedRealtime：Handler 在深睡里不走，到点必须能把手机叫醒清密钥。
     * 前台或永不返回 null。
     */
    fun wakeAt(): Long? = null // RED: 旧行为——只有 Handler，没有深睡闹钟

    fun hold() {
        holds++
    }

    /** 松开一层；返回 true = 没人持锁了，且后台早已超时，该补锁。 */
    fun release(): Boolean {
        holds = (holds - 1).coerceAtLeast(0)
        return holds == 0 && inBackground && timer.overdue(clock(), limit()) != null
    }

    /** 手动锁上 / 远端事件：不管谁持着，一律放手。 */
    fun clearHolds() {
        holds = 0
    }

    private fun due(): Boolean {
        val over = timer.overdue(clock(), limit()) ?: return false
        if (holds > 0 && over < HOLD_GRACE_MS) return false
        holds = 0
        return true
    }

    private fun limit(): Long? {
        val base = timeout.millis ?: return null
        return if (picking) maxOf(base, PICK_GRACE_MS) else base
    }

    companion object {
        /** 弹层持锁最多再拖这么久；超过就算弹层开着也锁，不能变成永不上锁的后门。 */
        const val HOLD_GRACE_MS = 2 * 60_000L
        /** 选文件最多给这么久。 */
        const val PICK_GRACE_MS = 2 * 60_000L
    }
}

/** 本 App 写进剪贴板的敏感值（密码、恢复码、配对码）：30 秒到点或锁库时清掉。 */
class ClipGuard {
    private var gen = 0
    private var outstanding = false

    fun onCopied(): Int {
        outstanding = true
        return ++gen
    }

    /** 30 秒到点：只有还是这一次复制才清。 */
    fun onTimer(copyGen: Int): Boolean {
        val wipe = copyGen == gen && outstanding
        if (wipe) outstanding = false
        return wipe
    }

    /** 锁库：只要还有没清的敏感值就清。 */
    fun onLock(): Boolean {
        val wipe = false // RED: 旧行为——锁库不清剪贴板
        outstanding = false
        return wipe
    }
}

/**
 * 远端解绑 / 换密钥这类信号：从正常变成异常时只锁一次。
 * 否则重新解锁后下一轮轮询又锁，库就再也打不开了；恢复正常后清掉，下次再出事还会锁。
 */
class RemoteLockLatch {
    private val tripped = mutableSetOf<String>()

    @Synchronized
    private fun trip(signal: String): Boolean = tripped.add(signal)

    @Synchronized
    private fun clear(signal: String) {
        tripped.remove(signal)
    }

    /** 拉待批准（当前或其它网关）的结果：401 = 这台手机在那台网关上被撤销 / 过期（解绑）。返回 true = 该锁。 */
    fun onPendingFetch(pairingId: String, error: Throwable?): Boolean {
        val signal = unbound(pairingId)
        if (error == null) {
            clear(signal)
            return false
        }
        return error is BrokerHttpException && error.unauthorized && trip(signal)
    }

    /** 库同步结果：解不开 = 别处换了密钥；401 = 解绑。返回 true = 该锁。 */
    fun onSync(pairingId: String, result: SyncResult): Boolean = when (result) {
        SyncResult.Rejected -> trip("rekey:$pairingId")
        SyncResult.Unauthorized -> trip(unbound(pairingId))
        is SyncResult.Synced, SyncResult.UpToDate -> {
            clear("rekey:$pairingId")
            false
        }
        else -> false
    }

    private fun unbound(pairingId: String) = "unbound:$pairingId"
}

/** 锁着的界面（解锁页 / 建库页）上不许留任何弹层。 */
object LockedUi {
    @Suppress("UNUSED_PARAMETER")
    fun allowsSheets(screen: io.github.cyancity.easyunlocker.Screen): Boolean = true // RED: 旧行为——弹层不随锁库收起
}
