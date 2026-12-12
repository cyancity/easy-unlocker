package io.github.cyancity.easyunlocker.data

import org.json.JSONArray
import org.json.JSONObject
import org.json.JSONTokener
import java.time.Instant
import java.time.LocalDate
import java.time.OffsetDateTime
import java.time.ZoneId
import java.time.temporal.ChronoUnit

/** 「谁在用它」：项目里的只读位置，不含值。 */
data class ItemUsage(val project: String, val path: String, val line: Int, val machine: String)

/** 两步验证恢复码：一次性，用过的不删只划线（桌面写 Extra["recovery_codes"]）。 */
data class RecoveryCode(val code: String, val used: Boolean)

/**
 * 桌面 v2 写进条目 extra 的元数据（键名照桌面 meta.go 的 buildItemMeta），只读解析。
 * 不改 VaultItem 结构：合并、回写都还走原来的 extra 原样保留。
 */
data class ItemMeta(
    val category: CredCategory,
    /** 桌面给了 category 就是 true；false = 按名字猜的。 */
    val categoryExplicit: Boolean,
    val title: String,
    val vendor: String,
    val varName: String,
    val purpose: String,
    val purposeShort: String,
    val purposeSource: String,
    val usages: List<ItemUsage>,
    val lastUsedAt: String,
    val lastUsedNote: String,
    val expiresAt: String,
    val scope: String,
    val site: String,
    val username: String,
    val host: String,
    val port: String,
    val database: String,
    val fingerprint: String,
    val keyType: String,
    val keyPath: String,
    /** 两步验证的恢复码；别的类别为空。 */
    val recoveryCodes: List<RecoveryCode>,
    /** 用户手改的排序首字母（A 到 Z 或 #）；null = 按读音自动算。 */
    val sortLetter: Char?,
) {
    /**
     * 列表第二行：purpose_short 优先，没有就取 purpose 第一句；都没有是空。
     * 换行和连续空白折成一个空格（和桌面 library.js 一样），单行显示不会在换行处被截掉。
     */
    val listPurpose: String get() = collapseSpace(purposeShort.ifBlank { firstSentence(purpose) })

    /** 解析好的过期日期；没写有效期或解析不了返回 null。 */
    fun expiryDate(): LocalDate? = parseDate(expiresAt)

    /** 离过期还有几天（负数 = 已过期）；没写有效期或解析不了返回 null。 */
    fun daysToExpiry(today: LocalDate = LocalDate.now()): Long? {
        val date = expiryDate() ?: return null
        return ChronoUnit.DAYS.between(today, date)
    }

    companion object {
        const val KEY_SORT_LETTER = "sort_letter"
        const val KEY_PURPOSE = "purpose"
        const val KEY_PURPOSE_SHORT = "purpose_short"
        const val KEY_PURPOSE_SOURCE = "purpose_source"

        fun of(item: VaultItem): ItemMeta {
            val x = item.extra
            val explicit = CredCategory.fromKey(str(x, "category"))
            return ItemMeta(
                category = explicit ?: CategoryRules.classify(item.name, item.aliases),
                categoryExplicit = explicit != null,
                title = str(x, "title"),
                vendor = str(x, "vendor"),
                varName = str(x, "var_name"),
                purpose = str(x, KEY_PURPOSE),
                purposeShort = str(x, KEY_PURPOSE_SHORT),
                purposeSource = str(x, KEY_PURPOSE_SOURCE),
                usages = usages(x["usages"]),
                lastUsedAt = str(x, "last_used_at"),
                lastUsedNote = str(x, "last_used_note"),
                expiresAt = str(x, "expires_at"),
                scope = str(x, "scope"),
                site = str(x, "site"),
                username = str(x, "username"),
                host = str(x, "host"),
                port = str(x, "port").ifBlank { num(x, "port") },
                database = str(x, "database"),
                fingerprint = str(x, "fingerprint"),
                keyType = str(x, "key_type"),
                keyPath = str(x, "key_path"),
                recoveryCodes = recoveryCodes(x),
                sortLetter = SortLetters.parseManual(str(x, KEY_SORT_LETTER)),
            )
        }

        /** 显示名：extra.title，没有就用 name。 */
        fun displayName(item: VaultItem): String = str(item.extra, "title").ifBlank { item.name }

        /**
         * 第一句：到第一个中文句号、问号、叹号、换行，或后面跟空格的英文句点为止（.env 这种不算断句）。
         * 开头的标点和空白先跳过，不然「。xxx」会切出空串；切出来还是空就退回整段。
         */
        fun firstSentence(text: String): String {
            val t = text.trim().trimStart { it in LEADING_PUNCT || it.isWhitespace() }
            if (t.isEmpty()) return ""
            val end = t.indices.firstOrNull { i ->
                val ch = t[i]
                ch == '。' || ch == '！' || ch == '？' || ch == '\n' ||
                    ((ch == '.' || ch == '!' || ch == '?') && (i == t.lastIndex || t[i + 1] == ' '))
            }
            return (if (end != null) t.substring(0, end) else t).trim().ifEmpty { t }
        }

        private const val LEADING_PUNCT = "。！？!?，,；;：:、"

        private val SPACE_RUN = Regex("\\s+")

        fun collapseSpace(text: String): String = text.replace(SPACE_RUN, " ").trim()

        /**
         * 写用途：purpose 全文、purpose_short 第一句、purpose_source = user。其他键原样。
         *
         * 清空时三个用途键作为一个逻辑字段组都写成空串（""），不删键：同步合并是 `旧 extra + 新 extra`，
         * 删掉的键或本地没见过的键都会被分叉副本的旧值补回来。空串在两端读出来都是「没写用途」。
         */
        fun withPurpose(extra: Map<String, String>, purpose: String): Map<String, String> {
            val text = purpose.trim()
            val out = extra.toMutableMap()
            if (text.isEmpty()) {
                for (k in listOf(KEY_PURPOSE, KEY_PURPOSE_SHORT, KEY_PURPOSE_SOURCE)) {
                    out[k] = EMPTY
                }
            } else {
                out[KEY_PURPOSE] = JSONObject.quote(text)
                out[KEY_PURPOSE_SHORT] = JSONObject.quote(firstSentence(text))
                out[KEY_PURPOSE_SOURCE] = JSONObject.quote("user")
            }
            return out
        }

        /**
         * 改排序首字母：null = 自动。原来有手改值就写成空串（parseManual 读成 null），
         * 不删键，理由同 [withPurpose]。其他键原样。
         */
        fun withSortLetter(extra: Map<String, String>, letter: Char?): Map<String, String> {
            val out = extra.toMutableMap()
            if (letter != null) {
                out[KEY_SORT_LETTER] = JSONObject.quote(letter.toString())
            } else if (KEY_SORT_LETTER in out) {
                out[KEY_SORT_LETTER] = EMPTY
            }
            return out
        }

        private val EMPTY: String = JSONObject.quote("")

        private fun value(raw: String?): Any? = raw?.let { runCatching { JSONTokener(it).nextValue() }.getOrNull() }

        private fun str(extra: Map<String, String>, key: String): String = (value(extra[key]) as? String)?.trim().orEmpty()

        private fun num(extra: Map<String, String>, key: String): String = (value(extra[key]) as? Number)?.toString().orEmpty()

        private fun usages(raw: String?): List<ItemUsage> {
            val arr = value(raw) as? JSONArray ?: return emptyList()
            return (0 until arr.length()).mapNotNull { i ->
                val o = arr.optJSONObject(i) ?: return@mapNotNull null
                ItemUsage(o.optString("project"), o.optString("path"), o.optInt("line"), o.optString("machine"))
            }
        }

        /** 和桌面版 ExtractRecoveryCodes 一致：先 recovery_codes，空或格式不对再回退 recovery；支持对象数组、字符串数组和换行文本。 */
        private fun recoveryCodes(extra: Map<String, String>): List<RecoveryCode> {
            for (key in listOf("recovery_codes", "recovery")) {
                val raw = extra[key] ?: continue
                val parsed = value(raw)
                when (parsed) {
                    is JSONArray -> {
                        val out = (0 until parsed.length()).mapNotNull { i ->
                            when (val v = parsed.opt(i)) {
                                is JSONObject -> v.optString("code").trim().takeIf { it.isNotEmpty() }?.let { RecoveryCode(it, v.optBoolean("used")) }
                                is String -> v.trim().takeIf { it.isNotEmpty() }?.let { RecoveryCode(it, false) }
                                else -> null
                            }
                        }
                        if (out.isNotEmpty()) return out
                    }
                    is String -> {
                        // 只认 JSON 字符串（带引号）；裸文本可能是坏数据，别把一个单词当恢复码。
                        if (raw.trim().startsWith("\"")) {
                            val out = parseRecoveryLines(parsed)
                            if (out.isNotEmpty()) return out
                        }
                    }
                    else -> {}
                }
            }
            return emptyList()
        }

        /** 一行一个，空的跳过；行尾的（已用）/(used)/[used] 去掉并划成已用（同桌面 ParseRecoveryLines）。 */
        private fun parseRecoveryLines(text: String): List<RecoveryCode> {
            val suffixes = listOf("（已用）", "(used)", "[used]")
            return text.lines().mapNotNull { line ->
                var code = line.trim()
                if (code.isEmpty()) return@mapNotNull null
                var used = false
                for (suffix in suffixes) {
                    if (code.endsWith(suffix, ignoreCase = true)) {
                        code = code.dropLast(suffix.length).trim()
                        used = true
                        break
                    }
                }
                code.takeIf { it.isNotEmpty() }?.let { RecoveryCode(it, used) }
            }
        }

        private fun parseDate(s: String): LocalDate? {
            if (s.isBlank()) return null
            return runCatching { LocalDate.parse(s.take(10)) }.getOrNull()
                ?: runCatching { OffsetDateTime.parse(s).toLocalDate() }.getOrNull()
                ?: runCatching { Instant.parse(s).atZone(ZoneId.systemDefault()).toLocalDate() }.getOrNull()
        }
    }
}

