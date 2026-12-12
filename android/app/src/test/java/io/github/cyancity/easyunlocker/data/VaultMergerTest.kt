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
    fun equalStampsBreakTiesByContentTheSameWayOnBothSides() {
        val phone = vault(item("a", "github", "phone", at = 7))
        val cli = vault(item("a", "github", "cli", at = 7))

        val onPhone = VaultMerger.merge(phone, cli)
        val onCli = VaultMerger.merge(cli, phone)

        assertEquals("phone", onPhone.byId("a")!!.secret)
        assertEquals("phone", onCli.byId("a")!!.secret)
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

    @Test
    fun mergeIsCommutativeAcrossEditsTombstonesRenamesAndExtras() {
        val a = VaultPlaintext(
            items = listOf(
                item("a", "github", "a1", at = 10),
                item("b", "openai", "x", at = 5).copy(extra = mapOf("url" to "\"one\"")),
                item("c", "shared", "c", at = 3),
            ),
            vaultId = "v1",
            tombstones = mapOf("d" to 9L),
            extra = mapOf("origin" to "\"phone\""),
        )
        val b = VaultPlaintext(
            items = listOf(
                item("a", "github", "a2", at = 10),
                item("b", "openai", "y", at = 5).copy(extra = mapOf("totp" to "{\"digits\":6}")),
                item("d", "gone", at = 4),
                item("e", "SHARED", "e", at = 3),
            ),
            vaultId = "v1",
            tombstones = mapOf("c" to 1L),
            extra = mapOf("origin" to "\"cli\"", "tags" to "[1]"),
        )

        val ab = VaultMerger.merge(a, b).result
        val ba = VaultMerger.merge(b, a).result

        assertTrue(VaultMerger.sameContent(ab, ba))
        assertEquals(setOf("a", "b", "c", "e"), ab.items.map { it.id }.toSet())
        assertEquals(mapOf("origin" to "\"phone\"", "tags" to "[1]"), ab.extra)
    }

    @Test
    fun itemExtrasAreUnionedWithTheWinnerTakingSharedKeys() {
        val local = vault(item("a", "github", at = 10).copy(extra = mapOf("url" to "\"old\"", "tags" to "[1]")))
        val remote = vault(item("a", "github", at = 20).copy(extra = mapOf("url" to "\"new\"", "totp" to "null")))

        val merged = VaultMerger.merge(local, remote).byId("a")!!

        assertEquals(mapOf("url" to "\"new\"", "tags" to "[1]", "totp" to "null"), merged.extra)
    }

    @Test
    fun sameContentComparesExtras() {
        val plain = vault(item("a", "github", at = 1))

        assertFalse(VaultMerger.sameContent(plain, plain.copy(extra = mapOf("origin" to "\"cli\""))))
        assertFalse(VaultMerger.sameContent(plain, vault(item("a", "github", at = 1).copy(extra = mapOf("url" to "1")))))
    }

    @Test
    fun duplicateAliasesInsideOneItemAreDeduplicated() {
        val merged = VaultMerger.merge(vault(item("a", "github", at = 1, aliases = listOf("gh", "GH", "code"))), vault())

        assertEquals(listOf("gh", "code"), merged.byId("a")!!.aliases)
    }

    @Test
    fun conflictNameFallsBackToFullIdAndCounterWhenTaken() {
        val merged = VaultMerger.merge(
            vault(
                item("winner", "github", at = 30),
                item("abcdef-1", "github (冲突 abcdef)", at = 20),
                item("abcdef-2", "github (冲突 abcdef-2)", at = 15),
            ),
            vault(item("abcdef-2", "github (冲突 abcdef-2)", at = 15), item("abcdef-3", "github", at = 10)),
        )

        val names = merged.result.items.map { it.name.lowercase() }
        assertEquals(names.size, names.toSet().size)
        assertEquals("github (冲突 abcdef-3)", merged.byId("abcdef-3")!!.name)
    }

    @Test
    fun conflictNameGetsNumericSuffixWhenFullIdNameIsAlsoTaken() {
        val merged = VaultMerger.merge(
            vault(
                item("w", "github", at = 30),
                item("x1", "github (冲突 abcdef)", at = 29),
                item("x2", "github (冲突 abcdefgh)", at = 28),
            ),
            vault(item("abcdefgh", "github", at = 10)),
        )

        assertEquals("github (冲突 abcdefgh)-2", merged.byId("abcdefgh")!!.name)
    }

    @Test
    fun mergeStatsAddUp() {
        assertEquals(MergeStats(3, 2, 1, 1), MergeStats(added = 1, updated = 2) + MergeStats(added = 2, removed = 1, renamed = 1))
    }

    @Test
    fun divergentPurposeClearCoversWholeGroupBothDirections() {
        val desktopBase = item("a", "github", at = 100).copy(
            extra = mapOf(
                "vendor" to "\"OpenAI\"",
                "purpose" to "\"旧桌面用途\"",
                "purpose_source" to "\"user\"",
            ),
        )
        assertFalse(desktopBase.extra.containsKey(ItemMeta.KEY_PURPOSE_SHORT))
        val androidCopy = desktopBase.copy(
            updatedAt = 150,
            extra = ItemMeta.withPurpose(desktopBase.extra, "安卓新用途。第二句"),
        )
        assertEquals("\"安卓新用途\"", androidCopy.extra[ItemMeta.KEY_PURPOSE_SHORT])
        val cleared = desktopBase.copy(
            updatedAt = 200,
            extra = ItemMeta.withPurpose(desktopBase.extra, ""),
        )

        for (merged in listOf(VaultMerger.merge(vault(cleared), vault(androidCopy)), VaultMerger.merge(vault(androidCopy), vault(cleared)))) {
            val extra = merged.byId("a")!!.extra
            for (key in listOf(ItemMeta.KEY_PURPOSE, ItemMeta.KEY_PURPOSE_SHORT, ItemMeta.KEY_PURPOSE_SOURCE)) {
                assertEquals("merged $key", "\"\"", extra[key])
            }
            assertEquals("\"OpenAI\"", extra["vendor"])
        }
    }

    /** 审查 P1-4：手机上清空用途、把排序首字母改回自动，远端还是旧值，合并后不会复活。 */
    @Test
    fun clearedPurposeAndSortLetterStayClearedAfterMerge() {
        val old = item("a", "github", at = 10).copy(
            extra = ItemMeta.withSortLetter(ItemMeta.withPurpose(mapOf("vendor" to "\"GitHub\""), "发版用。"), 'G'),
        )
        val cleared = old.copy(updatedAt = 20, extra = ItemMeta.withSortLetter(ItemMeta.withPurpose(old.extra, ""), null))

        for (merged in listOf(VaultMerger.merge(vault(cleared), vault(old)), VaultMerger.merge(vault(old), vault(cleared)))) {
            val meta = ItemMeta.of(merged.byId("a")!!)
            assertEquals("", meta.purpose)
            assertEquals("", meta.listPurpose)
            assertEquals(null, meta.sortLetter)
            assertEquals("GitHub", meta.vendor)
        }
    }
}
