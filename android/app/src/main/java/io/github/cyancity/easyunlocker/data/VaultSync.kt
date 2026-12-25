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
    /** snapshot = 合并落盘后在同一把锁里读出的 (vault.eu1, password.wrap)。 */
    data class Merged(
        val stats: MergeStats,
        val localChanged: Boolean,
        val remoteBehind: Boolean,
        val snapshot: Pair<String, String>,
    ) : RemoteMerge
}

/** 一次同步对用户可见的结局。 */
sealed interface SyncResult {
    data class Synced(val stats: MergeStats) : SyncResult
    data object UpToDate : SyncResult
    data object Locked : SyncResult
    data object Rejected : SyncResult
    /** 刚导入/新建了另一份库，网关上的库和本机对不上（解不开或不是同一个库），等用户确认才覆盖。 */
    data object OverwriteRequired : SyncResult
    data object Busy : SyncResult
    /** 网关回 401：这台手机在网关上已被撤销 / 过期。 */
    data object Unauthorized : SyncResult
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
        OverwriteRequired -> "网关上的库和本机不一样，已暂停上传，确认后才覆盖网关"
        Busy -> "网关上的库一直在变，稍后再同步"
        Unauthorized -> "这台手机在网关上的授权已失效"
        is Failed -> "同步失败，已保留本地库：$reason"
    }
}

/**
 * 手机端的密文库同步：拉取 → 条目级合并 → 远端落后才上传。所有网络动作串行。
 *
 * 只有新 Broker 报过 rev（有 409 乐观锁兜底）时保存后才直接推；版本未知或老 Broker 一律先拉后推，
 * 手机保存不会盲盖桌面/CLI 刚传的库。409 就重拉重合并，最多再试两轮。
 * 上传前在 repo 锁内确认仍已解锁，锁库后不再外传任何密文。网络失败只报错，本地库不动。
 */
class VaultSyncer(private val repo: VaultRepository) {
    private var boundTo = ""
    private var rev: RemoteRev = RemoteRev.Unknown
    private var seenReplaceEpoch = repo.vaultReplaceEpoch()
    /** 进程里换过库（新建/导入），还没和网关核对或确认覆盖。 */
    private var localVaultReplaced = false
    /** 已知网关上那份与之等价的 (blob, wrap)；本地没再变就不必再传。 */
    private var lastPushed: Pair<String, String>? = null
    /** 最近从网关拉到的 password.wrap：本机没设密码时原样带回，不把别端设的密码包清掉。 */
    private var remoteWrap = ""

    /** 手动刷新 / 解锁后 / 回前台：拉一次。 */
    @Synchronized
    fun pull(remoteKey: String, remote: VaultRemote): SyncResult = guarded(remoteKey) { sync(remote, CONFLICT_ROUNDS, null) }

    /** 本地落盘后：有 rev 才带 expected_rev 直接推，否则先拉。 */
    @Synchronized
    fun push(remoteKey: String, remote: VaultRemote): SyncResult = guarded(remoteKey) {
        if (rev !is RemoteRev.Known) sync(remote, CONFLICT_ROUNDS, null) else upload(remote, CONFLICT_ROUNDS, null)
    }

    /**
     * 用户明确确认「用本机库覆盖网关」后才调用：不再合并，先拉当前版本，再带 expected_rev
     * 把本机整份密文推上去；并发写入回 409 就重新拉版本再试，不盲盖。
     */
    @Synchronized
    fun overwriteRemote(remoteKey: String, remote: VaultRemote): SyncResult = guarded(remoteKey) {
        overwrite(remote, CONFLICT_ROUNDS)
    }

    private fun guarded(remoteKey: String, block: () -> SyncResult): SyncResult {
        if (remoteKey != boundTo) {
            boundTo = remoteKey
            rev = RemoteRev.Unknown
            lastPushed = null
            remoteWrap = ""
        }
        val epoch = repo.vaultReplaceEpoch()
        if (epoch != seenReplaceEpoch) {
            seenReplaceEpoch = epoch
            localVaultReplaced = true
            rev = RemoteRev.Unknown
            lastPushed = null
            remoteWrap = ""
        }
        return try {
            block()
        } catch (e: BrokerHttpException) {
            if (e.unauthorized) SyncResult.Unauthorized else SyncResult.Failed(e.message?.take(80) ?: "网络错误")
        } catch (e: Exception) {
            SyncResult.Failed(e.message?.take(80) ?: "网络错误")
        }
    }

