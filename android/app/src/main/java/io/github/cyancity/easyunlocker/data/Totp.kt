package io.github.cyancity.easyunlocker.data

import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

/**
 * 两步验证的当前验证码（RFC 6238，SHA1 / 6 位 / 30 秒）。
 * 只在内存里算，不把种子写到任何地方；种子不是标准 Base32 时返回 null，界面就只出说明。
 */
object Totp {
    const val PERIOD_SECONDS = 30
    const val DIGITS = 6

    /** 当前的 6 位验证码；种子解不开返回 null。 */
    fun code(secret: String, atMillis: Long = System.currentTimeMillis()): String? {
        val key = decodeSeed(secret) ?: return null
        if (key.isEmpty()) return null
        return runCatching { hotp(key, atMillis / 1000 / PERIOD_SECONDS, DIGITS) }.getOrNull()
    }

    /** 这个验证码还剩几秒（1 到 30），不显示 0。 */
    fun secondsLeft(atMillis: Long = System.currentTimeMillis()): Int {
        val elapsed = (atMillis / 1000) % PERIOD_SECONDS
        return (PERIOD_SECONDS - elapsed).toInt().coerceIn(1, PERIOD_SECONDS)
    }

    /** 看起来像 Base32 种子（允许空格、短横线、小写、末尾 =）。 */
    fun looksLikeSeed(secret: String): Boolean = decodeSeed(secret)?.isNotEmpty() == true

    internal fun hotp(key: ByteArray, counter: Long, digits: Int): String {
        val data = ByteArray(8)
        var c = counter
        for (i in 7 downTo 0) {
            data[i] = (c and 0xff).toByte()
            c = c ushr 8
        }
        val mac = Mac.getInstance("HmacSHA1")
        mac.init(SecretKeySpec(key, "HmacSHA1"))
        val hash = mac.doFinal(data)
        val off = hash[hash.size - 1].toInt() and 0x0f
        val bin = ((hash[off].toInt() and 0x7f) shl 24) or
            ((hash[off + 1].toInt() and 0xff) shl 16) or
            ((hash[off + 2].toInt() and 0xff) shl 8) or
            (hash[off + 3].toInt() and 0xff)
        val divisor = (0 until digits).fold(1L) { acc, _ -> acc * 10 }
        return (bin % divisor).toString().padStart(digits, '0')
    }

    /** Base32 解码（RFC 4648，无填充也行）；非法字符返回 null。 */
    internal fun decodeSeed(secret: String): ByteArray? {
        val clean = secret
            .trim()
            .removePrefix("otpauth://totp/")
            .substringAfter("secret=", secret)
            .substringBefore('&')
            .filterNot { it.isWhitespace() || it == '-' }
            .trimEnd('=')
            .uppercase()
        if (clean.isEmpty()) return null
        val out = ArrayList<Byte>(clean.length * 5 / 8 + 1)
        var buffer = 0
        var bits = 0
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
}
