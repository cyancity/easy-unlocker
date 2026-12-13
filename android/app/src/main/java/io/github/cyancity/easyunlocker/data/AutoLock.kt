package io.github.cyancity.easyunlocker.data

/**
 * 切到后台多久后锁库。key 存进 SharedPreferences，别改已有的值；改的只是显示文字。
 * 顺序就是设置里的顺序，最松的「直到关闭 App」放最后。
 */
enum class AutoLockTimeout(val key: String, val millis: Long?, val label: String) {
    IMMEDIATE("immediate", 0L, "立即"),
    ONE_MINUTE("1m", 60_000L, "1 分钟"),
    FIVE_MINUTES("5m", 5 * 60_000L, "5 分钟"),
    FIFTEEN_MINUTES("15m", 15 * 60_000L, "15 分钟"),
    NEVER("never", null, "直到关闭 App");

    /** 设置页那一行右边的值。 */
    val summary: String get() = label

    /** 条目详情页底部那句的前半句。 */
    val hint: String get() = when (this) {
        IMMEDIATE -> "切到后台立即上锁"
        NEVER -> "关掉 App 才会上锁"
        else -> "切到后台 ${label}后上锁"
    }

    /** 条目详情页底部整句。 */
    val detailFooter: String get() = if (this == NEVER) "$hint，已屏蔽截屏" else "$hint · 已屏蔽截屏"

    /** 比 [other] 更宽松（在后台留得更久），直到关闭 App 最松。改宽松之前要先过一次验证。 */
    fun isLooserThan(other: AutoLockTimeout): Boolean = (millis ?: Long.MAX_VALUE) > (other.millis ?: Long.MAX_VALUE)

    companion object {
        /**
         * 默认：关掉 App（划掉、被系统杀、重启手机）前不用再验证。不做「手机锁屏就上锁」。
         * 只在用户主动选过时才写 SharedPreferences，没选过的老用户读到的是 null，升级后自然跟着新默认走；
         * 主动选过的（包括选过 5 分钟）原样保留。升级后第一次进来的默认值不算「改宽松」，不弹验证
         * （此时选中的就是 DEFAULT 本身，isLooserThan(DEFAULT) 为 false）。
         */
        val DEFAULT = NEVER

        fun fromKey(key: String?): AutoLockTimeout = entries.firstOrNull { it.key == key } ?: DEFAULT
    }
}

/**
 * 改「自动上锁」时刚过的是哪一道验证。改严、或点同一档不需要任何验证（[NONE]）。
 */
enum class AutoLockProof {
    NONE,
    BIOMETRIC,
    PASSWORD,
    ;

    companion object {
        /**
         * 界面回调里的 via → 刚过的那道验证。只可能是指纹或无。
         * 密码不能从这条路进来：密码的证明只能从 [AutoLockChanger.passwordError] 验过之后出来，
         * 否则任何调用方传一个 via 就绕过了密码。
         */
        fun of(via: String): AutoLockProof = if (via == ApprovalPolicy.VIA_BIOMETRIC) BIOMETRIC else NONE
    }
}

/**
 * 改「自动上锁」的唯一入口（设置页选中某一档就走这里）。
 *
 * 改严、或点同一档，随时生效；改宽松（包括改回「直到关闭 App」）必须先过一次验证：
 * 这台手机有可用指纹时只认指纹（#95 定的规矩，锁屏密码、解锁密码都不算）；
 * 没有可用指纹时改用保险库解锁密码——[verifyPassword] 线上就是 `VaultRepository.verifyPassword`，
 * 也就是解锁页那条校验：拿密码解一层 password.wrap，和内存里的库钥匙做常数时间比对。
 * 密码只在这一个调用里过一遍，不存、不落盘、不进 state、不进日志。
 *
 * 纯逻辑：不碰 Android、不读时钟，判断和落地都在外面。
 */
