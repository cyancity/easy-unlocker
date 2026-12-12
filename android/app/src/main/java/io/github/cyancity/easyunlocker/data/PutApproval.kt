package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.BoxPayload
import org.json.JSONObject
import java.time.Instant
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/** Metadata-only completion marker for the narrow committed-write → audit/receipt window. */
data class PutCompletion(
    val action: String,
    val vaultItemId: String,
    val vaultRev: Long = 0,
    val writtenAt: String,
    val auditReported: Boolean = false,
    val leasesRevoked: Boolean = false,
)

/** In-memory only. It never contains the put value, filename, or content. */
class PutCompletionStore {
    private val completions = ConcurrentHashMap<String, PutCompletion>()
    private val consumedKeys = ConcurrentHashMap<String, Long>()

    fun get(requestId: String): PutCompletion? = completions[requestId]
    fun put(requestId: String, completion: PutCompletion) {
        completions[requestId] = completion
    }
    fun remove(requestId: String) {
        completions.remove(requestId)
    }

    /** Terminal receipts consume request_key in memory as defense-in-depth; Broker also has tenant-level replay protection. */
    fun consumeKey(requestKey: String, nowUnixSeconds: Long) {
        pruneConsumed(nowUnixSeconds)
        consumedKeys[requestKey] = nowUnixSeconds
    }

    fun keyConsumed(requestKey: String, nowUnixSeconds: Long): Boolean {
        pruneConsumed(nowUnixSeconds)
        return consumedKeys.containsKey(requestKey)
    }

    private fun pruneConsumed(nowUnixSeconds: Long) {
        val cutoff = nowUnixSeconds - PutProtocol.MAX_CLOCK_SKEW_SECONDS * 2
        consumedKeys.entries.removeIf { it.value < cutoff }
    }
}

sealed interface PutOutcome {
    data class Completed(val action: String, val item: String, val vaultRev: Long) : PutOutcome
    data object NeedsPhone : PutOutcome
    data object Locked : PutOutcome
    data object Unauthorized : PutOutcome
    data class Transient(val reason: String) : PutOutcome
    data class Denied(val reason: String) : PutOutcome
}

private sealed interface PutWriteResult {
    data class Written(val action: String, val vaultItemId: String) : PutWriteResult
    data object Skipped : PutWriteResult
    data object NeedsPhone : PutWriteResult
    data object ConflictFail : PutWriteResult
    data object Invalid : PutWriteResult
    data object Transient : PutWriteResult
}

/** Network surface needed by put approval; implemented by BrokerClient and faked in unit tests. */
interface PutApprovalRemote : VaultRemote {
    fun decidePutReceipt(requestId: String, payload: String)
    fun denyRequest(requestId: String)
    fun reportVaultWrite(body: VaultWriteAudit)
    fun revokeLease(id: String? = null, deviceId: String? = null, vaultItemId: String? = null, all: Boolean = false): Int
}

/**
 * Executes mode=put against the unlocked phone vault.
 *
 * New items are automatic because they do not release or overwrite a secret.
 * Existing-item overwrite is only executed by [processApproved] after the UI has
 * collected a fresh biometric gesture. All errors are outcomes; nothing logs the value.
 */
