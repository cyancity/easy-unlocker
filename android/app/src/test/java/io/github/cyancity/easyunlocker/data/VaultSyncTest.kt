package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.json.JSONObject
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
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
    private class FakeBroker(var blob: String? = null, val legacy: Boolean = false) : VaultRemote {
        var rev = if (blob == null) 0L else 1L
        var wrap = ""
        var offline = false
        val sinceRevs = mutableListOf<Long?>()
        val expectedRevs = mutableListOf<Long?>()

        override fun fetch(sinceRev: Long?): VaultPull {
            if (offline) throw IOException("offline")
            sinceRevs += sinceRev
            val current = blob ?: return VaultPull.Missing
            if (!legacy && sinceRev == rev) return VaultPull.NotModified
            return VaultPull.Fetched(current, wrap, if (legacy) null else rev)
        }

        override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush {
            if (offline) throw IOException("offline")
            expectedRevs += expectedRev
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
    private fun desk(from: String): VaultRepository = repo("desk").also { it.importBytes(from.toByteArray(), code) }

    private fun blobOf(repo: VaultRepository) = String(repo.exportBytes(), Charsets.UTF_8)

    private fun namesIn(blob: String): Map<String, String> = desk(blob).items().associate { it.name to it.secret }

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

        assertEquals(RemoteMerge.Rejected, phone.mergeRemote(blobOf(other)))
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

        assertEquals(SyncResult.UpToDate, syncer.push("gw", broker))
        syncer.pull("gw", broker)

        assertEquals(listOf<Long?>(null, null), broker.sinceRevs)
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

        assertEquals(RemoteMerge.Merged(MergeStats(removed = 1), localChanged = true, remoteBehind = false), merged)
        assertTrue(desk.items().isEmpty())
    }
}
