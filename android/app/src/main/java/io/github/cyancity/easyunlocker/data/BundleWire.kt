package io.github.cyancity.easyunlocker.data

import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import java.security.SecureRandom

data class BundleApprovedItem(
    val env: String,
    val item: String,
    val field: String,
    val value: String,
    val leaseId: String = "",
)

data class BundleGrantInput(
    val env: String,
    val requestedItem: String,
    val requestedField: String,
    val vaultItem: VaultItem,
    val releasedField: String,
    val value: String,
)

data class ApprovedLeaseBundle(
    val items: List<BundleApprovedItem>,
    val grants: List<LeaseGrant>,
    val leaseTtl: Int,
    val payloadBytes: ByteArray,
)

/**
 * 批量密封载荷编解码与校验码计算，与 Go internal/protocol/bundle.go、lease.go 及 cli/join.go 逐字节对齐。
 */
object BundleWire {
    const val VERSION = 1
    const val KIND = "bundle"
    const val MAX_LEASE_TTL_SECONDS = 28800
    const val MAX_REVOCABLE_LEASE_TTL_SECONDS = 2592000
    const val MAX_ITEM_NAME_BYTES = 256
    const val MAX_VAULT_ITEM_ID_BYTES = 128
    private const val JOIN_SAS_DOMAIN = "eu-join/v2"
    private val secureRandom = SecureRandom()

    fun isRevocableMode(leaseMode: String?): Boolean =
        leaseMode?.trim()?.lowercase() == LeaseMode.REVOCABLE

    fun isValidLeaseId(id: String): Boolean =
        id.length == 32 && id.all { (it in '0'..'9') || (it in 'a'..'f') }

    /** 生成 128-bit 加密随机 32 位小写十六进制 lease_id。 */
    fun newLeaseId(random: SecureRandom = secureRandom): String {
        val bytes = ByteArray(16)
        random.nextBytes(bytes)
        val sb = StringBuilder(32)
        for (b in bytes) {
            val v = b.toInt() and 0xFF
            sb.append("0123456789abcdef"[v ushr 4])
            sb.append("0123456789abcdef"[v and 0x0F])
        }
        return sb.toString()
    }

    fun clampLeaseTtl(seconds: Int, leaseMode: String? = null): Int {
        val max = if (isRevocableMode(leaseMode)) MAX_REVOCABLE_LEASE_TTL_SECONDS else MAX_LEASE_TTL_SECONDS
        return seconds.coerceIn(0, max)
    }

    private val ALL_LEASE_CHOICES = listOf(
        0 to "仅这次",
        900 to "15 分钟",
        7200 to "2 小时",
        28800 to "8 小时",
    )

    private val REVOCABLE_LEASE_CHOICES = listOf(
        0 to "仅这次",
        7200 to "2 小时",
        28800 to "8 小时",
        MAX_REVOCABLE_LEASE_TTL_SECONDS to "30 天（仅不落盘）",
    )

    /**
     * 只能选 <= 请求方要的时长，避免手机端拉长租约。
     * 仅当 leaseMode == "revocable" 时放开至 30 天上限，否则保持 8 小时上限。
     */
    fun leaseOptionsFor(requestedTtl: Int, leaseMode: String? = null): List<Pair<Int, String>> {
        val clamped = clampLeaseTtl(requestedTtl, leaseMode)
        if (clamped <= 0) return emptyList()
        val palette = if (isRevocableMode(leaseMode)) REVOCABLE_LEASE_CHOICES else ALL_LEASE_CHOICES
        val base = palette.filter { it.first <= clamped }.toMutableList()
        if (base.none { it.first == clamped }) {
            base.add(clamped to formatLeaseDuration(clamped))
            base.sortBy { it.first }
        }
        return base
    }

    fun formatLeaseDuration(seconds: Int): String = when {
        seconds <= 0 -> "仅这次"
        seconds % 86400 == 0 -> "${seconds / 86400} 天"
        seconds % 3600 == 0 -> "${seconds / 3600} 小时"
        seconds % 60 == 0 -> "${seconds / 60} 分钟"
        else -> "${seconds} 秒"
    }

    private val ENV_NAME_RE = Regex("^[A-Za-z_][A-Za-z0-9_]{0,63}$")

    /** 单条带租约请求封装为 BundlePayload 时，保证 env 字段满足协议校验（^[A-Za-z_][A-Za-z0-9_]*$）。 */
    fun safeSingleEnvName(itemName: String): String =
        if (ENV_NAME_RE.matches(itemName)) itemName else "EASYGET_SECRET"

    /** 按 UTF-8 字节上限安全截断字符串，绝不在多字节字符或代理对中间切开。 */
    fun truncateUtf8Bytes(s: String, maxBytes: Int = MAX_ITEM_NAME_BYTES): String {
        if (maxBytes <= 0) return ""
        val bytes = s.toByteArray(Charsets.UTF_8)
        if (bytes.size <= maxBytes) return s
        val sb = StringBuilder()
        var used = 0
        var i = 0
        while (i < s.length) {
            val cp = s.codePointAt(i)
            val charCount = Character.charCount(cp)
            val cpBytes = when {
                cp <= 0x7F -> 1
                cp <= 0x7FF -> 2
                cp <= 0xFFFF -> 3
                else -> 4
            }
            if (used + cpBytes > maxBytes) break
            sb.appendCodePoint(cp)
            used += cpBytes
            i += charCount
        }
        return sb.toString()
    }

