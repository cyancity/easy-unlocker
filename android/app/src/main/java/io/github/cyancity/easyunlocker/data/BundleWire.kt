package io.github.cyancity.easyunlocker.data

import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest

data class BundleApprovedItem(
    val env: String,
    val item: String,
    val field: String,
    val value: String,
)

/**
 * 批量密封载荷编解码与校验码计算，与 Go internal/protocol/bundle.go 及 cli/join.go 逐字节对齐。
 */
object BundleWire {
    const val VERSION = 1
    const val KIND = "bundle"
    private const val JOIN_SAS_DOMAIN = "eu-join/v1"

    private val ALL_LEASE_CHOICES = listOf(
        0 to "仅这次",
        900 to "15 分钟",
        7200 to "2 小时",
        28800 to "8 小时",
    )

    /** 只能选 <= 请求方要的时长，避免手机端拉长租约。 */
    fun leaseOptionsFor(requestedTtl: Int): List<Pair<Int, String>> {
        if (requestedTtl <= 0) return emptyList()
        val base = ALL_LEASE_CHOICES.filter { it.first <= requestedTtl }.toMutableList()
        if (base.none { it.first == requestedTtl }) {
            base.add(requestedTtl to formatLeaseDuration(requestedTtl))
            base.sortBy { it.first }
        }
        return base
    }

    fun formatLeaseDuration(seconds: Int): String = when {
        seconds <= 0 -> "仅这次"
        seconds % 3600 == 0 -> "${seconds / 3600} 小时"
        seconds % 60 == 0 -> "${seconds / 60} 分钟"
        else -> "${seconds} 秒"
    }

    private val ENV_NAME_RE = Regex("^[A-Za-z_][A-Za-z0-9_]{0,63}$")

    /** 单条带租约请求封装为 BundlePayload 时，保证 env 字段满足协议校验（^[A-Za-z_][A-Za-z0-9_]*$）。 */
    fun safeSingleEnvName(itemName: String): String =
        if (ENV_NAME_RE.matches(itemName)) itemName else "EASYGET_SECRET"

    fun encode(items: List<BundleApprovedItem>, leaseTtl: Int): ByteArray {
        val arr = JSONArray()
        items.forEach { entry ->
            val obj = JSONObject()
                .put("env", entry.env)
                .put("item", entry.item)
                .put("value", entry.value)
            if (entry.field.isNotBlank()) obj.put("field", entry.field)
            arr.put(obj)
        }
        return JSONObject()
            .put("v", VERSION)
            .put("kind", KIND)
            .put("items", arr)
            .put("lease_ttl", leaseTtl.coerceAtLeast(0))
            .toString()
            .toByteArray(Charsets.UTF_8)
    }

    /** 前 6 位十进制(SHA-256("eu-join/v1" | session | pub))，格式 "XXXX XX"。 */
    fun computeJoinSas(session: String, pub: String): String {
        val md = MessageDigest.getInstance("SHA-256")
        md.update(JOIN_SAS_DOMAIN.toByteArray(Charsets.UTF_8))
        md.update('|'.code.toByte())
        md.update(session.trim().toByteArray(Charsets.UTF_8))
        md.update('|'.code.toByte())
        md.update(pub.trim().toByteArray(Charsets.UTF_8))
        val sum = md.digest()
        val u32 = ((sum[0].toLong() and 0xFF) shl 24) or
            ((sum[1].toLong() and 0xFF) shl 16) or
            ((sum[2].toLong() and 0xFF) shl 8) or
            (sum[3].toLong() and 0xFF)
        val code = (u32 % 1_000_000L).toInt()
        val hi = (code / 100).toString().padStart(4, '0')
        val lo = (code % 100).toString().padStart(2, '0')
        return "$hi $lo"
    }
}
