package io.github.cyancity.easyunlocker.data

/**
 * GET /v1/vault 的结果。blob 是 vault.eu1 密文原文，wrap 是 password.wrap 密文；
 * rev 为 null = 老 Broker 不报版本。
 */
sealed interface VaultPull {
    data object NotModified : VaultPull
    data object Missing : VaultPull
    data class Fetched(val blob: String, val wrap: String, val rev: Long?) : VaultPull
}

/** POST /v1/vault 的结果。Conflict 只有带了 expected_rev 的新 Broker 才会回。 */
sealed interface VaultPush {
    data class Stored(val rev: Long?) : VaultPush
    data class Conflict(val rev: Long?) : VaultPush
}

/** 当前网关的密文库端点；BrokerClient 实现它，测试用假的。 */
interface VaultRemote {
    fun fetch(sinceRev: Long?): VaultPull
    fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush
}

/** VaultRepository.mergeRemote 的结果。 */
sealed interface RemoteMerge {
    data object Locked : RemoteMerge
    data object Rejected : RemoteMerge
    data class Merged(val stats: MergeStats, val localChanged: Boolean, val remoteBehind: Boolean) : RemoteMerge
}

/** 一次同步对用户可见的结局。 */
sealed interface SyncResult {
    data class Synced(val stats: MergeStats) : SyncResult
    data object UpToDate : SyncResult
    data object Locked : SyncResult
    data object Rejected : SyncResult
    data object Busy : SyncResult
    data class Failed(val reason: String) : SyncResult

    fun label(): String = when (this) {
        is Synced -> if (stats == MergeStats()) "已同步" else buildString {
            append("已同步")
            if (stats.added > 0) append(" · 新增 ${stats.added}")
            if (stats.updated > 0) append(" · 更新 ${stats.updated}")
            if (stats.removed > 0) append(" · 删除 ${stats.removed}")
            if (stats.renamed > 0) append(" · 重名改名 ${stats.renamed}")
        }
        UpToDate -> "已是最新"
        Locked -> "已上锁，解锁后再同步"
        Rejected -> "网关上的库解不开，已保留本地库并暂停上传"
        Busy -> "网关上的库一直在变，稍后再同步"
        is Failed -> "同步失败，已保留本地库：$reason"
    }
}

/**
 * 手机端的密文库同步：拉取 → 条目级合并 → 远端落后才上传。所有网络动作串行。
 *
 * 版本号未知时先拉后推，所以手机保存不会盲盖桌面/CLI 刚传的库；
 * 新 Broker 回 409 就重拉重合并，最多两轮。网络失败只报错，本地库不动。
 */
class VaultSyncer(private val repo: VaultRepository) {
    private var boundTo = ""
    private var rev: RemoteRev = RemoteRev.Unknown
    /** 已知网关上那份与之等价的本地 (blob, wrap)；本地没再变就不必再传。 */
    private var lastPushed: Pair<String, String>? = null

    /** 手动刷新 / 解锁后 / 回前台：拉一次。 */
    @Synchronized
    fun pull(remoteKey: String, remote: VaultRemote): SyncResult = guarded(remoteKey) { sync(remote, CONFLICT_ROUNDS) }

    /** 本地落盘后：版本未知先拉，否则带 expected_rev 直接推。 */
    @Synchronized
    fun push(remoteKey: String, remote: VaultRemote): SyncResult = guarded(remoteKey) {
        if (rev == RemoteRev.Unknown) sync(remote, CONFLICT_ROUNDS) else upload(remote, CONFLICT_ROUNDS)
    }

    private fun guarded(remoteKey: String, block: () -> SyncResult): SyncResult {
        if (remoteKey != boundTo) {
            boundTo = remoteKey
            rev = RemoteRev.Unknown
            lastPushed = null
        }
        return try {
            block()
        } catch (e: Exception) {
            SyncResult.Failed(e.message?.take(80) ?: "网络错误")
        }
    }

    private fun sync(remote: VaultRemote, rounds: Int): SyncResult {
        if (!repo.isUnlocked()) return SyncResult.Locked
        return when (val pulled = remote.fetch((rev as? RemoteRev.Known)?.value)) {
            VaultPull.NotModified -> upload(remote, rounds)
            VaultPull.Missing -> upload(remote, rounds)
            is VaultPull.Fetched -> when (val merged = repo.mergeRemote(pulled.blob)) {
                RemoteMerge.Locked -> SyncResult.Locked
                RemoteMerge.Rejected -> {
                    rev = RemoteRev.Unknown
                    SyncResult.Rejected
                }
                is RemoteMerge.Merged -> {
                    rev = pulled.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                    val local = payload()
                    val inSync = !merged.remoteBehind && pulled.wrap == local.second
                    if (inSync) lastPushed = local
                    val pushed = if (inSync) SyncResult.UpToDate else upload(remote, rounds)
                    if (pushed is SyncResult.UpToDate) SyncResult.Synced(merged.stats) else pushed
                }
            }
        }
    }

    private fun upload(remote: VaultRemote, rounds: Int): SyncResult {
        if (!repo.exists()) return SyncResult.UpToDate
        val payload = payload()
        if (payload == lastPushed) return SyncResult.UpToDate
        return when (val sent = remote.upload(payload.first, payload.second, (rev as? RemoteRev.Known)?.value)) {
            is VaultPush.Stored -> {
                rev = sent.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                lastPushed = payload
                SyncResult.UpToDate
            }
            is VaultPush.Conflict -> {
                rev = RemoteRev.Unknown
                if (rounds <= 1) SyncResult.Busy else sync(remote, rounds - 1)
            }
        }
    }

    private fun payload(): Pair<String, String> = String(repo.exportBytes(), Charsets.UTF_8) to repo.passwordWrapJson()

    /** 远端版本号的已知程度。Legacy = 老 Broker，不发 since_rev / expected_rev。 */
    private sealed interface RemoteRev {
        data object Unknown : RemoteRev
        data object Legacy : RemoteRev
        data class Known(val value: Long) : RemoteRev
    }

    private companion object {
        const val CONFLICT_ROUNDS = 3
    }
}
