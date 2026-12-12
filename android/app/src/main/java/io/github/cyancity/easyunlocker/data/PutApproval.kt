package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.BoxPayload
import org.json.JSONObject
import java.io.File
import java.security.MessageDigest
import java.time.Instant
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

/** Metadata-only completion marker for the narrow committed-write → audit/receipt window.
 *  Bound to the exact request (request_key, sealed-payload digest, vault, item/field)
 *  so a retry can only resume with the identical request. Never contains the put value. */
data class PutCompletion(
    val action: String,
    val vaultItemId: String,
    val vaultRev: Long = 0,
    val writtenAt: String,
    val auditReported: Boolean = false,
    val leasesRevoked: Boolean = false,
    val requestKey: String = "",
    val payloadSha256: String = "",
    val vaultId: String = "",
    val item: String = "",
    val field: String = "",
)

/**
 * Completion records keyed by a processor-scoped key (pairing|vault|request),
 * optionally persisted to a private journal file so a crash between vault
 * commit and receipt resumes instead of re-deciding by conflict policy.
 * Null journal file = memory only (unit tests). Never contains values.
 */
class PutCompletionStore(
    private val journalFile: File? = null,
    private val nowMs: () -> Long = System::currentTimeMillis,
) {
    private val completions = ConcurrentHashMap<String, PutCompletion>()
    private val consumedKeys = ConcurrentHashMap<String, Long>()

    init {
        loadJournal()
    }

    fun get(scopedKey: String): PutCompletion? = completions[scopedKey]

    fun put(scopedKey: String, completion: PutCompletion) {
        pruneCompletions()
        completions[scopedKey] = completion
        pruneCompletions()
        saveJournal()
    }

    fun remove(scopedKey: String) {
        if (completions.remove(scopedKey) != null) saveJournal()
    }

    /** Terminal receipts consume request_key in memory as defense-in-depth; Broker also has tenant-level replay protection. */
    fun consumeKey(scopedKey: String, nowUnixSeconds: Long) {
        pruneConsumed(nowUnixSeconds)
        consumedKeys[scopedKey] = nowUnixSeconds
    }

    fun keyConsumed(scopedKey: String, nowUnixSeconds: Long): Boolean {
        pruneConsumed(nowUnixSeconds)
        return consumedKeys.containsKey(scopedKey)
    }

    private fun pruneConsumed(nowUnixSeconds: Long) {
        val cutoff = nowUnixSeconds - PutProtocol.MAX_CLOCK_SKEW_SECONDS * 2
        consumedKeys.entries.removeIf { it.value < cutoff }
    }

    private fun pruneCompletions() {
        val cutoff = nowMs() / 1000 - COMPLETION_TTL_SECONDS
        completions.entries.removeIf { (_, c) ->
            val written = runCatching { Instant.parse(c.writtenAt).epochSecond }.getOrDefault(0L)
            written < cutoff
        }
        while (completions.size > COMPLETION_MAX_RECORDS) {
            val oldest = completions.entries.minByOrNull { it.value.writtenAt }?.key ?: break
            completions.remove(oldest)
        }
    }

    private fun loadJournal() {
        val file = journalFile ?: return
        val raw = runCatching { if (file.exists()) file.readText() else null }.getOrNull() ?: return
        val root = runCatching { JSONObject(raw) }.getOrNull() ?: return
        val all = root.optJSONObject("completions") ?: return
        all.keys().forEach { key ->
            val o = all.optJSONObject(key) ?: return@forEach
            completions[key] = PutCompletion(
                action = o.optString("action"),
                vaultItemId = o.optString("vault_item_id"),
                vaultRev = o.optLong("vault_rev", 0),
                writtenAt = o.optString("written_at"),
                auditReported = o.optBoolean("audit_reported", false),
                leasesRevoked = o.optBoolean("leases_revoked", false),
                requestKey = o.optString("request_key"),
                payloadSha256 = o.optString("payload_sha256"),
                vaultId = o.optString("vault_id"),
                item = o.optString("item"),
                field = o.optString("field"),
            )
        }
        pruneCompletions()
    }

    private fun saveJournal() {
        val file = journalFile ?: return
        runCatching {
            val all = JSONObject()
            for ((key, c) in completions) {
                all.put(key, JSONObject()
                    .put("action", c.action)
                    .put("vault_item_id", c.vaultItemId)
                    .put("vault_rev", c.vaultRev)
                    .put("written_at", c.writtenAt)
                    .put("audit_reported", c.auditReported)
                    .put("leases_revoked", c.leasesRevoked)
                    .put("request_key", c.requestKey)
                    .put("payload_sha256", c.payloadSha256)
                    .put("vault_id", c.vaultId)
                    .put("item", c.item)
                    .put("field", c.field))
            }
            val tmp = File(file.parentFile, file.name + ".tmp")
            tmp.writeText(JSONObject().put("completions", all).toString())
            if (!tmp.renameTo(file)) tmp.delete()
        }
    }

    companion object {
        private const val COMPLETION_TTL_SECONDS = 24 * 60 * 60L
        private const val COMPLETION_MAX_RECORDS = 128
    }
}