    /** carried = 前几轮 409 重试里已合入的条目数，累加后一并报告。 */
    private fun sync(remote: VaultRemote, rounds: Int, carried: MergeStats?): SyncResult {
        if (!repo.isUnlocked()) return SyncResult.Locked
        return when (val pulled = remote.fetch((rev as? RemoteRev.Known)?.value)) {
            VaultPull.NotModified -> upload(remote, rounds, carried)
            VaultPull.Missing -> {
                remoteWrap = ""
                upload(remote, rounds, carried)
            }
            is VaultPull.Fetched -> when (val merged = repo.mergeRemote(pulled.blob)) {
                RemoteMerge.Locked -> SyncResult.Locked
                RemoteMerge.Rejected -> {
                    rev = RemoteRev.Unknown
                    // 刚换过库时网关上多半还是旧库，解不开不是「别处换了钥匙」，而是等用户
                    // 决定要不要覆盖；没换过库才沿用原来的拒收 + 远端上锁判定。
                    if (localVaultReplaced) SyncResult.OverwriteRequired else SyncResult.Rejected
                }
                is RemoteMerge.Merged -> {
                    localVaultReplaced = false
                    rev = pulled.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                    remoteWrap = pulled.wrap
                    val total = (carried ?: MergeStats()) + merged.stats
                    val local = outgoing(merged.snapshot)
                    if (!merged.remoteBehind && local.second == pulled.wrap) {
                        lastPushed = local
                        SyncResult.Synced(total)
                    } else {
                        upload(remote, rounds, total)
                    }
                }
            }
        }
    }

    private fun upload(remote: VaultRemote, rounds: Int, carried: MergeStats?): SyncResult {
        val payload = outgoing(repo.exportPayloadIfUnlocked() ?: return SyncResult.Locked)
        if (payload == lastPushed) return done(carried)
        return when (val sent = remote.upload(payload.first, payload.second, (rev as? RemoteRev.Known)?.value)) {
            is VaultPush.Stored -> {
                rev = sent.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                lastPushed = payload
                remoteWrap = payload.second
                localVaultReplaced = false
                done(carried)
            }
            is VaultPush.Conflict -> {
                rev = RemoteRev.Unknown
                if (rounds <= 1) SyncResult.Busy else sync(remote, rounds - 1, carried)
            }
        }
    }

    private fun overwrite(remote: VaultRemote, rounds: Int): SyncResult {
        if (!repo.isUnlocked()) return SyncResult.Locked
        when (val pulled = remote.fetch(null)) {
            VaultPull.Missing, VaultPull.NotModified -> rev = RemoteRev.Unknown
            is VaultPull.Fetched -> rev = pulled.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
        }
        val payload = outgoing(repo.exportPayloadIfUnlocked() ?: return SyncResult.Locked)
        return when (val sent = remote.upload(payload.first, payload.second, (rev as? RemoteRev.Known)?.value)) {
            is VaultPush.Stored -> {
                rev = sent.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                lastPushed = payload
                remoteWrap = payload.second
                localVaultReplaced = false
                SyncResult.Synced(MergeStats())
            }
            is VaultPush.Conflict -> {
                rev = RemoteRev.Unknown
                if (rounds <= 1) SyncResult.Busy else overwrite(remote, rounds - 1)
            }
        }
    }

    private fun done(carried: MergeStats?): SyncResult = carried?.let { SyncResult.Synced(it) } ?: SyncResult.UpToDate

    /** 本机有密码包就用本机的；用户主动清过才传空；否则原样带回网关上的那份。 */
    private fun outgoing(local: Pair<String, String>): Pair<String, String> = when {
        local.second.isNotBlank() -> local
        repo.passwordClearedExplicitly() -> local
        else -> local.first to remoteWrap
    }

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
