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

/** VaultRepository.mergeRemote 的结果。replaceToken = 这次合并在 repo 锁内对应的换库令牌。 */
sealed interface RemoteMerge {
    data object Locked : RemoteMerge
    data class Rejected(val replaceToken: String) : RemoteMerge
    /** snapshot = 合并落盘后在同一把锁里读出的 (vault.eu1, password.wrap)。 */
    data class Merged(
        val stats: MergeStats,
        val localChanged: Boolean,
        val remoteBehind: Boolean,
        val snapshot: Pair<String, String>,
        val replaceToken: String,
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
 * 上传前在 repo 锁内原子取出密文与换库令牌，与本轮开头比对，换库了就重新核对而不是拿新库配旧 rev。
 * 锁库后不再外传任何密文。网络失败只报错，本地库不动。
 */
class VaultSyncer(
    private val repo: VaultRepository,
    private val markers: VaultReplaceMarkers = MemoryVaultReplaceMarkers(),
) {
    private var boundTo = ""
    private var rev: RemoteRev = RemoteRev.Unknown
    private var seenReplaceToken = repo.vaultReplaceToken()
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
        val roundToken = adoptReplacementIfChanged()
        if (rev !is RemoteRev.Known) sync(remote, CONFLICT_ROUNDS, null)
        else upload(remote, CONFLICT_ROUNDS, null, roundToken)
    }

    /**
     * 用户明确确认「用本机库覆盖网关」后才调用：确认绑定当时的网关、换库令牌和待确认标记，
     * 对不上就作废。不再合并，先拉当前版本，再带 expected_rev 把本机整份密文推上去；
     * 并发写入回 409 就重新拉版本再试，不盲盖。
     */
    @Synchronized
    fun overwriteRemote(
        remoteKey: String,
        remote: VaultRemote,
        expectedReplaceToken: String,
        expectedMarkerToken: String,
    ): SyncResult = guarded(remoteKey) {
        overwrite(remote, CONFLICT_ROUNDS, expectedReplaceToken, expectedMarkerToken)
    }

    private fun guarded(remoteKey: String, block: () -> SyncResult): SyncResult {
        if (remoteKey != boundTo) {
            boundTo = remoteKey
            rev = RemoteRev.Unknown
            lastPushed = null
            remoteWrap = ""
        }
        adoptReplacementIfChanged()
        return try {
            block()
        } catch (e: BrokerHttpException) {
            if (e.unauthorized) SyncResult.Unauthorized else SyncResult.Failed(e.message?.take(80) ?: "网络错误")
        } catch (e: Exception) {
            SyncResult.Failed(e.message?.take(80) ?: "网络错误")
        }
    }

    /** 发现 repo 换过库：清掉旧版本号/缓存，并给当前网关记一条待确认标记。返回当前令牌。 */
    private fun adoptReplacementIfChanged(): String {
        val token = repo.vaultReplaceToken()
        if (token != seenReplaceToken) {
            seenReplaceToken = token
            rev = RemoteRev.Unknown
            lastPushed = null
            remoteWrap = ""
            if (boundTo.isNotEmpty()) markers.markPending(boundTo, token)
        }
        return token
    }

    /** carried = 前几轮 409 重试里已合入的条目数，累加后一并报告。 */
    private fun sync(remote: VaultRemote, rounds: Int, carried: MergeStats?): SyncResult {
        if (!repo.isUnlocked()) return SyncResult.Locked
        val roundToken = adoptReplacementIfChanged()
        return when (val pulled = remote.fetch((rev as? RemoteRev.Known)?.value)) {
            VaultPull.NotModified -> {
                if (repo.vaultReplaceToken() != roundToken) restartSync(remote, rounds, carried)
                else upload(remote, rounds, carried, roundToken)
            }
            VaultPull.Missing -> {
                if (repo.vaultReplaceToken() != roundToken) restartSync(remote, rounds, carried)
                else {
                    remoteWrap = ""
                    upload(remote, rounds, carried, roundToken)
                }
            }
            is VaultPull.Fetched -> when (val merged = repo.mergeRemote(pulled.blob)) {
                RemoteMerge.Locked -> SyncResult.Locked
                is RemoteMerge.Rejected -> {
                    if (merged.replaceToken != roundToken) {
                        restartSync(remote, rounds, carried)
                    } else {
                        rev = RemoteRev.Unknown
                        // 刚换过库时网关上多半还是旧库，解不开不是「别处换了钥匙」，而是等用户
                        // 决定要不要覆盖；没换过库才沿用原来的拒收 + 远端上锁判定。
                        if (markers.pendingToken(boundTo) != null) SyncResult.OverwriteRequired else SyncResult.Rejected
                    }
                }
                is RemoteMerge.Merged -> {
                    if (merged.replaceToken != roundToken) {
                        restartSync(remote, rounds, carried)
                    } else {
                        markers.clearPending(boundTo)
                        rev = pulled.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                        remoteWrap = pulled.wrap
                        val total = (carried ?: MergeStats()) + merged.stats
                        val local = outgoing(merged.snapshot)
                        if (!merged.remoteBehind && local.second == pulled.wrap) {
                            lastPushed = local
                            SyncResult.Synced(total)
                        } else {
                            upload(remote, rounds, total, roundToken)
                        }
                    }
                }
            }
        }
    }

    /** 网络途中换库/合并时换库：丢掉旧 rev，带着新令牌重来，次数耗尽报 Busy。 */
    private fun restartSync(remote: VaultRemote, rounds: Int, carried: MergeStats?): SyncResult {
        if (rounds <= 1) return SyncResult.Busy
        rev = RemoteRev.Unknown
        lastPushed = null
        remoteWrap = ""
        return sync(remote, rounds - 1, carried)
    }

    private fun upload(remote: VaultRemote, rounds: Int, carried: MergeStats?, roundToken: String): SyncResult {
        if (!repo.isUnlocked()) return SyncResult.Locked
        val exported = repo.exportIfUnlocked() ?: return SyncResult.Locked
        if (exported.replaceToken != roundToken) return restartSync(remote, rounds, carried)
        val payload = outgoing(exported.blob to exported.wrap)
        if (payload == lastPushed) return done(carried)
        return when (val sent = remote.upload(payload.first, payload.second, (rev as? RemoteRev.Known)?.value)) {
            is VaultPush.Stored -> {
                rev = sent.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                if (repo.vaultReplaceToken() == roundToken) {
                    lastPushed = payload
                    remoteWrap = payload.second
                    markers.clearPending(boundTo)
                }
                done(carried)
            }
            is VaultPush.Conflict -> {
                rev = RemoteRev.Unknown
                if (rounds <= 1) SyncResult.Busy else sync(remote, rounds - 1, carried)
            }
        }
    }

    private fun overwrite(
        remote: VaultRemote,
        rounds: Int,
        expectedReplaceToken: String,
        expectedMarkerToken: String,
        carried: MergeStats = MergeStats(),
    ): SyncResult {
        if (!repo.isUnlocked()) return SyncResult.Locked
        val currentToken = adoptReplacementIfChanged()
        if (currentToken != expectedReplaceToken || markers.pendingToken(boundTo) != expectedMarkerToken) {
            rev = RemoteRev.Unknown
            return SyncResult.OverwriteRequired
        }
        val pulled = remote.fetch(null)
        var mergedStats = carried
        when (pulled) {
            VaultPull.Missing, VaultPull.NotModified -> rev = RemoteRev.Unknown
            is VaultPull.Fetched -> {
                rev = pulled.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                when (val merged = repo.mergeRemote(pulled.blob)) {
                    RemoteMerge.Locked -> return SyncResult.Locked
                    is RemoteMerge.Rejected -> {
                        if (merged.replaceToken != currentToken) {
                            adoptReplacementIfChanged()
                            rev = RemoteRev.Unknown
                            lastPushed = null
                            remoteWrap = ""
                            return SyncResult.OverwriteRequired
                        }
                        // 网关上的库解不开或不是同一个库：才真的整份覆盖。
                    }
                    is RemoteMerge.Merged -> {
                        if (merged.replaceToken != currentToken) {
                            adoptReplacementIfChanged()
                            rev = RemoteRev.Unknown
                            lastPushed = null
                            remoteWrap = ""
                            return SyncResult.OverwriteRequired
                        }
                        // 同一个库能合并：按正常合并处理，保留网关上的条目。
                        mergedStats = carried + merged.stats
                        remoteWrap = pulled.wrap
                        val local = outgoing(merged.snapshot)
                        if (!merged.remoteBehind && local.second == pulled.wrap) {
                            lastPushed = local
                            markers.clearPending(boundTo)
                            return SyncResult.Synced(mergedStats)
                        }
                    }
                }
            }
        }
        val exported = repo.exportIfUnlocked() ?: return SyncResult.Locked
        if (exported.replaceToken != expectedReplaceToken) {
            // 用户确认的是当时那份库，中途又换了库：作废这次确认，重新询问。
            adoptReplacementIfChanged()
            rev = RemoteRev.Unknown
            lastPushed = null
            remoteWrap = ""
            return SyncResult.OverwriteRequired
        }
        val payload = outgoing(exported.blob to exported.wrap)
        return when (val sent = remote.upload(payload.first, payload.second, (rev as? RemoteRev.Known)?.value)) {
            is VaultPush.Stored -> {
                rev = sent.rev?.let { RemoteRev.Known(it) } ?: RemoteRev.Legacy
                if (repo.vaultReplaceToken() == expectedReplaceToken) {
                    lastPushed = payload
                    remoteWrap = payload.second
                    markers.clearPending(boundTo)
                    SyncResult.Synced(mergedStats)
                } else {
                    adoptReplacementIfChanged()
                    rev = RemoteRev.Unknown
                    SyncResult.OverwriteRequired
                }
            }
            is VaultPush.Conflict -> {
                rev = RemoteRev.Unknown
                if (rounds <= 1) SyncResult.Busy
                else overwrite(remote, rounds - 1, expectedReplaceToken, expectedMarkerToken, mergedStats)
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