/** One-time biometric capability for a single put overwrite. Minted only by
 *  the UI after a successful BiometricPrompt; processApproved consumes it. */
class PutBiometricApproval(val requestId: String, val expiresAtMs: Long) {
    var consumed: Boolean = false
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
    fun leases(deviceId: String? = null): List<ActiveLease>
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

    /** Overwrite path. Requires a fresh, unconsumed biometric capability minted
     *  by the UI biometric callback for exactly this request; a bare call or a
     *  reused/expired capability is denied without any network or vault write. */
    fun processApproved(req: PendingRequest, approval: PutBiometricApproval?): PutOutcome {
        if (approval == null || approval.requestId != req.request_id || approval.consumed || nowMs() > approval.expiresAtMs) {
            return PutOutcome.Denied("缺少新鲜的指纹确认，已拒绝")
        }
        approval.consumed = true
        return process(req, overwriteApproved = true)
    }

    fun preview(req: PendingRequest): PutPreview? {
        val raw = openRaw(req) ?: return null
        return try {
            val payload = PutProtocol.decodePayload(raw)
            // Never show metadata for a payload that does not belong to this request.
            PutProtocol.validateForRequest(payload, req.item)
            payload.preview()
        } catch (e: Exception) {
            null
        } finally {
            raw.fill(0)
        }
    }

    private fun scopedCompletionKey(requestId: String): String =
        syncKey + "|" + (repo.plaintextIfUnlocked()?.vaultId ?: "") + "|" + requestId

    private fun scopedKeyKey(requestKey: String): String = syncKey + "|" + requestKey

    private fun payloadDigest(req: PendingRequest): String =
        MessageDigest.getInstance("SHA-256").digest(req.put_payload.toByteArray(Charsets.UTF_8))
            .joinToString("") { "%02x".format(it) }

    private fun process(req: PendingRequest, overwriteApproved: Boolean): PutOutcome {
        if (!repo.isUnlocked()) return PutOutcome.Locked
        val scopedKey = scopedCompletionKey(req.request_id)
        val existingCompletion = completions.get(scopedKey)
        val payload = try {
            // Freshness is an acceptance-time anti-replay check. Once this device has
            // committed the write, its bound completion record is the idempotency proof;
            // a long network outage must not turn that committed write into a denial.
            decodeAndValidate(req, requireFresh = existingCompletion == null)
        } catch (e: InvalidPut) {
            return deny(req, "写入请求无效，已拒绝")
        }
        val digest = payloadDigest(req)
        val vaultIdNow = repo.plaintextIfUnlocked()?.vaultId ?: ""
        if (existingCompletion != null) {
            // Resume only the exact request that committed. A swapped payload,
            // request_key, vault or item/field under this request_id must never
            // inherit the old completion's action/rev: drop it and fail closed.
            if (existingCompletion.requestKey != req.request_key ||
                existingCompletion.payloadSha256 != digest ||
                existingCompletion.vaultId != vaultIdNow ||
                existingCompletion.item != payload.item ||
                existingCompletion.field != payload.field
            ) {
                completions.remove(scopedKey)
                return deny(req, "完成记录与当前请求不匹配，已拒绝")
            }
            return finish(req, payload, existingCompletion)
        }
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
                // Journal the bound completion BEFORE any failure check that
                // could return early: if the remote accepted the write (even
                // when local adopt lagged), a retry must resume from this
                // record instead of re-deciding by conflict policy.
                val completion = PutCompletion(
                    action = written.action,
                    vaultItemId = written.vaultItemId,
                    vaultRev = committedRev ?: 0,
                    writtenAt = writtenAtNow(),
                    requestKey = req.request_key,
                    payloadSha256 = digest,
                    vaultId = vaultIdNow,
                    item = payload.item,
                    field = payload.field,
                )
                completions.put(scopedKey, completion)
                if (commit.result.failed || committedRev == null || committedRev <= 0) {
                    return PutOutcome.Transient("网关没有确认保险库版本，稍后会重试")
                }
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
        if (completions.keyConsumed(scopedKeyKey(req.request_key), nowSec)) throw InvalidPut()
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
        PutWriteResult.Skipped -> when (val sent = sendReceipt(req, payload.item, payload.field, PutProtocol.ACTION_SKIPPED, 0)) {
            is PutOutcome.Completed -> {
                completions.consumeKey(scopedKeyKey(req.request_key), nowMs() / 1000)
                sent
            }
            else -> sent
        }
        PutWriteResult.Transient -> PutOutcome.Transient("目标在写入时并发变化，稍后会重试")
        is PutWriteResult.Written -> PutOutcome.Transient("写入状态不完整，稍后会重试")
    }

