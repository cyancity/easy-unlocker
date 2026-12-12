package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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

    @Test
    fun countsDownToThirty() {
        assertEquals(30, Totp.secondsLeft(0))
        assertEquals(1, Totp.secondsLeft(29_000))
    }
}