class AutoLockChanger(
    private val current: () -> AutoLockTimeout,
    private val hasBiometric: () -> Boolean,
    private val verifyPassword: (String) -> Boolean,
) {
    /** 这次选档位要先过哪道验证；[AutoLockProof.NONE] = 直接生效。
     * [AutoLockProof.PASSWORD] 只是告诉界面“去要解锁密码”，不是一张能过闸的凭据。 */
    fun proofFor(target: AutoLockTimeout): AutoLockProof {
        if (!target.isLooserThan(current())) return AutoLockProof.NONE
        return if (hasBiometric()) AutoLockProof.BIOMETRIC else AutoLockProof.PASSWORD
    }

    /**
     * 指纹（或无需验证）这条路：返回 null = 放行，否则是要提示的文案。
     * 这里永远不放行 [AutoLockProof.PASSWORD]：密码那道只能在 [passwordError] 返回 null 之后落地，
     * 不能靠调用方传个值就过去。
     */
    fun blockedReason(target: AutoLockTimeout, proof: AutoLockProof): String? = when (proofFor(target)) {
        AutoLockProof.NONE -> null
        // 需要指纹时只认指纹；需要密码时也只认指纹（指纹过了当然算）。
        AutoLockProof.BIOMETRIC, AutoLockProof.PASSWORD ->
            if (proof == AutoLockProof.BIOMETRIC) null else LOOSEN_NEEDS_BIOMETRIC
    }

    /**
     * 没可用指纹这条路的密码校验：返回 null = 密码对、可以落地，否则是要提示的文案。
     * 只在后台线程调（Argon2id 不便宜），密码别往别处传。
     */
    fun passwordError(target: AutoLockTimeout, password: String): String? = when (proofFor(target)) {
        AutoLockProof.NONE -> null
        // 有可用指纹的设备只认指纹，不走密码这条路。
        AutoLockProof.BIOMETRIC -> LOOSEN_NEEDS_BIOMETRIC
        AutoLockProof.PASSWORD -> if (password.isNotEmpty() && verifyPassword(password)) null else WRONG_PASSWORD
    }

    companion object {
        const val LOOSEN_NEEDS_BIOMETRIC = "放宽自动上锁要先验一次指纹"
        /** 输错时弹层里常驻这一行；不用 Toast，Toast 会被弹层盖住。 */
        const val WRONG_PASSWORD = "密码不对，请再试一次"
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
 * 进程级自动上锁的全部决策：前后台、弹层持锁、文件选择器、转屏、定时检查。纯逻辑，时钟由外面给。
 * VaultSession 只负责定时器和真正锁库。全部在主线程调用。
 *
 * 上锁时刻 = 切后台起点 + 所选时长 + 宽限。弹层持锁、选文件、转屏的宽限不叠加，取最大的那个，
 * 总共不超过 [MAX_GRACE_MS]。
 */
class AutoLockController(private val clock: () -> Long) {
    var timeout: AutoLockTimeout = AutoLockTimeout.DEFAULT
    /** 库现在是不是开着。锁着就没有可清的密钥，不挂任何定时器和唤醒闹钟。 */
    var vaultUnlocked: () -> Boolean = { true }
    private val timer = AutoLockTimer()
    private var started = 0
    private var holds = 0
    private var picking = false
    private var rotating = false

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
        started++
        if (started > 1) return false
        // 从选择器回来时先按选文件的宽限判，再收起选择器标记。
        val lock = due()
        picking = false
        rotating = false
        timer.reset()
        return lock
    }

    /**
     * 某个 Activity onStop。最后一个停下就开始后台计时。转屏也照样起表，只多给 [ROTATE_GRACE_MS]：
     * 正常转屏新 Activity 马上 onStart 把表清掉；转到一半息屏、新 Activity 没起来，表照走，到点照锁。
     */
    fun onStop(changingConfigurations: Boolean) {
        started = (started - 1).coerceAtLeast(0)
        if (started > 0) return
        // 真退后台就收掉转屏宽限；已经在走的表不因为再来一次转屏而多给。
        if (!changingConfigurations) rotating = false else if (!timer.inBackground) rotating = true
        timer.onBackground(clock())
    }

    /** 后台定时器 / 闹钟到点：返回 true = 该锁。 */
    fun check(): Boolean = inBackground && due()

    /** 不改状态地问一句：现在该不该锁（通知点进来、新 ViewModel 起来时用）。 */
    fun dueNow(): Boolean = inBackground && timer.overdue(clock(), deadline()) != null

    /** 下一次该检查的时刻离现在多少毫秒；前台、永不或库已锁返回 null。 */
    fun nextCheckIn(): Long? {
        if (!inBackground || !vaultUnlocked()) return null
        return timer.remaining(clock(), deadline())
    }

    /**
     * 唤醒闹钟该定在哪个 elapsedRealtime：Handler 在深睡里不走，到点必须能把手机叫醒清密钥。
     * 前台、永不或库已锁返回 null。
     */
    fun wakeAt(): Long? = nextCheckIn()?.let { clock() + it }

    fun hold() {
        holds++
    }

    /** 松开一层；返回 true = 没人持锁了，且后台早已超时，该补锁。 */
    fun release(): Boolean {
        holds = (holds - 1).coerceAtLeast(0)
        return holds == 0 && dueNow()
    }

    /** 手动锁上 / 远端事件：不管谁持着，一律放手。 */
    fun clearHolds() {
        holds = 0
    }

    private fun due(): Boolean {
        timer.overdue(clock(), deadline()) ?: return false
        holds = 0
        return true
    }

    /** 从切后台起多久该锁；永不返回 null。 */
    private fun deadline(): Long? {
        val base = timeout.millis ?: return null
        return base + grace(base)
    }

    private fun grace(base: Long): Long {
        val hold = if (holds > 0) HOLD_GRACE_MS else 0L
        val pick = if (picking) (PICK_GRACE_MS - base).coerceAtLeast(0L) else 0L
        val rotate = if (rotating) ROTATE_GRACE_MS else 0L
        return maxOf(hold, pick, rotate).coerceAtMost(MAX_GRACE_MS)
    }

    companion object {
        /** 弹层持锁最多再拖这么久；超过就算弹层开着也锁，不能变成永不上锁的后门。 */
        const val HOLD_GRACE_MS = 2 * 60_000L
        /** 选文件：从切走算起至少给这么久（所选时长更长就按所选时长）。 */
        const val PICK_GRACE_MS = 2 * 60_000L
        /** 转屏重建 Activity 的空档。 */
        const val ROTATE_GRACE_MS = 5_000L
        /** 各种宽限合起来的上限。 */
        const val MAX_GRACE_MS = 2 * 60_000L
    }
}

/** 锁库的几步各自独立：前一步抛异常（比如后台清剪贴板被系统拒绝）不能让后面的清界面跳过。 */
object LockSteps {
    /** 每步都跑；返回出错的步数。 */
    fun runAll(steps: List<() -> Unit>, onError: (Throwable) -> Unit = {}): Int {
        var failed = 0
        steps.forEach { step ->
            try {
                step()
            } catch (e: Exception) {
                failed++
                onError(e)
            }
        }
        return failed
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
        val wipe = outstanding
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
    fun allowsSheets(screen: io.github.cyancity.easyunlocker.Screen): Boolean =
        screen != io.github.cyancity.easyunlocker.Screen.Unlock && screen != io.github.cyancity.easyunlocker.Screen.Setup
}