    fun encode(items: List<BundleApprovedItem>, leaseTtl: Int, leaseMode: String? = null): ByteArray {
        val seenLeaseIds = HashSet<String>()
        var hasLeaseId = false
        val arr = JSONArray()
        items.forEach { entry ->
            val obj = JSONObject()
                .put("env", entry.env)
                .put("item", truncateUtf8Bytes(entry.item))
                .put("value", entry.value)
            if (entry.field.isNotBlank()) obj.put("field", entry.field)
            if (entry.leaseId.isNotBlank()) {
                require(isValidLeaseId(entry.leaseId)) { "invalid lease_id" }
                require(seenLeaseIds.add(entry.leaseId)) { "duplicate lease_id" }
                obj.put("lease_id", entry.leaseId)
                hasLeaseId = true
            }
            arr.put(obj)
        }
        val effectiveMode = if (hasLeaseId) LeaseMode.REVOCABLE else leaseMode
        val clampedTtl = clampLeaseTtl(leaseTtl, effectiveMode)
        if (hasLeaseId) {
            require(clampedTtl > 0) { "lease_id requires positive lease_ttl" }
        }
        return JSONObject()
            .put("v", VERSION)
            .put("kind", KIND)
            .put("items", arr)
            .put("lease_ttl", clampedTtl)
            .toString()
            .toByteArray(Charsets.UTF_8)
    }

    /**
     * 统一构造 E2E 密封 BundlePayload 与发往 Broker 的 lease_grants，确保每条 lease_id 逐一对应。
     * 落盘/SSH/fill/非 revocable/ttl=0 一律不生成 lease_id，也不下发 lease_grants。
     */
    fun prepareLeaseBundle(
        req: PendingRequest,
        entries: List<BundleGrantInput>,
        approvedLeaseTtl: Int,
        idGenerator: () -> String = { newLeaseId() },
    ): ApprovedLeaseBundle {
        val safeTtl = ApprovalPolicy.resolveApprovedLeaseTtl(req, approvedLeaseTtl)
        val issueRevocable = ApprovalPolicy.isRevocableLease(req) && safeTtl > 0
        val approvedItems = ArrayList<BundleApprovedItem>(entries.size)
        val grants = ArrayList<LeaseGrant>(if (issueRevocable) entries.size else 0)
        for (entry in entries) {
            val leaseId = if (issueRevocable) idGenerator() else ""
            approvedItems.add(
                BundleApprovedItem(
                    env = entry.env,
                    item = entry.vaultItem.name,
                    field = entry.releasedField,
                    value = entry.value,
                    leaseId = leaseId,
                ),
            )
            if (issueRevocable) {
                grants.add(
                    LeaseGrant(
                        id = leaseId,
                        item = entry.requestedItem,
                        vaultItem = entry.vaultItem.name,
                        vaultItemId = entry.vaultItem.id,
                        field = entry.releasedField,
                        requestedField = entry.requestedField,
                        ttl = safeTtl,
                    ),
                )
            }
        }
        val payloadBytes = encode(
            items = approvedItems,
            leaseTtl = safeTtl,
            leaseMode = if (issueRevocable) LeaseMode.REVOCABLE else req.leaseMode,
        )
        return ApprovedLeaseBundle(
            items = approvedItems,
            grants = grants,
            leaseTtl = safeTtl,
            payloadBytes = payloadBytes,
        )
    }

    /** 前 6 位十进制(SHA-256("eu-join/v2" | session | pub | broker_nonce))，格式 "XXXX XX"。 */
    fun computeJoinSas(session: String, pub: String, brokerNonce: String): String {
        val md = MessageDigest.getInstance("SHA-256")
        md.update(JOIN_SAS_DOMAIN.toByteArray(Charsets.UTF_8))
        md.update('|'.code.toByte())
        md.update(session.trim().toByteArray(Charsets.UTF_8))
        md.update('|'.code.toByte())
        md.update(pub.trim().toByteArray(Charsets.UTF_8))
        md.update('|'.code.toByte())
        md.update(brokerNonce.trim().toByteArray(Charsets.UTF_8))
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

    /** 同一加入链接下出现相同校验码或相同设备名的待批申请时返回 true，提醒用户防范撞码/冒名。 */
    fun hasDuplicateJoinAlert(req: JoinRequest, all: List<JoinRequest>): Boolean {
        val mySas = req.sasCode()
        val myName = req.name.trim()
        return all.any { other ->
            other.id != req.id && (
                other.sasCode() == mySas ||
                    (myName.isNotBlank() && other.name.trim().equals(myName, ignoreCase = true))
                )
        }
    }
}
