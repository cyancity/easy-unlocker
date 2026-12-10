package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.VaultFile
import org.json.JSONArray
import org.json.JSONObject

/**
 * vault.eu1 外层（密文信封）与内层明文 JSON 的编解码。
 *
 * 明文字段 `updated_at`（每条）与 `deleted`（墓碑表）是同步合并用的；
 * 老写入方不认识它们会原样丢掉，读回来按 0 / 空表处理。
 * 本端不认识的顶层与条目字段存进 `extra`，编码时原样写回。
 */
internal object VaultCodec {
    fun parseFile(raw: String): VaultFile {
        val obj = JSONObject(raw)
        return VaultFile(
            v = obj.optInt("v", 1),
            kdf = obj.optString("kdf", "argon2id"),
            salt = obj.getString("salt"),
            nonce = obj.getString("nonce"),
            ciphertext = obj.getString("ciphertext"),
            ops = obj.optInt("ops", 3),
            memKiB = obj.optInt("memKiB", 64 * 1024),
        )
    }

    fun encodeFile(salt: String, nonce: String, ciphertext: String, ops: Int, memKiB: Int): String =
        JSONObject()
            .put("v", 1)
            .put("kdf", "argon2id")
            .put("salt", salt)
            .put("nonce", nonce)
            .put("ciphertext", ciphertext)
            .put("ops", ops)
            .put("memKiB", memKiB)
            .toString()

    fun encodePlain(vault: VaultPlaintext): String {
        val items = JSONArray()
        vault.items.forEach { item ->
            val aliases = JSONArray()
            item.aliases.forEach { aliases.put(it) }
            items.put(
                JSONObject().putExtra(item.extra)
                    .put("id", item.id)
                    .put("name", item.name)
                    .put("aliases", aliases)
                    .put("secret", item.secret)
                    .put("note", item.note)
                    .put("updated_at", item.updatedAt)
            )
        }
        val deleted = JSONObject()
        vault.tombstones.toSortedMap().forEach { (id, at) -> deleted.put(id, at) }
        return JSONObject().putExtra(vault.extra)
            .put("items", items)
            .put("vault_id", vault.vaultId)
            .put("deleted", deleted)
            .toString()
    }

    /**
     * strict = 远端来的库：items 必须是数组，每条 id、名称非空且不是保留名，否则抛错由调用方拒收。
     * 本地库保持宽松，免得一条历史脏数据把用户锁在库外。
     */
    fun decodePlain(raw: String, strict: Boolean = false): VaultPlaintext {
        val obj = JSONObject(raw)
        val arr = if (strict) {
            obj.opt("items") as? JSONArray ?: throw IllegalArgumentException("items 缺失或不是数组")
        } else {
            obj.optJSONArray("items") ?: JSONArray()
        }
        val items = buildList {
            for (i in 0 until arr.length()) {
                val it = arr.getJSONObject(i)
                val id = it.getString("id")
                val name = it.getString("name")
                if (strict) {
                    require(id.isNotBlank() && name.isNotBlank() && !ReservedItem.isReserved(name)) { "条目 id 或名称不合法" }
                }
                val aliases = it.optJSONArray("aliases") ?: JSONArray()
                add(
                    VaultItem(
                        id = id,
                        name = name,
                        aliases = buildList { for (j in 0 until aliases.length()) add(aliases.getString(j)) },
                        secret = it.getString("secret"),
                        note = if (it.isNull("note")) "" else it.optString("note", ""),
                        updatedAt = it.optLong("updated_at", 0L).coerceAtLeast(0L),
                        extra = extraOf(it, ITEM_KEYS),
                    )
                )
            }
        }
        val deleted = obj.optJSONObject("deleted")
        val tombstones = buildMap {
            deleted?.keys()?.forEach { id ->
                val at = deleted.optLong(id, 0L)
                if (id.isNotBlank() && at > 0) put(id, at)
            }
        }
        return VaultPlaintext(
            items = items,
            vaultId = if (obj.isNull("vault_id")) "" else obj.optString("vault_id", ""),
            tombstones = tombstones,
            extra = extraOf(obj, TOP_KEYS),
        )
    }

    private val ITEM_KEYS = setOf("id", "name", "aliases", "secret", "note", "updated_at")
    private val TOP_KEYS = setOf("items", "vault_id", "deleted")

    private fun extraOf(obj: JSONObject, known: Set<String>): Map<String, String> = buildMap {
        obj.keys().forEach { key -> if (key !in known) put(key, rawJson(obj.get(key))) }
    }

    private fun JSONObject.putExtra(extra: Map<String, String>): JSONObject {
        extra.toSortedMap().forEach { (key, raw) -> put(key, JSONArray("[$raw]").get(0)) }
        return this
    }

    /** 任意 JSON 值的原文：借单元素数组序列化再去掉方括号。 */
    private fun rawJson(value: Any): String {
        val wrapped = JSONArray().put(value).toString()
        return wrapped.substring(1, wrapped.length - 1)
    }
}
