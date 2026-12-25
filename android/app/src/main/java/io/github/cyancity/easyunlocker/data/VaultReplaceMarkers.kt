package io.github.cyancity.easyunlocker.data

/**
 * 「本机刚换过库，这台网关还没核对/确认覆盖」的标记，按网关各存一条。
 * AppViewModel 用 SharedPreferences 持久化；确认覆盖成功、合并成功、空网关上传成功
 * 或核对通过后按网关清除。同一换库令牌重复标记时保留「已自动弹过」状态。
 */
interface VaultReplaceMarkers {
    /** 这台网关待确认的换库令牌；null = 不需要确认覆盖。 */
    fun pendingToken(remoteKey: String): String?

    /** 记下这台网关待确认；令牌相同不改动已有状态。 */
    fun markPending(remoteKey: String, token: String)

    /** 这次换库的自动确认弹层是否已经为这台网关弹过。 */
    fun wasAutoPrompted(remoteKey: String, token: String): Boolean

    fun markAutoPrompted(remoteKey: String, token: String)

    /** 按网关清掉待确认标记。 */
    fun clearPending(remoteKey: String)

    /** 当前有标记的网关 key，供清理已删除或改址的网关。 */
    fun pendingKeys(): Set<String>
}

/** 内存实现：单测用，也可作为 VaultSyncer 的默认实现。 */
class MemoryVaultReplaceMarkers : VaultReplaceMarkers {
    private data class Entry(val token: String, val prompted: Boolean = false)
    private val entries = mutableMapOf<String, Entry>()

    @Synchronized
    override fun pendingToken(remoteKey: String): String? = entries[remoteKey]?.token

    @Synchronized
    override fun markPending(remoteKey: String, token: String) {
        val existing = entries[remoteKey]
        if (existing?.token == token) return
        entries[remoteKey] = Entry(token)
    }

    @Synchronized
    override fun wasAutoPrompted(remoteKey: String, token: String): Boolean {
        val entry = entries[remoteKey] ?: return false
        return entry.token == token && entry.prompted
    }

    @Synchronized
    override fun markAutoPrompted(remoteKey: String, token: String) {
        val entry = entries[remoteKey] ?: return
        if (entry.token == token) entries[remoteKey] = entry.copy(prompted = true)
    }

    @Synchronized
    override fun clearPending(remoteKey: String) {
        entries.remove(remoteKey)
    }

    @Synchronized
    override fun pendingKeys(): Set<String> = entries.keys.toSet()
}

/** 同一配对改地址/规范化后把待确认标记迁到新 key，保留「已自动弹过」状态。 */
fun VaultReplaceMarkers.migratePending(fromKey: String, toKey: String) {
    if (fromKey == toKey) return
    val token = pendingToken(fromKey) ?: return
    val prompted = wasAutoPrompted(fromKey, token)
    markPending(toKey, token)
    if (prompted) markAutoPrompted(toKey, token)
    clearPending(fromKey)
}
