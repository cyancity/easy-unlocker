package io.github.cyancity.easyunlocker.data

import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

/**
 * 两步验证（RFC 6238）。只认标准 Base32 种子和 otpauth URI；算法只支持 SHA1/SHA256/SHA512。
 * 只在内存里算，种子不写到任何地方；解不出来就返回 null，界面退回普通遮罩行。
 */
object Totp {
    const val PERIOD_SECONDS = 30
    const val DIGITS = 6

    private val ALGORITHMS = setOf("SHA1", "SHA256", "SHA512")

    /** 解好的种子和参数；[secret] 不是合法种子时返回 null。 */
    data class Config(
        val key: ByteArray,
        val algorithm: String = "SHA1",
        val digits: Int = DIGITS,
        val period: Int = PERIOD_SECONDS,
    )

    /** 当前验证码；解不出种子返回 null。 */
    fun code(secret: String, atMillis: Long = System.currentTimeMillis(), requireDigit: Boolean = true): String? =
        parse(secret, requireDigit)?.let { code(it, atMillis) }

    fun code(config: Config, atMillis: Long = System.currentTimeMillis()): String? {
        val counter = atMillis / 1000 / config.period
        return runCatching { hotp(config.key, counter, config.digits, config.algorithm) }.getOrNull()
    }

    /** 这个验证码还剩几秒（1 到周期），不显示 0；解不出种子返回 0。 */
    fun secondsLeft(secret: String, atMillis: Long = System.currentTimeMillis()): Int =
        parse(secret)?.let { secondsLeft(it, atMillis) } ?: 0

    fun secondsLeft(config: Config, atMillis: Long = System.currentTimeMillis()): Int {
        val elapsed = (atMillis / 1000) % config.period
        return (config.period - elapsed).toInt().coerceIn(1, config.period)
    }

    fun looksLikeSeed(secret: String, requireDigit: Boolean = true): Boolean = parse(secret, requireDigit) != null

    /**
     * 解析种子：
     * - `otpauth://totp/...?secret=...&algorithm=SHA256&digits=8&period=60`，参数名大小写不敏感；
     *   算法不支持（比如 MD5）返回 null，不猜一个码出来。
     * - 裸 Base32：至少 16 位；[requireDigit] 时还要求至少一个 2–7 数字。
     *   条目类别是显式写的 totp 就不要求数字（真种子约 3.6% 是全字母）；按名字猜出来的类别才用数字挡纯字母密码。
     */
    fun parse(secret: String, requireDigit: Boolean = true): Config? {
        val text = secret.trim()
        if (text.isEmpty()) return null
        if (text.startsWith("otpauth://", ignoreCase = true)) {
            val query = text.substringAfter('?', "")
            if (query.isEmpty()) return null
            val params = query.split('&').mapNotNull { part ->
                val i = part.indexOf('=')
                if (i <= 0) null else part.substring(0, i).lowercase() to decodeComponent(part.substring(i + 1))
            }.toMap()
            val raw = params["secret"] ?: return null
            val algorithm = (params["algorithm"] ?: "SHA1").uppercase()
            if (algorithm !in ALGORITHMS) return null
            val digits = params["digits"]?.toIntOrNull() ?: DIGITS
            if (digits !in 6..8) return null
            val period = params["period"]?.toIntOrNull() ?: PERIOD_SECONDS
            if (period !in 1..3600) return null
            val key = decodeSeed(raw) ?: return null
            return Config(key, algorithm, digits, period)
        }
        val key = decodeSeed(text, minLength = 16, requireDigit = requireDigit) ?: return null
        return Config(key)
    }

    internal fun hotp(key: ByteArray, counter: Long, digits: Int, algorithm: String = "SHA1"): String {
        val data = ByteArray(8)
        var c = counter
        for (i in 7 downTo 0) {
            data[i] = (c and 0xff).toByte()
            c = c ushr 8
        }
        val mac = Mac.getInstance("Hmac$algorithm")
        mac.init(SecretKeySpec(key, "Hmac$algorithm"))
        val hash = mac.doFinal(data)
        val off = hash[hash.size - 1].toInt() and 0x0f
        val bin = ((hash[off].toInt() and 0x7f) shl 24) or
            ((hash[off + 1].toInt() and 0xff) shl 16) or
            ((hash[off + 2].toInt() and 0xff) shl 8) or
            (hash[off + 3].toInt() and 0xff)
        val divisor = (0 until digits).fold(1L) { acc, _ -> acc * 10 }
        return (bin % divisor).toString().padStart(digits, '0')
    }

    /**
     * Base32 解码（RFC 4648，无填充也行）；非法字符返回 null。
     * [minLength] / [requireDigit] 用来避免把普通字母密码当种子。
     */
    internal fun decodeSeed(secret: String, minLength: Int = 0, requireDigit: Boolean = false): ByteArray? {
        val clean = secret
            .filterNot { it.isWhitespace() || it == '-' }
            .trimEnd('=')
            .uppercase()
        if (clean.isEmpty()) return null
        if (clean.length < minLength) return null
        if (requireDigit && clean.none { it in '2'..'7' }) return null
        var buffer = 0
        var bits = 0
        val out = ArrayList<Byte>(clean.length * 5 / 8 + 1)
        for (ch in clean) {
            val v = when (ch) {
                in 'A'..'Z' -> ch - 'A'
                in '2'..'7' -> ch - '2' + 26
                else -> return null
            }
            buffer = (buffer shl 5) or v
            bits += 5
            if (bits >= 8) {
                bits -= 8
                out.add(((buffer shr bits) and 0xff).toByte())
            }
        }
        return out.toByteArray()
    }

    private fun decodeComponent(value: String): String =
        runCatching { java.net.URLDecoder.decode(value, "UTF-8") }.getOrDefault(value)
}