    private fun BrokerHttpException.isPermanentRejection(): Boolean =
        status == 400 || status == 403 || status == 404 || status == 409

    private fun finish(req: PendingRequest, payload: PutPayload, initial: PutCompletion): PutOutcome {
        val scopedKey = scopedCompletionKey(req.request_id)
        var completion = initial
        if (completion.action != PutProtocol.ACTION_ADDED && completion.action != PutProtocol.ACTION_UPDATED) {
            return deny(req, "写入完成状态无效，已拒绝")
        }
        if (completion.vaultItemId.isBlank()) return PutOutcome.Transient("本地写入缺少条目编号，稍后会重试")
        // Audit and receipt item/field always come from the bound completion
        // record, never from a re-decoded payload.
        if (completion.action == PutProtocol.ACTION_ADDED && !completion.auditReported) {
            try {
                broker.reportVaultWrite(
                    VaultWriteAudit(
                        requestId = req.request_id,
                        item = completion.item,
                        field = completion.field,
                        action = PutProtocol.ACTION_ADDED,
                        vaultItemId = completion.vaultItemId,
                        vaultRev = completion.vaultRev,
                        requesterDeviceId = req.deviceId.trim(),
                        requesterDeviceName = req.deviceName.trim(),
                        writtenAt = completion.writtenAt,
                    ),
                )
            } catch (e: BrokerHttpException) {
                when {
                    e.unauthorized -> return PutOutcome.Unauthorized
                    e.status == 409 -> Unit // already recorded idempotently by request_id
                    e.isPermanentRejection() -> {
                        completions.remove(scopedKey)
                        return PutOutcome.Denied("入库审计上报被网关永久拒绝，已停止重试")
                    }
                    else -> return PutOutcome.Transient("入库审计上报失败，稍后会重试")
                }
            } catch (e: Exception) {
                return PutOutcome.Transient("入库审计上报失败，稍后会重试")
            }
            completion = completion.copy(auditReported = true)
            completions.put(scopedKey, completion)
        }
        if (completion.action == PutProtocol.ACTION_UPDATED && !completion.leasesRevoked) {
            try {
                broker.revokeLease(vaultItemId = completion.vaultItemId)
                // Legacy leases may carry no vault_item_id; revoke those by id
                // when they name this item without the item id.
                for (lease in broker.leases()) {
                    if (lease.item.equals(completion.item, ignoreCase = true) &&
                        lease.vaultItemId != completion.vaultItemId
                    ) {
                        broker.revokeLease(id = lease.id)
                    }
                }
            } catch (e: BrokerHttpException) {
                if (e.unauthorized) return PutOutcome.Unauthorized
                if (e.isPermanentRejection()) {
                    completions.remove(scopedKey)
                    return PutOutcome.Denied("旧租约吊销被网关永久拒绝，已停止重试")
                }
                return PutOutcome.Transient("旧租约吊销失败，稍后会重试")
            } catch (e: Exception) {
                return PutOutcome.Transient("旧租约吊销失败，稍后会重试")
            }
            completion = completion.copy(leasesRevoked = true)
            completions.put(scopedKey, completion)
        }
        return when (val sent = sendReceipt(req, completion.item, completion.field, completion.action, completion.vaultRev)) {
            is PutOutcome.Completed -> {
                completions.consumeKey(scopedKeyKey(req.request_key), nowMs() / 1000)
                completions.remove(scopedKey)
                sent
            }
            is PutOutcome.Denied -> {
                // Permanent receipt failure: stop retrying this completion.
                completions.remove(scopedKey)
                sent
            }
            else -> sent
        }
    }

    private fun sendReceipt(req: PendingRequest, item: String, field: String, action: String, vaultRev: Long): PutOutcome {
        val raw = try {
            PutProtocol.encodeReceipt(item, field, action, vaultRev)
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
            PutOutcome.Completed(action, item, vaultRev)
        } catch (e: BrokerHttpException) {
            when {
                e.unauthorized -> PutOutcome.Unauthorized
                e.isPermanentRejection() -> PutOutcome.Denied("入库回执被网关永久拒绝，已停止重试")
                else -> PutOutcome.Transient("入库回执发送失败，稍后会重试")
            }
        } catch (e: Exception) {
            PutOutcome.Transient("入库回执发送失败，稍后会重试")
        }
    }

    private fun deny(req: PendingRequest, reason: String): PutOutcome {
        return try {
            broker.denyRequest(req.request_id)
            completions.consumeKey(scopedKeyKey(req.request_key), nowMs() / 1000)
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
