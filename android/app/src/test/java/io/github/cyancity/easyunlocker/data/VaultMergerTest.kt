package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class VaultMergerTest {
    private fun item(id: String, name: String, secret: String = "s-$id", at: Long = 0, aliases: List<String> = emptyList()) =
        VaultItem(id = id, name = name, aliases = aliases, secret = secret, updatedAt = at)

    private fun vault(vararg items: VaultItem, tombs: Map<String, Long> = emptyMap()) =
        VaultPlaintext(items = items.toList(), vaultId = "v1", tombstones = tombs)

    private fun VaultMerge.byId(id: String) = result.items.firstOrNull { it.id == id }

    @Test
    fun remoteOnlyItemsAreAddedAfterLocalOnes() {
        val merged = VaultMerger.merge(vault(item("a", "github", at = 10)), vault(item("b", "openai", at = 20)))

        assertEquals(listOf("a", "b"), merged.result.items.map { it.id })
        assertEquals(MergeStats(added = 1), merged.stats)
    }

    @Test
    fun localOnlyItemsAreKept() {
        val merged = VaultMerger.merge(vault(item("a", "github", at = 10), item("c", "mine", at = 5)), vault(item("a", "github", at = 10)))

        assertEquals(listOf("a", "c"), merged.result.items.map { it.id })
        assertEquals(MergeStats(), merged.stats)
    }

    @Test
    fun newerRemoteEditReplacesOlderLocal() {
        val merged = VaultMerger.merge(vault(item("a", "github", "old", at = 10)), vault(item("a", "github", "new", at = 20)))

        assertEquals("new", merged.byId("a")!!.secret)
        assertEquals(MergeStats(updated = 1), merged.stats)
    }

    @Test
    fun newerLocalEditIsNotOverwrittenByOlderRemote() {
        val merged = VaultMerger.merge(vault(item("a", "github", "phone", at = 30)), vault(item("a", "github", "desk", at = 20)))

        assertEquals("phone", merged.byId("a")!!.secret)
        assertEquals(MergeStats(), merged.stats)
    }

    @Test
    fun equalStampsTakeRemoteBecausePhoneAlwaysStampsItsOwnWrites() {
        val zero = VaultMerger.merge(vault(item("a", "github", "phone")), vault(item("a", "github", "cli")))
        val same = VaultMerger.merge(vault(item("a", "github", "phone", at = 7)), vault(item("a", "github", "cli", at = 7)))

        assertEquals("cli", zero.byId("a")!!.secret)
        assertEquals("cli", same.byId("a")!!.secret)
    }

    @Test
    fun remoteTombstoneDeletesOlderLocalItem() {
        val merged = VaultMerger.merge(vault(item("a", "github", at = 10)), vault(tombs = mapOf("a" to 15L)))

        assertTrue(merged.result.items.isEmpty())
        assertEquals(mapOf("a" to 15L), merged.result.tombstones)
        assertEquals(MergeStats(removed = 1), merged.stats)
    }

    @Test
    fun localTombstoneKeepsOlderRemoteCopyDeleted() {
        val merged = VaultMerger.merge(vault(tombs = mapOf("a" to 15L)), vault(item("a", "github", at = 10)))

        assertTrue(merged.result.items.isEmpty())
        assertEquals(mapOf("a" to 15L), merged.result.tombstones)
    }

    @Test
    fun editNewerThanDeleteResurrectsAndDropsTombstone() {
        val merged = VaultMerger.merge(vault(tombs = mapOf("a" to 15L)), vault(item("a", "github", at = 20)))

        assertEquals(listOf("a"), merged.result.items.map { it.id })
        assertTrue(merged.result.tombstones.isEmpty())
    }

    @Test
    fun deleteWinsATieWithAnEdit() {
        val merged = VaultMerger.merge(vault(item("a", "github", at = 15)), vault(tombs = mapOf("a" to 15L)))

        assertTrue(merged.result.items.isEmpty())
    }

    @Test
    fun legacyUnstampedItemFallsToAnyTombstone() {
        val merged = VaultMerger.merge(vault(item("a", "github")), vault(tombs = mapOf("a" to 1L)))

        assertTrue(merged.result.items.isEmpty())
    }

    @Test
    fun nameCollisionRenamesTheOlderItemOnBothSidesTheSameWay() {
        val local = vault(item("aaaaaaaa1", "GitHub", at = 10))
        val remote = vault(item("bbbbbbbb2", "github", at = 20))

        val onPhone = VaultMerger.merge(local, remote)
        val onDesktop = VaultMerger.merge(remote, local)

        assertEquals("GitHub (冲突 aaaaaa)", onPhone.byId("aaaaaaaa1")!!.name)
        assertEquals("github", onPhone.byId("bbbbbbbb2")!!.name)
        assertEquals(1, onPhone.stats.renamed)
        assertTrue(VaultMerger.sameContent(onPhone.result, onDesktop.result))
    }

    @Test
    fun collidingAliasIsDroppedFromTheLosingItem() {
        val merged = VaultMerger.merge(
            vault(item("a", "github", at = 10, aliases = listOf("gh", "code"))),
            vault(item("b", "gitlab", at = 20, aliases = listOf("GH"))),
        )

        assertEquals(listOf("code"), merged.byId("a")!!.aliases)
        assertEquals(listOf("GH"), merged.byId("b")!!.aliases)
    }

    @Test
    fun mergeIsIdempotentAndIdenticalSidesChangeNothing() {
        val local = vault(item("a", "github", at = 10), item("c", "mine", at = 40), tombs = mapOf("x" to 3L))
        val remote = vault(item("a", "github", "new", at = 20), item("b", "openai", at = 30), tombs = mapOf("c" to 35L))

        val once = VaultMerger.merge(local, remote).result
        val twice = VaultMerger.merge(once, remote).result
        val self = VaultMerger.merge(once, once)

        assertEquals(once, twice)
        assertEquals(once, self.result)
        assertEquals(MergeStats(), self.stats)
    }

    @Test
    fun sameContentIgnoresItemOrderButNotFields() {
        val a = vault(item("a", "github", at = 1), item("b", "openai", at = 2))
        val b = vault(item("b", "openai", at = 2), item("a", "github", at = 1))

        assertTrue(VaultMerger.sameContent(a, b))
        assertFalse(VaultMerger.sameContent(a, vault(item("a", "github", at = 1))))
        assertFalse(VaultMerger.sameContent(a, a.copy(tombstones = mapOf("z" to 1L))))
    }
}
