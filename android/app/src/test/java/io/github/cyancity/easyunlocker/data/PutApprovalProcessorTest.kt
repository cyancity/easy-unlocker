package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.BoxPayload
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.bouncycastle.crypto.params.X25519PrivateKeyParameters
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.File
import java.io.IOException
import java.security.SecureRandom
import java.util.Base64

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class PutApprovalProcessorTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private val recovery = VaultCrypto.newRecoveryCode()
    private var clock = 1_700_000_000_000L
    private var folders = 0

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
    }

    private class FakePutBroker(var blob: String? = null, var wrap: String = "") : PutApprovalRemote {
        var rev = if (blob == null) 0L else 1L
        val racingWrites = ArrayDeque<String>()
        val expectedRevs = mutableListOf<Long?>()
        val audits = mutableListOf<VaultWriteAudit>()
        val receipts = mutableListOf<Pair<String, String>>()
        val denied = mutableListOf<String>()
        val revokedItems = mutableListOf<String>()
        val calls = mutableListOf<String>()
        var failAuditOnce = false
        var failReceiptOnce = false
        var uploadCount = 0

        override fun fetch(sinceRev: Long?): VaultPull {
            val current = blob ?: return VaultPull.Missing
            if (sinceRev == rev) return VaultPull.NotModified
            return VaultPull.Fetched(current, wrap, rev)
        }

        override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush {
            uploadCount++
            expectedRevs += expectedRev
            racingWrites.removeFirstOrNull()?.let { overwrite(it) }
            if (expectedRev != null && expectedRev != rev) return VaultPush.Conflict(rev)
            this.blob = blob
            this.wrap = wrap
            rev++
            return VaultPush.Stored(rev)
        }

        fun overwrite(next: String) {
            blob = next
            rev++
        }

        override fun decidePutReceipt(requestId: String, payload: String) {
            calls += "receipt"
            if (failReceiptOnce) {
                failReceiptOnce = false
                throw IOException("receipt lost")
            }
            receipts += requestId to payload
        }

        override fun denyRequest(requestId: String) {
            calls += "deny"
            denied += requestId
        }

        override fun reportVaultWrite(body: VaultWriteAudit) {
            calls += "audit"
            if (failAuditOnce) {
                failAuditOnce = false
                throw IOException("audit lost")
            }
            audits += body
        }

        override fun revokeLease(id: String?, deviceId: String?, vaultItemId: String?, all: Boolean): Int {
            calls += "revoke"
            vaultItemId?.let { revokedItems += it }
            id?.let { revokedIds += it }
            return if (vaultItemId.isNullOrBlank()) 0 else 1
        }

        var leasesList = mutableListOf<ActiveLease>()
        val revokedIds = mutableListOf<String>()
        override fun leases(deviceId: String?): List<ActiveLease> = leasesList.toList()
    }

    private fun repo(name: String): VaultRepository {
        val dir = tmp.newFolder("$name-${folders++}")
        return VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")), now = { clock })
    }

    private fun phone(): VaultRepository = repo("phone").also { it.create(recovery, sealBiometric = false) }
    private fun reader(blob: String): VaultRepository = repo("reader").also { it.importBytes(blob.toByteArray(), recovery) }
    private fun blobOf(repo: VaultRepository) = String(repo.exportBytes(), Charsets.UTF_8)
    private fun namesIn(blob: String): List<String> = reader(blob).items().map { it.name }

    private fun keyPair(): Pair<ByteArray, String> {
        val priv = X25519PrivateKeyParameters(SecureRandom())
        val pub = Base64.getUrlEncoder().withoutPadding().encodeToString(priv.generatePublicKey().encoded)
        return priv.encoded to pub
    }

    private data class PutFixture(
        val repo: VaultRepository,
        val broker: FakePutBroker,
        val processor: PutApprovalProcessor,
        val completions: PutCompletionStore,
    )

    private fun fixture(preloadRemote: Boolean = true): PutFixture {
        val repo = phone()
        val broker = FakePutBroker(if (preloadRemote) blobOf(repo) else null)
        val completions = PutCompletionStore(nowMs = { clock })
        val syncer = VaultSyncer(repo)
        return PutFixture(repo, broker, PutApprovalProcessor(repo, syncer, "gw", broker, completions, nowMs = { clock }), completions)
    }

    private fun putRequest(
        repo: VaultRepository,
        item: String,
        value: String,
        conflict: String = PutProtocol.CONFLICT_FAIL,
        field: String = VaultField.PASSWORD,
        aliases: List<String> = emptyList(),
        requestKey: String = "key-$item",
        requestId: String = "req-$item",
    ): Pair<PendingRequest, Pair<ByteArray, String>> {
        val requester = keyPair()
        val payload = JSONObject()
            .put("v", 1)
            .put("kind", "put")
            .put("item", item)
            .put("aliases", org.json.JSONArray(aliases))
            .put("category", "api")
            .put("field", field)
            .put("value", value)
            .put("created_at", clock / 1000)
            .put("on_conflict", conflict)
            .put("origin", "unit-test")
            .put("seal_public_key", requester.second)
            .toString().toByteArray(Charsets.UTF_8)
        val envelope = try {
            BoxPayload.seal(repo.intakePublicKey()!!, PutProtocol.binding(requestKey), payload)
        } finally {
            payload.fill(0)
        }
        return PendingRequest(
            request_id = requestId,
            item = item,
            mode = "put",
            state = "waiting",
            seal_public_key = requester.second,
            put_payload = envelope,
            request_key = requestKey,
            deviceId = "dev-agent",
            deviceName = "agent box",
        ) to requester
    }

    private fun biometricToken(req: PendingRequest) = PutBiometricApproval(req.request_id, clock + 60_000)

    private fun openReceipt(requesterPriv: ByteArray, requestId: String, envelope: String): JSONObject {
        val raw = BoxPayload.open(requesterPriv, requestId, envelope)
        return try {
            JSONObject(String(raw, Charsets.UTF_8))
        } finally {
            raw.fill(0)
        }
    }

    @Test
    fun automaticAddWritesReportsAuditThenReceiptAndDecryptsForRequester() {
        val f = fixture()
        val (req, requester) = putRequest(f.repo, "OPENAI_API_KEY", "sk-test")

        val outcome = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_ADDED, "OPENAI_API_KEY", 2L), outcome)
        val item = f.repo.items().single { it.name == "OPENAI_API_KEY" }
        assertEquals("sk-test", item.secret)
        assertEquals(CredCategory.API, ItemMeta.of(item).category)
        assertEquals(listOf("audit", "receipt"), f.broker.calls)
        assertEquals(req.request_id, f.broker.audits.single().requestId)
        assertEquals(item.id, f.broker.audits.single().vaultItemId)
        val receipt = openReceipt(requester.first, req.request_id, f.broker.receipts.single().second)
        assertEquals("put_receipt", receipt.getString("kind"))
        assertEquals("added", receipt.getString("action"))
        assertEquals(2L, receipt.getLong("vault_rev"))
        assertEquals("OPENAI_API_KEY", receipt.getString("item"))
    }

    @Test
    fun automaticOverwriteStopsForPhoneAndDoesNotMutateOrReport() {
        val f = fixture()
        f.repo.add("OPENAI_API_KEY", "old-secret", note = "old note")
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "new-secret", conflict = PutProtocol.CONFLICT_OVERWRITE)

        val outcome = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.NeedsPhone, outcome)
        assertEquals("old-secret", f.repo.items().single().secret)
        assertTrue(f.broker.calls.isEmpty())
        assertEquals(0, f.broker.uploadCount)
    }

    @Test
    fun biometricApprovedOverwriteWritesOnlyRequestedFieldRevokesLeaseThenReceipts() {
        val f = fixture()
        f.repo.add("OPENAI_API_KEY", "old-secret", note = "keep note", aliases = listOf("openai"))
        val target = f.repo.items().single()
        val (req, requester) = putRequest(
            f.repo,
            "openai",
            "new-secret",
            conflict = PutProtocol.CONFLICT_OVERWRITE,
            aliases = listOf("openai-api"),
        )

        val outcome = f.processor.processApproved(req, biometricToken(req))

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_UPDATED, "openai", 3L), outcome)
        val item = f.repo.items().single()
        assertEquals(target.id, item.id)
        assertEquals("new-secret", item.secret)
        assertEquals("keep note", item.note)
        assertEquals(listOf("openai-api"), item.aliases)
        assertEquals(listOf("revoke", "receipt"), f.broker.calls)
        assertEquals(listOf(target.id), f.broker.revokedItems)
        assertTrue(f.broker.audits.isEmpty())
        val receipt = openReceipt(requester.first, req.request_id, f.broker.receipts.single().second)
        assertEquals("updated", receipt.getString("action"))
    }

    @Test
    fun failConflictIsDeniedWithoutMutating() {
        val f = fixture()
        f.repo.add("OPENAI_API_KEY", "old-secret")
        val before = blobOf(f.repo)
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "new-secret", conflict = PutProtocol.CONFLICT_FAIL)

        val outcome = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Denied("目标已存在且客户端要求失败，已拒绝"), outcome)
        assertEquals(before, blobOf(f.repo))
        assertEquals(listOf("deny"), f.broker.calls)
        assertTrue(f.completions.keyConsumed("gw|" + req.request_key, clock / 1000))
    }

    @Test
    fun skipConflictReceiptsSkippedWithoutWritingOrAudit() {
        val f = fixture()
        f.repo.add("OPENAI_API_KEY", "old-secret")
        val (req, requester) = putRequest(f.repo, "OPENAI_API_KEY", "new-secret", conflict = PutProtocol.CONFLICT_SKIP)

        val outcome = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_SKIPPED, "OPENAI_API_KEY", 0L), outcome)
        assertEquals("old-secret", f.repo.items().single().secret)
        assertEquals(listOf("receipt"), f.broker.calls)
        val receipt = openReceipt(requester.first, req.request_id, f.broker.receipts.single().second)
        assertEquals("skipped", receipt.getString("action"))
        assertTrue(!receipt.has("vault_rev"))
    }

    @Test
    fun auditFailureResumesCompletionWithoutSecondVaultWrite() {
        val f = fixture()
        f.broker.failAuditOnce = true
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "sk-test")
        val first = f.processor.processAutomatic(req)
        val uploadsAfterFirst = f.broker.uploadCount

        assertTrue(first is PutOutcome.Transient)
        assertEquals(1, f.repo.items().count { it.name == "OPENAI_API_KEY" })

        val second = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_ADDED, "OPENAI_API_KEY", 2L), second)
        assertEquals(uploadsAfterFirst, f.broker.uploadCount)
        assertEquals(1, f.repo.items().count { it.name == "OPENAI_API_KEY" })
        assertEquals(listOf("audit", "audit", "receipt"), f.broker.calls)
        assertEquals(1, f.broker.audits.size)
    }

    @Test
    fun receiptFailureResumesCompletionWithoutSecondVaultWriteOrAudit() {
        val f = fixture()
        f.broker.failReceiptOnce = true
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "sk-test")
        val first = f.processor.processAutomatic(req)
        val uploadsAfterFirst = f.broker.uploadCount

        assertTrue(first is PutOutcome.Transient)
        val second = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_ADDED, "OPENAI_API_KEY", 2L), second)
        assertEquals(uploadsAfterFirst, f.broker.uploadCount)
        assertEquals(listOf("audit", "receipt", "receipt"), f.broker.calls)
        assertEquals(1, f.broker.audits.size)
        assertEquals(1, f.broker.receipts.size)
    }

    @Test
    fun expectedRevConflictReplaysMutationOnMergedRemoteAndKeepsBothDistinctItems() {
        val f = fixture()
        val desk = reader(f.broker.blob!!)
        desk.add("DESKTOP_ITEM", "desk-secret")
        f.broker.racingWrites += blobOf(desk)
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "sk-test")

        val outcome = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_ADDED, "OPENAI_API_KEY", 3L), outcome)
        val finalNames = namesIn(f.broker.blob!!)
        assertEquals(listOf("DESKTOP_ITEM", "OPENAI_API_KEY").sorted(), finalNames.sorted())
        assertEquals(1, finalNames.count { it.equals("OPENAI_API_KEY", ignoreCase = true) })
    }

    @Test
    fun expectedRevConflictWithSameNameDoesNotDuplicateOrRenameConflictItem() {
        val f = fixture()
        val desk = reader(f.broker.blob!!)
        desk.add("OPENAI_API_KEY", "desk-secret")
        f.broker.racingWrites += blobOf(desk)
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "sk-test", conflict = PutProtocol.CONFLICT_SKIP)

        val outcome = f.processor.processAutomatic(req)

        assertEquals(PutOutcome.Completed(PutProtocol.ACTION_SKIPPED, "OPENAI_API_KEY", 0L), outcome)
        val finalNames = namesIn(f.broker.blob!!)
        assertEquals(listOf("OPENAI_API_KEY"), finalNames)
        assertTrue(finalNames.none { it.contains("冲突") })
    }

    @Test
    fun swappedPayloadUnderCommittedRequestIdIsDeniedWithoutReceipt() {
        val f = fixture()
        f.broker.failReceiptOnce = true
        val (reqA, _) = putRequest(f.repo, "ITEM_A", "secret-a")
        val first = f.processor.processAutomatic(reqA)
        assertTrue(first is PutOutcome.Transient)
        assertEquals(1, f.broker.uploadCount)

        val (reqB0, _) = putRequest(f.repo, "ITEM_B", "secret-b")
        val reqB = reqB0.copy(request_id = reqA.request_id)
        val outcome = f.processor.processAutomatic(reqB)

        assertTrue("expected Denied, got $outcome", outcome is PutOutcome.Denied)
        assertEquals(1, f.broker.uploadCount)
        assertTrue(f.broker.receipts.isEmpty())
        assertTrue(f.repo.items().none { it.name == "ITEM_B" })
    }

    @Test
    fun approvedOverwriteWithoutBiometricTokenIsDenied() {
        val f = fixture()
        f.repo.add("OPENAI_API_KEY", "old-secret")
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "new-secret", conflict = PutProtocol.CONFLICT_OVERWRITE)

        assertTrue(f.processor.processApproved(req, null) is PutOutcome.Denied)
        assertTrue(f.processor.processApproved(req, PutBiometricApproval("other-req", clock + 60_000)) is PutOutcome.Denied)
        assertTrue(f.processor.processApproved(req, PutBiometricApproval(req.request_id, clock - 1)) is PutOutcome.Denied)
        assertEquals("old-secret", f.repo.items().single().secret)
        assertEquals(0, f.broker.uploadCount)

        val token = biometricToken(req)
        assertTrue(f.processor.processApproved(req, token) is PutOutcome.Completed)
        assertTrue(f.processor.processApproved(req, token) is PutOutcome.Denied)
    }

    @Test
    fun consumedRequestKeyReplayIsDenied() {
        val f = fixture()
        val (reqA, _) = putRequest(f.repo, "REPLAY_A", "secret-a", requestKey = "shared-key")
        assertTrue(f.processor.processAutomatic(reqA) is PutOutcome.Completed)
        assertEquals(1, f.broker.uploadCount)

        val (reqB, _) = putRequest(f.repo, "REPLAY_B", "secret-b", requestKey = "shared-key", requestId = "req-replay-b")
        val outcome = f.processor.processAutomatic(reqB)
        assertTrue("expected Denied, got $outcome", outcome is PutOutcome.Denied)
        assertEquals(1, f.broker.uploadCount)
    }

    @Test
    fun overwritePreservesPurposeGroupAndRevokesLegacyLeaseById() {
        val f = fixture()
        val purposeExtra = mapOf(
            "purpose" to org.json.JSONObject.quote("old purpose"),
            "purpose_short" to org.json.JSONObject.quote("old"),
            "purpose_source" to org.json.JSONObject.quote("manual"),
        )
        f.repo.add("OPENAI_API_KEY", "old-secret", extra = purposeExtra)
        val target = f.repo.items().single()
        f.broker.leasesList += ActiveLease(id = "lease-legacy", deviceId = "dev-1", item = "OPENAI_API_KEY")
        val (req, _) = putRequest(f.repo, "OPENAI_API_KEY", "new-secret", conflict = PutProtocol.CONFLICT_OVERWRITE)

        val outcome = f.processor.processApproved(req, biometricToken(req))

        assertTrue(outcome is PutOutcome.Completed)
        val item = f.repo.items().single()
        assertEquals("new-secret", item.secret)
        assertEquals(purposeExtra, item.extra.filterKeys { it.startsWith("purpose") })
        assertEquals(listOf(target.id), f.broker.revokedItems)
        assertEquals(listOf("lease-legacy"), f.broker.revokedIds)
    }

    @Test
    fun completionJournalSurvivesStoreRecreation() {
        val file = File(tmp.newFolder("journal"), "put-completions.json")
        val completion = PutCompletion(
            action = PutProtocol.ACTION_ADDED,
            vaultItemId = "item-1",
            vaultRev = 2,
            writtenAt = java.time.Instant.ofEpochSecond(clock / 1000).toString(),
            auditReported = true,
            requestKey = "rk-1",
            payloadSha256 = "abc123",
            vaultId = "vault-1",
            item = "ITEM_A",
            field = VaultField.PASSWORD,
        )
        PutCompletionStore(file, nowMs = { clock }).put("gw|vault-1|req-1", completion)
        val restored = PutCompletionStore(file, nowMs = { clock }).get("gw|vault-1|req-1")
        assertEquals(completion, restored)
    }
}
