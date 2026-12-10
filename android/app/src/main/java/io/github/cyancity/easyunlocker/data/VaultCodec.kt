package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.VaultFile
import org.json.JSONArray
import org.json.JSONObject

/**
 * vault.eu1 外层（密文信封）与内层明文 JSON 的编解码。
 *
 * 明文字段 `updated_at`（每条）与 `deleted`（墓碑表）是同步合并用的；
 * 老写入方不认识它们会原样丢掉，读回来按 0 / 空表处理。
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
                JSONObject()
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
        return JSONObject()
            .put("items", items)
            .put("vault_id", vault.vaultId)
            .put("deleted", deleted)
            .toString()
    }

    fun decodePlain(raw: String): VaultPlaintext {
        val obj = JSONObject(raw)
        val arr = obj.optJSONArray("items") ?: JSONArray()
        val items = buildList {
            for (i in 0 until arr.length()) {
                val it = arr.getJSONObject(i)
                val aliases = it.optJSONArray("aliases") ?: JSONArray()
                add(
                    VaultItem(
                        id = it.getString("id"),
                        name = it.getString("name"),
                        aliases = buildList { for (j in 0 until aliases.length()) add(aliases.getString(j)) },
                        secret = it.getString("secret"),
                        note = if (it.isNull("note")) "" else it.optString("note", ""),
                        updatedAt = it.optLong("updated_at", 0L).coerceAtLeast(0L),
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
        return VaultPlaintext(items, vaultId = obj.optString("vault_id", ""), tombstones = tombstones)
    }
}