/** 桌面 cats.js 的 CLASSIFY_RULES 原样移植：没有 category 时按名字和别名猜，先中先得，都不中算账号密码。 */
object CategoryRules {
    private val RULES = listOf(
        CredCategory.KEY to Regex("""(^|[^a-z])(ssh|id_(rsa|ed25519|ecdsa|dsa))|\.(pem|p8|p12|pfx|key)$|private[_-]?key|signing[_-]?key|cert|证书|私钥|公钥""", RegexOption.IGNORE_CASE),
        CredCategory.TOTP to Regex("""totp|otp[_-]?seed|2fa|mfa|recovery|backup[_-]?codes?|恢复码|两步验证|验证码""", RegexOption.IGNORE_CASE),
        CredCategory.DB to Regex("""database|postgres|mysql|maria|redis|mongo|sqlite|clickhouse|supabase|(^|_)db(_|$)|dsn|r2_|s3_|bucket|storage|conn(ection)?[_-]?str""", RegexOption.IGNORE_CASE),
        CredCategory.TOKEN to Regex("""token|secret|webhook|bearer|jwt|session|hmac|bot|pat$|access[_-]?key""", RegexOption.IGNORE_CASE),
        CredCategory.API to Regex("""api[_-]?key|apikey|(^|_)key$|^sk-|接口""", RegexOption.IGNORE_CASE),
    )

    fun classify(name: String, aliases: List<String> = emptyList()): CredCategory {
        val text = (listOf(name) + aliases).joinToString(" ")
        return RULES.firstOrNull { (_, re) -> re.containsMatchIn(text) }?.first ?: CredCategory.LOGIN
    }
}
