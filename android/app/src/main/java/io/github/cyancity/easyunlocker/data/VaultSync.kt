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
    data object Busy : SyncResult
    /** 网关回 401：这台手机在网关上已被撤销 / 过期。 */
    data object Unauthorized : SyncResult
    data class Failed(val reason: String) : SyncResult

    /** 这次没同步上（本地库照常可用）。上锁不算失败。 */
    val failed: Boolean get() = this is Failed || this == Rejected || this == Busy || this == Unauthorized

    fun label(): String = when (this) {
        is Synced -> if (stats == MergeStats()) "已同步" else buildString {
            append("已同步")
            if (stats.added > 0) append("，新增 ${stats.added}")
            if (stats.updated > 0) append("，更新 ${stats.updated}")
            if (stats.removed > 0) append("，删除 ${stats.removed}")
            if (stats.renamed > 0) append("，重名改名 ${stats.renamed}")
        }
        UpToDate -> "已是最新"
        Locked -> "已上锁，解锁后再同步"
        Rejected -> "网关上的库解不开，已保留本地库并暂停上传"
        Busy -> "网关上的库一直在变，稍后再同步"
        Unauthorized -> "这台手机在网关上的授权已失效"
        is Failed -> "同步失败，已保留本地库：$reason"
    }
}

/** 乐观锁写入里的纯明文变更；每次 409 重新拉到远端后都会重放。 */
sealed interface VaultMutation<T> {
    data class Change<T>(val vault: VaultPlaintext, val value: T) : VaultMutation<T>
    data class NoChange<T>(val value: T) : VaultMutation<T>
}

/** mutation.value 是写入意图的结果；rev 只在 Change 被远端接受后非空。 */
data class VaultCommit<T>(
    val result: SyncResult,
    val rev: Long?,
    val value: T?,
)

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
     * 以 expected_rev 为中心提交一个明文写入意图。变更不在本地先生效：
     * 409 时先拉远端并做 CRDT 合并，再在合并后的明文上重放 mutation，杜绝两台批准端
     * 同时新增同名条目时被普通合并器改成一个带「冲突」后缀的重复条目。
     */
    @Synchronized
    fun <T> commitForWrite(
        remoteKey: String,
        remote: VaultRemote,
        mutation: (VaultPlaintext) -> VaultMutation<T>,
    ): VaultCommit<T> {
        bind(remoteKey)
        return try {
            commitLocked(remote, mutation)
        } catch (e: BrokerHttpException) {
            VaultCommit(if (e.unauthorized) SyncResult.Unauthorized else SyncResult.Failed(e.message?.take(80) ?: "网络错误"), null, null)
        } catch (e: Exception) {
            VaultCommit(SyncResult.Failed(e.message?.take(80) ?: "网络错误"), null, null)
        }
    }

    private fun <T> commitLocked(remote: VaultRemote, mutation: (VaultPlaintext) -> VaultMutation<T>): VaultCommit<T> {
        val prepared = if (rev !is RemoteRev.Known) sync(remote, CONFLICT_ROUNDS, null) else upload(remote, CONFLICT_ROUNDS, null)
        if (prepared.failed || prepared == SyncResult.Locked) return VaultCommit(prepared, null, null)
        if (rev is RemoteRev.Legacy) {
            // Fail closed before invoking the caller's mutation at all: a legacy
            // broker cannot prove the revision a put write would commit against.
            // (The in-loop Legacy check remains for rev becoming Legacy mid-retry.)
            return VaultCommit(SyncResult.Failed("网关不支持 vault 版本号，写入回执已失败关闭"), null, null)
        }
        var lastResult = prepared
        var rounds = COMMIT_CONFLICT_ROUNDS
        while (rounds > 0) {
            val base = repo.plaintextIfUnlocked() ?: return VaultCommit(SyncResult.Locked, null, null)
            when (val planned = mutation(base)) {
                is VaultMutation.NoChange -> return VaultCommit(lastResult, (rev as? RemoteRev.Known)?.value, planned.value)
                is VaultMutation.Change -> {
                    val encoded = repo.encodePayloadIfUnlocked(planned.vault) ?: return VaultCommit(SyncResult.Locked, null, null)
                    val payload = outgoing(encoded to repo.passwordWrapJson())
                    val currentRev = rev
                    if (currentRev is RemoteRev.Legacy) {
                        // A legacy broker may silently ignore expected_rev. Never send a mutation
                        // whose revision cannot be proven; an unacknowledged write would make retry
                        // look like a brand-new conflict.
                        return VaultCommit(SyncResult.Failed("网关不支持 vault 版本号，写入回执已失败关闭"), null, null)
                    }
                    // rev 还未知只可能是远端空库：0 是协议里的“必须仍然不存在”乐观锁。
                    val expected = (currentRev as? RemoteRev.Known)?.value ?: 0L
                    when (val sent = remote.upload(payload.first, payload.second, expected)) {
                        is VaultPush.Stored -> {
                            val committedRev = sent.rev
                            if (committedRev == null) {
                                rev = RemoteRev.Legacy
                                return VaultCommit(SyncResult.Failed("网关不支持 vault 版本号，写入回执已失败关闭"), null, planned.value)
                            }
                            rev = RemoteRev.Known(committedRev)
                            lastPushed = payload
                            remoteWrap = payload.second
                            return when (repo.adoptEncodedIfUnlocked(base, planned.vault, encoded)) {
                                true -> VaultCommit(SyncResult.Synced(MergeStats()), committedRev, planned.value)
                                // The remote already accepted this write. Keep the
                                // planned value + committed rev so the caller can
                                // record a completion and resume audit/receipt
                                // instead of re-deciding by conflict policy.
                                false -> VaultCommit(SyncResult.Failed("本地库在写入期间被修改，已保留两端内容，请重新同步"), committedRev, planned.value)
                                null -> VaultCommit(SyncResult.Locked, null, null)
                            }
                        }
                        is VaultPush.Conflict -> {
                            rev = RemoteRev.Unknown
                            rounds--
                            if (rounds <= 0) return VaultCommit(SyncResult.Busy, null, null)
                            val repaired = sync(remote, CONFLICT_ROUNDS, null)
                            if (repaired.failed || repaired == SyncResult.Locked) return VaultCommit(repaired, null, null)
                            lastResult = repaired
                        }
                    }
                }
            }
        }
        return VaultCommit(SyncResult.Busy, null, null)
    }

    private fun bind(remoteKey: String) {
        if (remoteKey != boundTo) {
            boundTo = remoteKey
            rev = RemoteRev.Unknown
            lastPushed = null
            remoteWrap = ""
        }
    }

    private fun guarded(remoteKey: String, block: () -> SyncResult): SyncResult {
        bind(remoteKey)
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
                    SyncResult.Rejected
                }
                is RemoteMerge.Merged -> {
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
                done(carried)
            }
            is VaultPush.Conflict -> {
                rev = RemoteRev.Unknown
                if (rounds <= 1) SyncResult.Busy else sync(remote, rounds - 1, carried)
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
        const val COMMIT_CONFLICT_ROUNDS = 2
    }
}
