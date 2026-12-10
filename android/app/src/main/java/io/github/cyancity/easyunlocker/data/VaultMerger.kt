package io.github.cyancity.easyunlocker.data

data class MergeStats(
    val added: Int = 0,
    val updated: Int = 0,
    val removed: Int = 0,
    val renamed: Int = 0,
) {
    operator fun plus(other: MergeStats) = MergeStats(
        added = added + other.added,
        updated = updated + other.updated,
        removed = removed + other.removed,
        renamed = renamed + other.renamed,
    )
}

data class VaultMerge(
    val result: VaultPlaintext,
    val stats: MergeStats,
)

/**
 * 条目级合并：本地库与远端库按条目 id 逐条取新，纯函数、无 I/O。
 *
 * 规则与两侧谁当「本地」无关，merge(A, B) 与 merge(B, A) 内容相同：
 * - 同 id 两边都有：updatedAt 大的胜；相等时按条目内容的字典序取大者。
 *   胜者的 extra 覆盖败者的同名键，败者独有的未知字段保留。
 * - 墓碑：删除时刻 >= 条目 updatedAt 则删除（删改同刻删除胜），否则条目复活、墓碑作废。
 * - 不同 id 撞名：updatedAt 大的（相等取 id 小的）保名，另一条改名为
 *   「名称 (冲突 id前6位)」，仍撞名时用完整 id 再加 -2、-3；撞上的别名直接去掉。改名不改 updatedAt。
 * - 顶层未知字段取并集，同键不同值取字典序大者。
 * - 顺序：本地已有的按本地顺序，远端新增的按远端顺序接在后面（sameContent 不看顺序）。
 */
object VaultMerger {
    fun merge(local: VaultPlaintext, remote: VaultPlaintext): VaultMerge {
        val localById = local.items.associateBy { it.id }
        val remoteById = remote.items.associateBy { it.id }
        val tombs = (local.tombstones.keys + remote.tombstones.keys).associateWith {
            maxOf(local.tombstones[it] ?: 0L, remote.tombstones[it] ?: 0L)
        }
        val order = (local.items.map { it.id } + remote.items.map { it.id }).distinct()

        var added = 0
        var updated = 0
        var removed = 0
        val survivors = mutableListOf<VaultItem>()
        val keptTombs = mutableMapOf<String, Long>()
        for (id in order) {
            val mine = localById[id]
            val theirs = remoteById[id]
            val winner = pick(mine, theirs)
            val deletedAt = tombs[id] ?: 0L
            if (deletedAt > 0 && deletedAt >= winner.updatedAt) {
                keptTombs[id] = deletedAt
                if (mine != null) removed++
                continue
            }
            survivors += winner
            when {
                mine == null -> added++
                winner != mine -> updated++
            }
        }
        tombs.forEach { (id, at) -> if (id !in localById && id !in remoteById && at > 0) keptTombs[id] = at }

        val (items, renamed) = resolveNames(survivors)
        return VaultMerge(
            result = VaultPlaintext(
                items = items,
                vaultId = local.vaultId.ifBlank { remote.vaultId },
                tombstones = keptTombs.toSortedMap(),
                extra = mergeExtra(local.extra, remote.extra),
            ),
            stats = MergeStats(added = added, updated = updated, removed = removed, renamed = renamed),
        )
    }

    /** 内容相同（不看条目顺序）：顺序不同不算差异，免得两台设备为排序互相覆盖。 */
    fun sameContent(a: VaultPlaintext, b: VaultPlaintext): Boolean =
        a.vaultId == b.vaultId &&
            a.tombstones == b.tombstones &&
            a.extra == b.extra &&
            a.items.sortedBy { it.id } == b.items.sortedBy { it.id }

    private fun pick(mine: VaultItem?, theirs: VaultItem?): VaultItem {
        if (mine == null) return theirs!!
        if (theirs == null) return mine
        val mineWins = if (mine.updatedAt != theirs.updatedAt) {
            mine.updatedAt > theirs.updatedAt
        } else {
            contentKey(mine) >= contentKey(theirs)
        }
        val (winner, loser) = if (mineWins) mine to theirs else theirs to mine
        return winner.copy(extra = loser.extra + winner.extra)
    }

    private fun contentKey(item: VaultItem): String = listOf(
        item.name,
        item.aliases.joinToString("\u0000"),
        item.secret,
        item.note,
        item.extra.toSortedMap().toString(),
    ).joinToString("\u0001")

    private fun mergeExtra(a: Map<String, String>, b: Map<String, String>): Map<String, String> =
        (a.keys + b.keys).associateWith { key -> listOfNotNull(a[key], b[key]).max() }

    private fun resolveNames(items: List<VaultItem>): Pair<List<VaultItem>, Int> {
        val priority = items.sortedWith(compareByDescending<VaultItem> { it.updatedAt }.thenBy { it.id })
        val taken = mutableSetOf<String>()
        val fixed = mutableMapOf<String, VaultItem>()
        var renamed = 0
        for (item in priority) {
            var name = item.name
            if (name.lowercase() in taken) {
                name = uniqueName(item, taken)
                renamed++
            }
            taken += name.lowercase()
            val aliases = item.aliases.filter { taken.add(it.lowercase()) }
            fixed[item.id] = if (name == item.name && aliases == item.aliases) item else item.copy(name = name, aliases = aliases)
        }
        return items.map { fixed.getValue(it.id) } to renamed
    }

    private fun uniqueName(item: VaultItem, taken: Set<String>): String {
        val short = "${item.name} (冲突 ${item.id.take(6)})"
        if (short.lowercase() !in taken) return short
        val full = "${item.name} (冲突 ${item.id})"
        var candidate = full
        var n = 2
        while (candidate.lowercase() in taken) candidate = "$full-${n++}"
        return candidate
    }
}
