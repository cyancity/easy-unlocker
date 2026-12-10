package io.github.cyancity.easyunlocker.data

data class MergeStats(
    val added: Int = 0,
    val updated: Int = 0,
    val removed: Int = 0,
    val renamed: Int = 0,
)

data class VaultMerge(
    val result: VaultPlaintext,
    val stats: MergeStats,
)

/**
 * 条目级合并：本地库与远端库按条目 id 逐条取新，纯函数、无 I/O。
 *
 * 规则（双端谁先合并都得到同一份结果）：
 * - 同 id 两边都有：updatedAt 大的胜；相等时取远端。手机自己的写入都会盖新戳，
 *   相等或都为 0 说明改动来自别的写入方（CLI 导入沿用旧戳、老桌面不盖戳）。
 * - 墓碑：删除时刻 >= 条目 updatedAt 则删除（删改同刻删除胜），否则条目复活、墓碑作废。
 * - 不同 id 撞名：updatedAt 大的（相等取 id 小的）保名，另一条改名为
 *   「名称 (冲突 id前6位)」，撞上的别名直接去掉；改名不改 updatedAt。
 * - 顺序：本地已有的按本地顺序，远端新增的按远端顺序接在后面。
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
        val vaultId = local.vaultId.ifBlank { remote.vaultId }
        return VaultMerge(
            result = VaultPlaintext(items = items, vaultId = vaultId, tombstones = keptTombs.toSortedMap()),
            stats = MergeStats(added = added, updated = updated, removed = removed, renamed = renamed),
        )
    }

    /** 内容相同（不看条目顺序）：顺序不同不算差异，免得两台设备为排序互相覆盖。 */
    fun sameContent(a: VaultPlaintext, b: VaultPlaintext): Boolean =
        a.vaultId == b.vaultId &&
            a.tombstones == b.tombstones &&
            a.items.sortedBy { it.id } == b.items.sortedBy { it.id }

    private fun pick(mine: VaultItem?, theirs: VaultItem?): VaultItem = when {
        mine == null -> theirs!!
        theirs == null -> mine
        mine.updatedAt > theirs.updatedAt -> mine
        else -> theirs
    }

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
            val aliases = item.aliases.filter { it.lowercase() !in taken }
            aliases.forEach { taken += it.lowercase() }
            fixed[item.id] = if (name == item.name && aliases == item.aliases) item else item.copy(name = name, aliases = aliases)
        }
        return items.map { fixed.getValue(it.id) } to renamed
    }

    private fun uniqueName(item: VaultItem, taken: Set<String>): String {
        val short = "${item.name} (冲突 ${item.id.take(6)})"
        return if (short.lowercase() !in taken) short else "${item.name} (冲突 ${item.id})"
    }
}