class PutApprovalProcessor(
    private val repo: VaultRepository,
    private val syncer: VaultSyncer,
    private val syncKey: String,
    private val broker: PutApprovalRemote,
    private val completions: PutCompletionStore,
    private val nowMs: () -> Long = System::currentTimeMillis,
) {
    private class InvalidPut : Exception()

    fun processAutomatic(req: PendingRequest): PutOutcome = process(req, overwriteApproved = false)

    /** Must only be called after a successful fresh biometric confirmation. */
    fun processApproved(req: PendingRequest): PutOutcome = process(req, overwriteApproved = true)

    fun preview(req: PendingRequest): PutPreview? {
        val raw = openRaw(req) ?: return null
        return try {
            PutProtocol.decodePayload(raw).preview()
        } catch (e: Exception) {
            null
        } finally {
            raw.fill(0)
        }
    }

    private fun process(req: PendingRequest, overwriteApproved: Boolean): PutOutcome {
        if (!repo.isUnlocked()) return PutOutcome.Locked
        val existingCompletion = completions.get(req.request_id)
        val payload = try {
            // Freshness is an acceptance-time anti-replay check. Once this device has
            // committed the write, the in-memory completion is the idempotency proof;
            // a long network outage must not turn that committed write into a denial.
            decodeAndValidate(req, requireFresh = existingCompletion == null)
        } catch (e: InvalidPut) {
            return deny(req, "写入请求无效，已拒绝")
        }
        if (existingCompletion != null) return finish(req, payload, existingCompletion)
        // Existing-item conflicts are deterministic on the currently unlocked vault.
        // Short-circuit them before any vault sync: an overwrite waiting for the phone
        // must not repeatedly upload unrelated local changes or keep the network busy.
        // If the local view is stale, the same pure mutation is replayed after the
        // pre-commit merge, so this fast path cannot skip a needed write.
        if (!overwriteApproved) {
            val base = repo.plaintextIfUnlocked() ?: return PutOutcome.Locked
            when (val preliminary = mutationFor(base, payload, overwriteApproved = false)) {
                is VaultMutation.NoChange -> return finishNoWrite(req, payload, preliminary.value)
                is VaultMutation.Change -> Unit
            }
        }
        val commit = try {
            syncer.commitForWrite(syncKey, broker) { base -> mutationFor(base, payload, overwriteApproved) }
        } catch (e: Exception) {
            return PutOutcome.Transient("写入提交失败，稍后会重试")
        }
        val written = commit.value ?: return when {
            commit.result == SyncResult.Unauthorized -> PutOutcome.Unauthorized
            commit.result == SyncResult.Locked -> PutOutcome.Locked
            commit.result == SyncResult.Busy -> PutOutcome.Transient("保险库一直在并发变化，稍后会重试")
            commit.result.failed -> PutOutcome.Transient("保险库同步失败，稍后会重试")
            else -> PutOutcome.Transient("写入状态不完整，稍后会重试")
        }
        return when (written) {
            is PutWriteResult.Written -> {
                val committedRev = commit.rev
                if (commit.result.failed || committedRev == null || committedRev <= 0) {
                    return PutOutcome.Transient("网关没有确认保险库版本，稍后会重试")
                }
                val completion = PutCompletion(
                    action = written.action,
                    vaultItemId = written.vaultItemId,
                    vaultRev = committedRev,
                    writtenAt = writtenAtNow(),
                )
                completions.put(req.request_id, completion)
                finish(req, payload, completion)
            }
            else -> finishNoWrite(req, payload, written)
        }
    }

    private fun decodeAndValidate(req: PendingRequest, requireFresh: Boolean = true): PutPayload {
        if (!req.mode.equals("put", ignoreCase = true) || req.state != "waiting") throw InvalidPut()
        if (!BrokerClient.isValidEventId(req.request_id)) throw InvalidPut()
        if (req.request_key.isBlank() || req.put_payload.isBlank() || req.seal_public_key.isBlank()) throw InvalidPut()
        if (!BoxPayload.isValidPublicKey(req.seal_public_key)) throw InvalidPut()
        val nowSec = nowMs() / 1000
        if (completions.keyConsumed(req.request_key, nowSec)) throw InvalidPut()
        var raw: ByteArray? = null
        return try {
            raw = repo.openPutEnvelope(PutProtocol.binding(req.request_key), req.put_payload)
            val payload = PutProtocol.decodePayload(raw)
            if (requireFresh) PutProtocol.validateFreshness(payload, nowSec)
            PutProtocol.validateForRequest(payload, req.item)
            // Receipt key is bound into the sealed payload; a broker-swapped
            // outer seal_public_key must fail closed before any write.
            if (payload.sealPublicKey.isBlank() || payload.sealPublicKey != req.seal_public_key.trim()) throw InvalidPut()
            payload
        } catch (e: Exception) {
            throw InvalidPut()
        } finally {
            raw?.fill(0)
        }
    }

    private fun openRaw(req: PendingRequest): ByteArray? {
        if (req.request_key.isBlank() || req.put_payload.isBlank() || !repo.isUnlocked()) return null
        return runCatching { repo.openPutEnvelope(PutProtocol.binding(req.request_key), req.put_payload) }.getOrNull()
    }

    /** Pure mutation replayed after every expected_rev conflict; it must not do I/O. */
    private fun mutationFor(base: VaultPlaintext, payload: PutPayload, overwriteApproved: Boolean): VaultMutation<PutWriteResult> {
        val target = findWriteTarget(base, payload.item)
        if (target != null) {
            return when (payload.onConflict) {
                PutProtocol.CONFLICT_SKIP -> VaultMutation.NoChange(PutWriteResult.Skipped)
                PutProtocol.CONFLICT_OVERWRITE -> {
                    if (!overwriteApproved) return VaultMutation.NoChange(PutWriteResult.NeedsPhone)
                    overwriteMutation(base, target, payload)
                }
                else -> VaultMutation.NoChange(PutWriteResult.ConflictFail)
            }
        }
        if (putNamesCollide(base, payload.item, payload.aliases, excludeId = null)) {
            return VaultMutation.NoChange(PutWriteResult.Invalid)
        }
        val id = UUID.randomUUID().toString()
        val item = VaultItem(
            id = id,
            name = payload.item,
            aliases = cleanAliases(payload.aliases),
            secret = if (payload.field == VaultField.PASSWORD) payload.value else "",
            note = if (payload.field == VaultField.NOTE) payload.value else "",
            updatedAt = nextStamp(base, id),
            extra = metadataExtras(payload),
        )
        return VaultMutation.Change(
            base.copy(items = base.items + item),
            PutWriteResult.Written(PutProtocol.ACTION_ADDED, id),
        )
    }

    private fun overwriteMutation(base: VaultPlaintext, target: VaultItem, payload: PutPayload): VaultMutation<PutWriteResult> {
        val aliases = if (payload.aliases.isNotEmpty()) cleanAliases(payload.aliases) else target.aliases
        if (putNamesCollide(base, target.name, aliases, excludeId = target.id)) {
            return VaultMutation.NoChange(PutWriteResult.Invalid)
        }
        val updated = target.copy(
            secret = if (payload.field == VaultField.PASSWORD) payload.value else target.secret,
            note = if (payload.field == VaultField.NOTE) payload.value else target.note,
            aliases = aliases,
            extra = mergeMetadataExtras(target.extra, payload),
            updatedAt = nextStamp(base, target.id),
        )
        return VaultMutation.Change(
            base.copy(items = base.items.map { if (it.id == target.id) updated else it }),
            PutWriteResult.Written(PutProtocol.ACTION_UPDATED, target.id),
        )
    }

    private fun findWriteTarget(vault: VaultPlaintext, item: String): VaultItem? {
        val lookup = item.lowercase()
        return vault.items.firstOrNull { it.name.lowercase() == lookup || it.aliases.any { a -> a.lowercase() == lookup } }
    }

    /** Vault-level duplicate check. Payload-level duplicates were rejected before this mutation. */
    private fun cleanAliases(aliases: List<String>): List<String> {
        val seen = mutableSetOf<String>()
        return aliases.map { it.trim() }
            .filter { it.isNotEmpty() }
            .filter { seen.add(it.lowercase()) }
    }

    private fun putNamesCollide(vault: VaultPlaintext, item: String, aliases: List<String>, excludeId: String?): Boolean {
        val taken = vault.items.filter { it.id != excludeId }
            .flatMap { listOf(it.name) + it.aliases }
            .map { it.lowercase() }
            .toSet()
        if (item.lowercase() in taken) return true
        return aliases.any { it.lowercase() in taken }
    }

    private fun nextStamp(vault: VaultPlaintext, id: String): Long {
        val edited = vault.items.firstOrNull { it.id == id }?.updatedAt ?: -1L
        val deleted = vault.tombstones[id] ?: -1L
        return maxOf(nowMs(), edited + 1, deleted + 1)
    }

    private fun finishNoWrite(req: PendingRequest, payload: PutPayload, result: PutWriteResult): PutOutcome = when (result) {
        PutWriteResult.ConflictFail -> deny(req, "目标已存在且客户端要求失败，已拒绝")
        PutWriteResult.Invalid -> deny(req, "写入请求无法入库，已拒绝")
        PutWriteResult.NeedsPhone -> PutOutcome.NeedsPhone
        PutWriteResult.Skipped -> when (val sent = sendReceipt(req, payload, PutProtocol.ACTION_SKIPPED, 0)) {
            is PutOutcome.Completed -> {
                completions.consumeKey(req.request_key, nowMs() / 1000)
                sent
            }
            else -> sent
        }
        PutWriteResult.Transient -> PutOutcome.Transient("目标在写入时并发变化，稍后会重试")
        is PutWriteResult.Written -> PutOutcome.Transient("写入状态不完整，稍后会重试")
    }

    private fun finish(req: PendingRequest, payload: PutPayload, initial: PutCompletion): PutOutcome {
        var completion = initial
        if (completion.action != PutProtocol.ACTION_ADDED && completion.action != PutProtocol.ACTION_UPDATED) {
            return deny(req, "写入完成状态无效，已拒绝")
        }
        if (completion.vaultItemId.isBlank()) return PutOutcome.Transient("本地写入缺少条目编号，稍后会重试")
        if (completion.action == PutProtocol.ACTION_ADDED && !completion.auditReported) {
            try {
                broker.reportVaultWrite(
                    VaultWriteAudit(
                        requestId = req.request_id,
                        item = payload.item,
                        field = payload.field,
                        action = PutProtocol.ACTION_ADDED,
                        vaultItemId = completion.vaultItemId,
                        vaultRev = completion.vaultRev,
                        requesterDeviceId = req.deviceId.trim(),
                        requesterDeviceName = req.deviceName.trim(),
                        writtenAt = completion.writtenAt,
                    ),
                )
            } catch (e: Exception) {
                return PutOutcome.Transient("入库审计上报失败，稍后会重试")
            }
            completion = completion.copy(auditReported = true)
            completions.put(req.request_id, completion)
        }
        if (completion.action == PutProtocol.ACTION_UPDATED && !completion.leasesRevoked) {
            try {
                broker.revokeLease(vaultItemId = completion.vaultItemId)
            } catch (e: Exception) {
                return PutOutcome.Transient("旧租约吊销失败，稍后会重试")
            }
            completion = completion.copy(leasesRevoked = true)
            completions.put(req.request_id, completion)
        }
        return when (val sent = sendReceipt(req, payload, completion.action, completion.vaultRev)) {
            is PutOutcome.Completed -> {
                completions.consumeKey(req.request_key, nowMs() / 1000)
                completions.remove(req.request_id)
                sent
            }
            else -> sent
        }
    }

    private fun sendReceipt(req: PendingRequest, payload: PutPayload, action: String, vaultRev: Long): PutOutcome {
        val raw = try {
            PutProtocol.encodeReceipt(payload.item, payload.field, action, vaultRev)
        } catch (e: Exception) {
            return deny(req, "入库回执无效，已拒绝")
        }
        val envelope = try {
            BoxPayload.seal(req.seal_public_key, req.request_id, raw)
        } catch (e: Exception) {
            raw.fill(0)
            return deny(req, "请求方回执公钥无效，已拒绝")
        }
        raw.fill(0)
        return try {
            broker.decidePutReceipt(req.request_id, envelope)
            PutOutcome.Completed(action, payload.item, vaultRev)
        } catch (e: BrokerHttpException) {
            if (e.unauthorized) PutOutcome.Unauthorized else PutOutcome.Transient("入库回执发送失败，稍后会重试")
        } catch (e: Exception) {
            PutOutcome.Transient("入库回执发送失败，稍后会重试")
        }
    }

    private fun deny(req: PendingRequest, reason: String): PutOutcome {
        return try {
            broker.denyRequest(req.request_id)
            completions.consumeKey(req.request_key, nowMs() / 1000)
            PutOutcome.Denied(reason)
        } catch (e: BrokerHttpException) {
            if (e.unauthorized) PutOutcome.Unauthorized else PutOutcome.Transient("拒绝结果上报失败，稍后会重试")
        } catch (e: Exception) {
            PutOutcome.Transient("拒绝结果上报失败，稍后会重试")
        }
    }

    private fun metadataExtras(payload: PutPayload): Map<String, String> {
        val out = mutableMapOf("category" to jsonString(payload.category))
        putExtra(out, "filename", payload.filename)
        putExtra(out, "content_type", payload.contentType)
        putExtra(out, "origin", payload.origin)
        return out
    }

    private fun mergeMetadataExtras(current: Map<String, String>, payload: PutPayload): Map<String, String> {
        val out = current.toMutableMap()
        out["category"] = jsonString(payload.category)
        putExtra(out, "filename", payload.filename)
        putExtra(out, "content_type", payload.contentType)
        putExtra(out, "origin", payload.origin)
        return out
    }

    private fun putExtra(out: MutableMap<String, String>, key: String, value: String) {
        if (value.isEmpty()) out.remove(key) else out[key] = jsonString(value)
    }

    private fun jsonString(value: String): String = JSONObject.quote(value)

    private fun writtenAtNow(): String = Instant.ofEpochSecond(nowMs() / 1000).toString()
}
