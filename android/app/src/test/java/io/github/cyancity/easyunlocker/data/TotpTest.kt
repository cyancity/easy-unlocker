package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** RFC 6238 附录 B 的 SHA1 测试向量（8 位），截到 6 位就是 App 用的验证码。 */
class TotpTest {
    private val seed = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

    @Test
    fun matchesRfc6238Vectors() {
        val key = Totp.decodeSeed(seed)!!
        assertEquals("287082", Totp.hotp(key, 59L / 30, 6))
        assertEquals("081804", Totp.hotp(key, 1111111109L / 30, 6))
        assertEquals("050471", Totp.hotp(key, 1111111111L / 30, 6))
        assertEquals("005924", Totp.hotp(key, 1234567890L / 30, 6))
        assertEquals("279037", Totp.hotp(key, 2000000000L / 30, 6))
    }

    @Test
    fun readsSeedWithSpacesDashAndLowercase() {
        assertTrue(Totp.looksLikeSeed("gezd gnbv-gy3t qojq gezd gnbv gy3t qojq"))
        assertEquals("287082", Totp.code(seed.lowercase(), 59_000L))
    }

    @Test
    fun rejectsNonBase32Seed() {
        assertFalse(Totp.looksLikeSeed("not a seed!"))
        assertNull(Totp.code("not a seed!"))
    }

    /** 纯字母密码即使字母全在 Base32 表里，也不能被当成种子算出假码。 */
    @Test
    fun rejectsAlphabeticPasswordThatHappensToBeBase32() {
        assertFalse(Totp.looksLikeSeed("PASSWORD"))
        assertFalse(Totp.looksLikeSeed("abcdefghijklmnop"))
        assertNull(Totp.code("abcdefghijklmnop"))
    }

    @Test
    fun readsOtpauthParametersCaseInsensitively() {
        val uri = "otpauth://totp/Test?Secret=$seed&Algorithm=sha256&DIGITS=8&Period=60"
        val config = Totp.parse(uri)!!
        assertEquals("SHA256", config.algorithm)
        assertEquals(8, config.digits)
        assertEquals(60, config.period)
        assertEquals(60, Totp.secondsLeft(config, 0))
    }

    @Test
    fun respectsDigitsAndPeriod() {
        val config = Totp.parse("otpauth://totp/Test?secret=$seed&digits=8&period=60")!!
        // 60 秒周期下 T=59 还落在第 0 个窗口（八位码 84755224）；30 秒才到第 1 个窗口。
        assertEquals("84755224", Totp.code(config, 59_000L))
        assertEquals("84755224", Totp.code(config, 60_000L - 1))
        assertEquals("287082", Totp.code(seed, 59_000L))
    }

    @Test
    fun supportsSha256AndSha512Vectors() {
        val sha256 = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZA"
        val sha512 = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQGEZDGNA"
        val c256 = Totp.parse("otpauth://totp/T?secret=$sha256&algorithm=SHA256&digits=8")!!
        val c512 = Totp.parse("otpauth://totp/T?secret=$sha512&algorithm=SHA512&digits=8")!!
        assertEquals("46119246", Totp.code(c256, 59_000L))
        assertEquals("90693936", Totp.code(c512, 59_000L))
    }

    /** 不认识的算法不猜，直接从界面退回遮罩行。 */
    /** 显式 totp 条目不要求出现 2–7 数字；按名字猜出来的类别仍要求，挡纯字母密码。 */
    @Test
    fun digitRuleOnlyAppliesToGuessedCategory() {
        val allLetters = "ABCDEFGHIJKLMNOP"
        assertNotNull(Totp.parse(allLetters, requireDigit = false))
        assertNull(Totp.parse(allLetters, requireDigit = true))
        assertNotNull(Totp.code(allLetters, 59_000L, requireDigit = false))
    }

    @Test
    fun rejectsUnsupportedAlgorithm() {
        assertNull(Totp.parse("otpauth://totp/T?secret=$seed&algorithm=MD5&digits=6"))
        assertFalse(Totp.looksLikeSeed("otpauth://totp/T?secret=$seed&algorithm=MD5"))
    }

    @Test
    fun countsDownToThirty() {
        assertEquals(30, Totp.secondsLeft(seed, 0))
        assertEquals(1, Totp.secondsLeft(seed, 29_000))
    }
}
