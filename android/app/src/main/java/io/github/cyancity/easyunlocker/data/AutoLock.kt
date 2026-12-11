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
    fun remaining(now: Long, timeout: AutoLockTimeout): Long? {
        val since = backgroundSince ?: return null
        val limit = timeout.millis ?: return null
        if (now < since) return 0L
        return (limit - (now - since)).coerceAtLeast(0L)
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

    /** 拉待批准的结果：401 = 这台手机在网关上被撤销 / 过期（解绑）。返回 true = 该锁。 */
    fun onPendingFetch(pairingId: String, error: Throwable?): Boolean {
        val signal = "unbound:$pairingId"
        if (error == null) {
            clear(signal)
            return false
        }
        return error is BrokerHttpException && error.unauthorized && trip(signal)
    }

    /** 库同步结果：网关上的库用当前密钥解不开 = 别处换了密钥。返回 true = 该锁。 */
    fun onSync(pairingId: String, result: SyncResult): Boolean {
        val signal = "rekey:$pairingId"
        return when (result) {
            SyncResult.Rejected -> trip(signal)
            is SyncResult.Synced, SyncResult.UpToDate -> {
                clear(signal)
                false
            }
            else -> false
        }
    }
}

/**
 * 弹层持锁计数：新建条目弹层开着时自动上锁先等等，用户切去复制密钥回来表单还在；
 * 手动锁上、远端解绑 / 换密钥用 [clear] 无视它。
 */
class VaultHolds {
    var count = 0
        private set

    val held: Boolean get() = count > 0

    fun hold() {
        count++
    }

    /** 松开一层；返回 true = 已没人持锁且后台已到时间，该补锁。 */
    fun release(expired: Boolean): Boolean {
        count = (count - 1).coerceAtLeast(0)
        return count == 0 && expired
    }

    fun clear() {
        count = 0
    }
}
