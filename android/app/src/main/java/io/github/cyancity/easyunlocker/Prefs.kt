package io.github.cyancity.easyunlocker

import android.content.Context
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.VaultReplaceMarkers
import org.json.JSONObject

class Prefs(context: Context) {
    private val sp = context.getSharedPreferences("easy_unlocker", Context.MODE_PRIVATE)

    /** 当前网关（Pairing.id）；空 = 没配过任何网关。 */
    var activePairingId: String
        get() = sp.getString("active_pairing_id", "") ?: ""
        set(value) { sp.edit().putString("active_pairing_id", value).apply() }

    // 以下三个是「单网关时代」的字段：只用于一次性迁移进 pairings.json，迁移完就清空。
    var brokerUrl: String
        get() = sp.getString("broker_url", "") ?: ""
        set(value) { sp.edit().putString("broker_url", value.trim().trimEnd('/')).apply() }

    var deviceToken: String
        get() = sp.getString("device_token", "") ?: ""
        set(value) { sp.edit().putString("device_token", value).apply() }

    var deviceName: String
        get() = sp.getString("device_name", "android") ?: "android"
        set(value) { sp.edit().putString("device_name", value).apply() }

    fun clearLegacyPairing() {
        sp.edit().remove("broker_url").remove("device_token").remove("device_name").apply()
    }

    var haptics: Boolean
        get() = sp.getBoolean("haptics", true)
        set(value) { sp.edit().putBoolean("haptics", value).apply() }

    var sound: Boolean
        get() = sp.getBoolean("sound", true)
        set(value) { sp.edit().putBoolean("sound", value).apply() }

    var lastExportAt: String
        get() = sp.getString("last_export_at", "") ?: ""
        set(value) { sp.edit().putString("last_export_at", value).apply() }

    var lastImportAt: String
        get() = sp.getString("last_import_at", "") ?: ""
        set(value) { sp.edit().putString("last_import_at", value).apply() }

    /** 0 = 不自动关闭；默认 3 秒后关掉 App。 */
    var autoCloseSeconds: Int
        get() = sp.getInt("auto_close_seconds", 3)
        set(value) { sp.edit().putInt("auto_close_seconds", value.coerceIn(0, 60)).apply() }

    /** 切到后台多久后锁库；没存过值时走 AutoLockTimeout.DEFAULT（直到关闭 App）。 */
    var autoLock: AutoLockTimeout
        get() = AutoLockTimeout.fromKey(sp.getString("auto_lock", null))
        set(value) { sp.edit().putString("auto_lock", value.key).apply() }
}

/**
 * 换库待确认标记的持久化实现：同一份 easy_unlocker SharedPreferences 的
 * `vault_replace_markers` 键，JSON 对象按网关 key（Pairing.id + "|" + url）各存一条。
 * 老版本没有这个键时按空表处理；坏 JSON 也按空表处理，最坏只退回旧的上锁提示，不会误覆盖。
 */
class PrefsVaultReplaceMarkers(context: Context) : VaultReplaceMarkers {
    private val sp = context.getSharedPreferences("easy_unlocker", Context.MODE_PRIVATE)

    private data class Entry(val token: String, val prompted: Boolean)

    @Synchronized
    private fun load(): MutableMap<String, Entry> {
        val raw = sp.getString(KEY, null) ?: return mutableMapOf()
        return runCatching {
            val root = JSONObject(raw)
            val out = mutableMapOf<String, Entry>()
            root.keys().forEach { remoteKey ->
                val o = root.optJSONObject(remoteKey) ?: return@forEach
                val token = o.optString("token")
                if (token.isNotBlank()) out[remoteKey] = Entry(token, o.optBoolean("prompted", false))
            }
            out
        }.getOrElse { mutableMapOf() }
    }

    private fun save(entries: Map<String, Entry>) {
        val root = JSONObject()
        entries.forEach { (remoteKey, entry) ->
            root.put(remoteKey, JSONObject().put("token", entry.token).put("prompted", entry.prompted))
        }
        sp.edit().putString(KEY, root.toString()).apply()
    }

    @Synchronized
    override fun pendingToken(remoteKey: String): String? = load()[remoteKey]?.token

    @Synchronized
    override fun markPending(remoteKey: String, token: String) {
        val entries = load()
        val existing = entries[remoteKey]
        if (existing?.token == token) return
        entries[remoteKey] = Entry(token, prompted = false)
        save(entries)
    }

    @Synchronized
    override fun wasAutoPrompted(remoteKey: String, token: String): Boolean {
        val entry = load()[remoteKey] ?: return false
        return entry.token == token && entry.prompted
    }

    @Synchronized
    override fun markAutoPrompted(remoteKey: String, token: String) {
        val entries = load()
        val entry = entries[remoteKey] ?: return
        if (entry.token != token || entry.prompted) return
        entries[remoteKey] = entry.copy(prompted = true)
        save(entries)
    }

    @Synchronized
    override fun clearPending(remoteKey: String) {
        val entries = load()
        if (entries.remove(remoteKey) != null) save(entries)
    }

    @Synchronized
    override fun pendingKeys(): Set<String> = load().keys.toSet()

    private companion object {
        const val KEY = "vault_replace_markers"
    }
}
