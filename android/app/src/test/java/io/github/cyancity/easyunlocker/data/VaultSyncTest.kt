package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.json.JSONObject
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.io.IOException

class VaultSyncTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private val code = VaultCrypto.newRecoveryCode()
    private var clock = 1_000L
    private var folders = 0

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
    }

    /** 内存里的 Broker：legacy = 老版本，不报 rev、不认 since_rev / expected_rev。 */
    private class FakeBroker(var blob: String? = null, val legacy: Boolean = false, var wrap: String = "") : VaultRemote {
        var rev = if (blob == null) 0L else 1L
        /** 每次上传前先被别的写入方抢写一份，用来造连续 409。 */
        val racingWrites = ArrayDeque<String>()
        var offline = false
        /** 在 fetch 返回前插一步，模拟网络途中另一线程完成导入换库。 */
        var beforeFetchReturn: (() -> Unit)? = null
        val sinceRevs = mutableListOf<Long?>()
        val expectedRevs = mutableListOf<Long?>()

        override fun fetch(sinceRev: Long?): VaultPull {
            if (offline) throw IOException("offline")
            sinceRevs += sinceRev
            beforeFetchReturn?.invoke()
            val current = blob ?: return VaultPull.Missing
            if (!legacy && sinceRev == rev) return VaultPull.NotModified
            return VaultPull.Fetched(current, wrap, if (legacy) null else rev)
        }

        override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush {
            if (offline) throw IOException("offline")
            expectedRevs += expectedRev
            racingWrites.removeFirstOrNull()?.let { overwrite(it) }
            if (!legacy && expectedRev != null && expectedRev != rev) return VaultPush.Conflict(rev)
            this.blob = blob
            this.wrap = wrap
            rev++
            return VaultPush.Stored(if (legacy) null else rev)
        }

        /** 另一台设备（桌面 / CLI）绕过手机直接写了一份。 */
        fun overwrite(next: String) {
            blob = next
            rev++
        }
    }

    private fun repo(name: String): VaultRepository {
        val dir = tmp.newFolder("$name-${folders++}")
        return VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")), now = { clock })
    }

    private fun phone(): VaultRepository = repo("phone").also { it.create(code, sealBiometric = false) }

    /** 同一把库钥匙的第二台写入方，代表桌面或 CLI。 */
    private fun desk(from: String, recovery: String = code): VaultRepository =
        repo("desk").also { it.importBytes(from.toByteArray(), recovery) }

    private fun blobOf(repo: VaultRepository) = String(repo.exportBytes(), Charsets.UTF_8)

    private fun namesIn(blob: String, recovery: String = code): Map<String, String> =
        desk(blob, recovery).items().associate { it.name to it.secret }

    /** 另一把恢复码的独立库，模拟用户从别处导入的备份。 */
    private fun otherVault(recovery: String, name: String, secret: String): VaultRepository =
        repo("other").also {
            it.create(recovery, sealBiometric = false)
            it.add(name, secret)
        }

    @Test
    fun pullMergesDesktopEditsAndPushesPhoneOnlyItemsBack() {
        val phone = phone()
        phone.add("github", "gh-1")
        val broker = FakeBroker(blobOf(phone))
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk-1")
        desk.update(desk.items().single { it.name == "github" }.id, "github", "gh-2")
        broker.overwrite(blobOf(desk))
        clock = 2_500
        phone.add("mine", "local-1")

        val result = VaultSyncer(phone).pull("gw", broker)

        assertEquals(SyncResult.Synced(MergeStats(added = 1, updated = 1)), result)
        assertEquals(mapOf("github" to "gh-2", "mine" to "local-1", "openai" to "sk-1"), phone.items().associate { it.name to it.secret })
        assertEquals(mapOf("github" to "gh-2", "mine" to "local-1", "openai" to "sk-1"), namesIn(broker.blob!!))
        assertEquals(listOf<Long?>(2L), broker.expectedRevs)
    }

    @Test
    fun newerPhoneEditIsNotSilentlyOverwrittenByOlderRemote() {
        val phone = phone()
        phone.add("github", "gh-1")
        val broker = FakeBroker(blobOf(phone))
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.update(desk.items().single().id, "github", "desk")
        broker.overwrite(blobOf(desk))
        clock = 3_000
        phone.update(phone.items().single().id, "github", "phone")

        VaultSyncer(phone).pull("gw", broker)

        assertEquals("phone", phone.items().single().secret)
        assertEquals(mapOf("github" to "phone"), namesIn(broker.blob!!))
    }

    @Test
    fun remoteDeleteRemovesItemAndPhoneDeleteIsNotResurrected() {
        val phone = phone()
        phone.add("github", "gh")
        phone.add("openai", "sk")
        val broker = FakeBroker(blobOf(phone))
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.delete(desk.items().single { it.name == "github" }.id)
        broker.overwrite(blobOf(desk))
        phone.delete(phone.items().single { it.name == "openai" }.id)

        val result = VaultSyncer(phone).pull("gw", broker)

        assertEquals(SyncResult.Synced(MergeStats(removed = 1)), result)
        assertTrue(phone.items().isEmpty())
        assertTrue(namesIn(broker.blob!!).isEmpty())
    }

    @Test
    fun corruptRemoteIsRejectedAndLocalVaultIsUntouched() {
        val phone = phone()
        phone.add("github", "gh")
        val good = JSONObject(blobOf(phone))
        val ct = VaultCrypto.unb64(good.getString("ciphertext")).also { it[0] = (it[0].toInt() xor 1).toByte() }
        val broker = FakeBroker(good.put("ciphertext", VaultCrypto.b64(ct)).toString())
        val before = phone.exportBytes()
        val syncer = VaultSyncer(phone)

        assertEquals(SyncResult.Rejected, syncer.pull("gw", broker))
        assertEquals(SyncResult.Rejected, syncer.push("gw", broker))
        assertArrayEquals(before, phone.exportBytes())
        assertTrue(broker.expectedRevs.isEmpty())
    }

    @Test
    fun foreignVaultUnderAnotherKeyIsRejected() {
        val phone = phone()
        val other = repo("other").also { it.create(VaultCrypto.newRecoveryCode(), sealBiometric = false) }
        other.add("github", "theirs")

        assertTrue(phone.mergeRemote(blobOf(other)) is RemoteMerge.Rejected)
        assertTrue(phone.items().isEmpty())
    }

    @Test
    fun lockedVaultRefusesToMergeOrFetch() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        phone.lock()
        val before = phone.exportBytes()

        assertEquals(RemoteMerge.Locked, phone.mergeRemote(broker.blob!!))
        assertEquals(SyncResult.Locked, VaultSyncer(phone).pull("gw", broker))
        assertArrayEquals(before, phone.exportBytes())
        assertTrue(broker.sinceRevs.isEmpty())
    }

    @Test
    fun unchangedRevSkipsWithNotModifiedAndUploadsNothing() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)

        assertEquals(SyncResult.Synced(MergeStats()), syncer.pull("gw", broker))
        val before = phone.exportBytes()
        assertEquals(SyncResult.UpToDate, syncer.pull("gw", broker))

        assertEquals(listOf<Long?>(null, 1L), broker.sinceRevs)
        assertArrayEquals(before, phone.exportBytes())
        assertTrue(broker.expectedRevs.isEmpty())
    }

    @Test
    fun legacyBrokerNeverGetsSinceRevOrExpectedRev() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone), legacy = true)
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        clock = 2_000
        phone.add("openai", "sk")

        assertEquals(SyncResult.Synced(MergeStats()), syncer.push("gw", broker))
        syncer.pull("gw", broker)

        assertEquals(listOf<Long?>(null, null, null), broker.sinceRevs)
        assertEquals(listOf<Long?>(null), broker.expectedRevs)
        assertEquals(setOf("github", "openai"), namesIn(broker.blob!!).keys)
    }

    @Test
    fun pushConflictPullsMergesAndRetriesWithTheFreshRev() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        clock = 3_000
        phone.add("mine", "local")

        val result = syncer.push("gw", broker)

        assertEquals(SyncResult.Synced(MergeStats(added = 1)), result)
        assertEquals(listOf<Long?>(1L, 2L), broker.expectedRevs)
        assertEquals(setOf("github", "openai", "mine"), namesIn(broker.blob!!).keys)
        assertEquals(setOf("github", "openai", "mine"), phone.items().map { it.name }.toSet())
    }

    @Test
    fun firstPushWithUnknownRevPullsBeforeUploading() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))

        VaultSyncer(phone).push("gw", broker)

        assertEquals(setOf("github", "openai"), namesIn(broker.blob!!).keys)
        assertEquals(setOf("github", "openai"), phone.items().map { it.name }.toSet())
    }

    @Test
    fun emptyBrokerReceivesTheLocalVault() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker()

        assertEquals(SyncResult.UpToDate, VaultSyncer(phone).pull("gw", broker))
        assertEquals(setOf("github"), namesIn(broker.blob!!).keys)
        assertEquals(listOf<Long?>(null), broker.expectedRevs)
    }

    @Test
    fun networkFailureKeepsLocalVaultAndReportsFailure() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone)).apply { offline = true }
        val before = phone.exportBytes()

        val result = VaultSyncer(phone).pull("gw", broker)

        assertTrue(result is SyncResult.Failed)
        assertTrue(result.label().startsWith("同步失败，已保留本地库"))
        assertArrayEquals(before, phone.exportBytes())
        assertEquals("gh", phone.items().single().secret)
    }

    @Test
    fun switchingGatewayForgetsTheOldRev() {
        val phone = phone()
        phone.add("github", "gh")
        val first = FakeBroker(blobOf(phone))
        val second = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw-1", first)

        syncer.pull("gw-2", second)

        assertEquals(listOf<Long?>(null), second.sinceRevs)
    }

    @Test
    fun phoneWritesAreStampedAndDeletesTravelAsTombstones() {
        val phone = phone()
        clock = 5_000
        phone.add("github", "gh")
        assertEquals(5_000L, phone.items().single().updatedAt)
        val desk = desk(blobOf(phone))
        clock = 6_000
        phone.delete(phone.items().single().id)

        val merged = desk.mergeRemote(blobOf(phone))

        merged as RemoteMerge.Merged
        assertEquals(MergeStats(removed = 1), merged.stats)
        assertTrue(merged.localChanged)
        assertFalse(merged.remoteBehind)
        assertTrue(desk.items().isEmpty())
    }

    /** 用恢复码推出与 like 同一把库钥匙，把任意明文 JSON 封成远端 blob。 */
    private fun seal(plain: String, like: String): String {
        val f = VaultCodec.parseFile(like)
        val key = VaultCrypto.deriveKey(VaultCrypto.normalizeRecovery(code), VaultCrypto.unb64(f.salt), f.ops, f.memKiB)
        val (nonce, ct) = VaultCrypto.encryptVault(key, plain.toByteArray(Charsets.UTF_8))
        return VaultCodec.encodeFile(f.salt, VaultCrypto.b64(nonce), VaultCrypto.b64(ct), f.ops, f.memKiB)
    }

    private fun open(blob: String): VaultPlaintext {
        val f = VaultCodec.parseFile(blob)
        val key = VaultCrypto.deriveKey(VaultCrypto.normalizeRecovery(code), VaultCrypto.unb64(f.salt), f.ops, f.memKiB)
        val plain = VaultCrypto.decryptVault(key, VaultCrypto.unb64(f.nonce), VaultCrypto.unb64(f.ciphertext))
        return VaultCodec.decodePlain(String(plain, Charsets.UTF_8))
    }

    @Test
    fun pushAfterLockUploadsNothingEvenWithAKnownRev() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        clock = 2_000
        phone.add("openai", "sk")
        phone.lock()

        assertEquals(SyncResult.Locked, syncer.push("gw", broker))
        assertNull(phone.exportPayloadIfUnlocked())
        assertTrue(broker.expectedRevs.isEmpty())
        assertEquals(setOf("github"), namesIn(broker.blob!!).keys)
    }

    @Test
    fun mergeSavesWithoutFiringOnSaved() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        var saves = 0
        phone.onSaved = { saves++ }

        assertEquals(SyncResult.Synced(MergeStats(added = 1)), VaultSyncer(phone).pull("gw", broker))

        assertEquals(0, saves)
        assertEquals(setOf("github", "openai"), phone.items().map { it.name }.toSet())
    }

    @Test
    fun endlessConflictsStopAfterThreeUploads() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val desk = desk(broker.blob!!)
        repeat(5) {
            clock += 100
            desk.add("desk-$it", "v")
            broker.racingWrites += blobOf(desk)
        }
        clock += 100
        phone.add("mine", "local")
        var saves = 0
        phone.onSaved = { saves++ }

        assertEquals(SyncResult.Busy, syncer.push("gw", broker))
        assertEquals(3, broker.expectedRevs.size)
        assertEquals(0, saves)
    }

    @Test
    fun statsAccumulateAcrossConflictRounds() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.racingWrites += blobOf(desk)
        desk.add("third", "t")
        broker.racingWrites += blobOf(desk)
        clock = 3_000
        phone.add("mine", "local")

        assertEquals(SyncResult.Synced(MergeStats(added = 2)), syncer.push("gw", broker))
        assertEquals(setOf("github", "openai", "third", "mine"), namesIn(broker.blob!!).keys)
    }

    @Test
    fun unknownFieldsFromOtherWritersSurviveMergeAndUpload() {
        val phone = phone()
        phone.add("mine", "local")
        val like = blobOf(phone)
        val remotePlain = """{"vault_id":"${phone.vaultId()}","origin":"cli","tags":["a",1,null],"deleted":{},""" +
            """"items":[{"id":"x1","name":"github","aliases":[],"secret":"gh","note":"","updated_at":2000,""" +
            """"totp":{"digits":6},"url":"example"}]}"""
        val broker = FakeBroker(seal(remotePlain, like))

        VaultSyncer(phone).pull("gw", broker)

        val uploaded = open(broker.blob!!)
        val github = uploaded.items.single { it.id == "x1" }
        assertEquals(setOf("totp", "url"), github.extra.keys)
        assertEquals("\"cli\"", uploaded.extra["origin"])
        assertEquals("[\"a\",1,null]", uploaded.extra["tags"])
        assertEquals(setOf("mine", "github"), uploaded.items.map { it.name }.toSet())
    }

    @Test
    fun legacyBrokerPushPullsAndMergesBeforeOverwriting() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone), legacy = true)
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        clock = 3_000
        phone.add("mine", "local")

        syncer.push("gw", broker)

        assertEquals(setOf("github", "openai", "mine"), namesIn(broker.blob!!).keys)
        assertEquals(2, broker.sinceRevs.size)
    }

    @Test
    fun slowPhoneClockStillProducesNewerEditsAndDeletes() {
        val phone = phone()
        clock = 5_000
        phone.add("github", "gh")
        val id = phone.items().single().id
        val desk = desk(blobOf(phone))
        clock = 1_000
        phone.update(id, "github", "gh-2")
        assertEquals(5_001L, phone.items().single().updatedAt)
        phone.delete(id)

        val merged = desk.mergeRemote(blobOf(phone))

        assertTrue(merged is RemoteMerge.Merged)
        assertTrue(desk.items().isEmpty())
    }

    @Test
    fun importAnotherVaultDoesNotOverwriteGatewayOnNextPush() {
        val phone = phone()
        phone.add("github", "gh-old")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val gatewayBefore = broker.blob!!
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        phone.importBytes(other.exportBytes(), otherCode)
        clock = 2_000
        phone.add("mine", "local-new")

        val result = syncer.push("gw", broker)

        assertEquals(SyncResult.OverwriteRequired, result)
        assertTrue(result.label().contains("确认"))
        assertEquals(gatewayBefore, broker.blob)
        assertEquals(1L, broker.rev)
        assertTrue(broker.expectedRevs.isEmpty())
        assertEquals(listOf<Long?>(null, null), broker.sinceRevs)
        assertEquals(setOf("openai", "mine"), phone.items().map { it.name }.toSet())
    }

    @Test
    fun confirmingOverwriteUploadsImportedVaultAndReplacesGateway() {
        val phone = phone()
        phone.add("github", "gh-old")
        val broker = FakeBroker(blobOf(phone))
        val markers = MemoryVaultReplaceMarkers()
        val syncer = VaultSyncer(phone, markers)
        syncer.pull("gw", broker)
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        phone.importBytes(other.exportBytes(), otherCode)
        clock = 2_000
        phone.add("mine", "local-new")
        assertEquals(SyncResult.OverwriteRequired, syncer.push("gw", broker))
        assertTrue(broker.expectedRevs.isEmpty())

        val result = syncer.overwriteRemote(
            "gw", broker, phone.vaultReplaceToken(), markers.pendingToken("gw")!!,
        )

        assertEquals(SyncResult.Synced(MergeStats()), result)
        assertEquals(mapOf("openai" to "sk-new", "mine" to "local-new"), namesIn(broker.blob!!, otherCode))
        assertEquals(listOf<Long?>(1L), broker.expectedRevs)
        assertEquals(2L, broker.rev)
    }

    @Test
    fun importingOlderBackupOfSameVaultMergesRemoteEditsInsteadOfOverwriting() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val olderBackup = phone.exportBytes()
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        phone.importBytes(olderBackup, code)
        clock = 3_000
        phone.add("mine", "local")

        val result = syncer.push("gw", broker)

        assertEquals(SyncResult.Synced(MergeStats(added = 1)), result)
        assertEquals(setOf("github", "openai", "mine"), namesIn(broker.blob!!).keys)
        assertEquals(setOf("github", "openai", "mine"), phone.items().map { it.name }.toSet())
    }

    @Test
    fun importUploadsToEmptyGatewayWithoutAskingForConfirmation() {
        val phone = phone()
        val syncer = VaultSyncer(phone)
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        phone.importBytes(other.exportBytes(), otherCode)
        val broker = FakeBroker()

        val result = syncer.push("gw", broker)

        assertEquals(SyncResult.UpToDate, result)
        assertEquals(setOf("openai"), namesIn(broker.blob!!, otherCode).keys)
    }

    @Test
    fun remoteRekeyWithoutLocalImportStillRejected() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        broker.overwrite(blobOf(other))

        val result = syncer.pull("gw", broker)

        assertEquals(SyncResult.Rejected, result)
        assertTrue(broker.expectedRevs.isEmpty())
        assertEquals(setOf("github"), phone.items().map { it.name }.toSet())
    }

    @Test
    fun importDuringNotModifiedFetchDoesNotUploadNewVaultWithOldRev() {
        val phone = phone()
        phone.add("github", "gh-old")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val gatewayBefore = broker.blob!!
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        broker.beforeFetchReturn = {
            broker.beforeFetchReturn = null
            phone.importBytes(other.exportBytes(), otherCode)
        }

        syncer.pull("gw", broker)

        assertEquals(gatewayBefore, broker.blob)
        assertTrue(broker.expectedRevs.isEmpty())
    }

    @Test
    fun importDuringOverwriteFetchAbortsOverwriteAndAsksAgain() {
        val phone = phone()
        phone.add("github", "gh-old")
        val broker = FakeBroker(blobOf(phone))
        val markers = MemoryVaultReplaceMarkers()
        val syncer = VaultSyncer(phone, markers)
        syncer.pull("gw", broker)
        val gatewayBefore = broker.blob!!
        val firstCode = VaultCrypto.newRecoveryCode()
        val first = otherVault(firstCode, "openai", "sk-new")
        phone.importBytes(first.exportBytes(), firstCode)
        assertEquals(SyncResult.OverwriteRequired, syncer.push("gw", broker))
        val confirmedToken = phone.vaultReplaceToken()
        val confirmedMarker = markers.pendingToken("gw")!!
        val secondCode = VaultCrypto.newRecoveryCode()
        val second = otherVault(secondCode, "stripe", "sk-second")
        broker.beforeFetchReturn = {
            broker.beforeFetchReturn = null
            phone.importBytes(second.exportBytes(), secondCode)
        }

        val result = syncer.overwriteRemote("gw", broker, confirmedToken, confirmedMarker)

        assertEquals(SyncResult.OverwriteRequired, result)
        assertEquals(gatewayBefore, broker.blob)
        assertTrue(broker.expectedRevs.isEmpty())
    }

    @Test
    fun importBeforeMergeRetriesInsteadOfRejectingAsRekey() {
        val phone = phone()
        phone.add("github", "gh-old")
        val broker = FakeBroker(blobOf(phone))
        val syncer = VaultSyncer(phone)
        syncer.pull("gw", broker)
        val gatewayBefore = broker.blob!!
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        broker.beforeFetchReturn = {
            broker.beforeFetchReturn = null
            phone.importBytes(other.exportBytes(), otherCode)
        }

        val result = syncer.pull("gw", broker)

        assertEquals(SyncResult.OverwriteRequired, result)
        assertEquals(gatewayBefore, broker.blob)
        assertTrue(broker.expectedRevs.isEmpty())
    }

    @Test
    fun pendingOverwriteMarkerSurvivesRestartAndIsClearedPerGateway() {
        val markers = MemoryVaultReplaceMarkers()
        val phone = phone()
        phone.add("github", "gh-old")
        val brokerA = FakeBroker(blobOf(phone))
        val syncer1 = VaultSyncer(phone, markers)
        syncer1.pull("gw-a", brokerA)
        val gatewayBefore = brokerA.blob!!
        val brokerB = FakeBroker(gatewayBefore)
        val otherCode = VaultCrypto.newRecoveryCode()
        val other = otherVault(otherCode, "openai", "sk-new")
        phone.importBytes(other.exportBytes(), otherCode)
        markers.markPending("gw-a", phone.vaultReplaceToken())
        markers.markPending("gw-b", phone.vaultReplaceToken())

        // 模拟 App 重启：新同步器只靠持久化标记也能认出两台网关都要确认覆盖
        val syncer2 = VaultSyncer(phone, markers)
        assertEquals(SyncResult.OverwriteRequired, syncer2.pull("gw-a", brokerA))
        assertEquals(SyncResult.OverwriteRequired, syncer2.pull("gw-b", brokerB))
        assertEquals(gatewayBefore, brokerA.blob)
        assertEquals(gatewayBefore, brokerB.blob)

        val overwritten = syncer2.overwriteRemote(
            "gw-a", brokerA, phone.vaultReplaceToken(), markers.pendingToken("gw-a")!!,
        )
        assertEquals(SyncResult.Synced(MergeStats()), overwritten)
        assertNull(markers.pendingToken("gw-a"))
        assertEquals(phone.vaultReplaceToken(), markers.pendingToken("gw-b"))
        assertEquals(SyncResult.OverwriteRequired, syncer2.pull("gw-b", brokerB))
        assertEquals(gatewayBefore, brokerB.blob)
    }

    @Test
    fun overwriteConfirmationIsVoidAfterAnotherImport() {
        val phone = phone()
        phone.add("github", "gh-old")
        val broker = FakeBroker(blobOf(phone))
        val markers = MemoryVaultReplaceMarkers()
        val syncer = VaultSyncer(phone, markers)
        syncer.pull("gw", broker)
        val gatewayBefore = broker.blob!!
        val firstCode = VaultCrypto.newRecoveryCode()
        val first = otherVault(firstCode, "openai", "sk-new")
        phone.importBytes(first.exportBytes(), firstCode)
        assertEquals(SyncResult.OverwriteRequired, syncer.push("gw", broker))
        val staleToken = phone.vaultReplaceToken()
        val staleMarker = markers.pendingToken("gw")!!
        val secondCode = VaultCrypto.newRecoveryCode()
        val second = otherVault(secondCode, "stripe", "sk-second")
        phone.importBytes(second.exportBytes(), secondCode)

        val result = syncer.overwriteRemote("gw", broker, staleToken, staleMarker)

        assertEquals(SyncResult.OverwriteRequired, result)
        assertEquals(gatewayBefore, broker.blob)
        assertTrue(broker.expectedRevs.isEmpty())
    }

    @Test
    fun manualOverwriteAfterOfflineSyncStillMergesSameVaultInsteadOfOverwriting() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val markers = MemoryVaultReplaceMarkers()
        val syncer = VaultSyncer(phone, markers)
        syncer.pull("gw", broker)
        val olderBackup = phone.exportBytes()
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        phone.importBytes(olderBackup, code)
        broker.offline = true
        assertTrue(syncer.push("gw", broker) is SyncResult.Failed)
        broker.offline = false

        val result = syncer.overwriteRemote(
            "gw", broker, phone.vaultReplaceToken(), markers.pendingToken("gw")!!,
        )

        assertEquals(SyncResult.Synced(MergeStats(added = 1)), result)
        assertEquals(setOf("github", "openai"), namesIn(broker.blob!!).keys)
        assertEquals(setOf("github", "openai"), phone.items().map { it.name }.toSet())
        assertNull(markers.pendingToken("gw"))
    }

    @Test
    fun overwriteConflictRetriesByMergingSameVaultEachRound() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone))
        val markers = MemoryVaultReplaceMarkers()
        val syncer = VaultSyncer(phone, markers)
        syncer.pull("gw", broker)
        val olderBackup = phone.exportBytes()
        val desk = desk(broker.blob!!)
        clock = 2_000
        desk.add("openai", "sk")
        broker.overwrite(blobOf(desk))
        phone.importBytes(olderBackup, code)
        clock = 3_000
        phone.add("mine", "local")
        broker.offline = true
        assertTrue(syncer.push("gw", broker) is SyncResult.Failed)
        broker.offline = false
        clock = 4_000
        desk.add("stripe", "ss")
        broker.racingWrites += blobOf(desk)

        val result = syncer.overwriteRemote(
            "gw", broker, phone.vaultReplaceToken(), markers.pendingToken("gw")!!,
        )

        assertEquals(SyncResult.Synced(MergeStats(added = 2)), result)
        assertEquals(setOf("github", "openai", "stripe", "mine"), namesIn(broker.blob!!).keys)
        assertEquals(setOf("github", "openai", "stripe", "mine"), phone.items().map { it.name }.toSet())
        assertNull(markers.pendingToken("gw"))
    }

    @Test
    fun changingGatewayUrlMigratesPendingMarkerAndPromptedFlag() {
        val markers = MemoryVaultReplaceMarkers()
        markers.markPending("id|https://old.example", "replace-1")
        markers.markAutoPrompted("id|https://old.example", "replace-1")

        markers.migratePending("id|https://old.example", "id|https://new.example")

        assertNull(markers.pendingToken("id|https://old.example"))
        assertEquals("replace-1", markers.pendingToken("id|https://new.example"))
        assertTrue(markers.wasAutoPrompted("id|https://new.example", "replace-1"))
    }

    @Test
    fun autoPromptedFlagIsOncePerReplacement() {
        val markers = MemoryVaultReplaceMarkers()
        markers.markPending("gw", "replace-1")
        assertFalse(markers.wasAutoPrompted("gw", "replace-1"))
        markers.markAutoPrompted("gw", "replace-1")
        assertTrue(markers.wasAutoPrompted("gw", "replace-1"))
        markers.markPending("gw", "replace-1")
        assertTrue(markers.wasAutoPrompted("gw", "replace-1"))
        markers.markPending("gw", "replace-2")
        assertFalse(markers.wasAutoPrompted("gw", "replace-2"))
        markers.clearPending("gw")
        assertNull(markers.pendingToken("gw"))
        assertTrue(markers.pendingKeys().isEmpty())
    }

    @Test
    fun phoneWithoutPasswordCarriesTheRemoteWrapBack() {
        val phone = phone()
        phone.add("github", "gh")
        val broker = FakeBroker(blobOf(phone), wrap = "{\"wrapped\":\"desk\"}")
        val syncer = VaultSyncer(phone)

        assertEquals(SyncResult.Synced(MergeStats()), syncer.pull("gw", broker))
        assertTrue(broker.expectedRevs.isEmpty())
        clock = 2_000
        phone.add("openai", "sk")
        syncer.push("gw", broker)

        assertEquals("{\"wrapped\":\"desk\"}", broker.wrap)
        assertEquals(setOf("github", "openai"), namesIn(broker.blob!!).keys)
    }

    @Test
    fun explicitPasswordClearIsPropagated() {
        val phone = phone()
        phone.add("github", "gh")
        phone.setInitialPasswordInOnboarding("long-enough-pass")
        phone.clearPasswordWithOldPassword("long-enough-pass")
        val broker = FakeBroker(blobOf(phone), wrap = "{\"wrapped\":\"old\"}")

        VaultSyncer(phone).pull("gw", broker)

        assertEquals("", broker.wrap)
    }

    @Test
    fun malformedRemotePlaintextIsRejected() {
        val phone = phone()
        phone.add("github", "gh")
        val like = blobOf(phone)
        val before = phone.exportBytes()
        val bad = listOf(
            """{"vault_id":"","deleted":{}}""",
            """{"items":{},"vault_id":""}""",
            """{"items":[{"id":"","name":"x","aliases":[],"secret":"s"}]}""",
            """{"items":[{"id":"a","name":" ","aliases":[],"secret":"s"}]}""",
            """{"items":[{"id":"a","name":"#items","aliases":[],"secret":"s"}]}""",
        )

        bad.forEach { assertTrue(it, phone.mergeRemote(seal(it, like)) is RemoteMerge.Rejected) }
        assertArrayEquals(before, phone.exportBytes())
    }

    @Test
    fun nullRemoteVaultIdIsAcceptedAsBlank() {
        val phone = phone()
        val like = blobOf(phone)
        val remote = """{"vault_id":null,"items":[{"id":"r1","name":"openai","aliases":[],"secret":"sk","updated_at":9}]}"""

        val merged = phone.mergeRemote(seal(remote, like))

        assertTrue(merged is RemoteMerge.Merged)
        assertEquals(setOf("openai"), phone.items().map { it.name }.toSet())
        assertFalse(phone.vaultId() == "null")
    }
}
