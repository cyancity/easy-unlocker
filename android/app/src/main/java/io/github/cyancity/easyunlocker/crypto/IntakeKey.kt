package io.github.cyancity.easyunlocker.crypto

import android.util.Base64
import org.bouncycastle.crypto.digests.SHA256Digest
import org.bouncycastle.crypto.generators.HKDFBytesGenerator
import org.bouncycastle.crypto.params.HKDFParameters
import org.bouncycastle.math.ec.rfc7748.X25519
import java.security.MessageDigest

/** Tenant-scoped write-intake X25519 key derived deterministically from vault_key + vault_id. */
object IntakeKey {
    private val SALT = "easy-unlocker/v1/intake-x25519/".toByteArray(Charsets.UTF_8)
    private val FP_INFO = "easy-unlocker/v1/intake-fingerprint/".toByteArray(Charsets.UTF_8)

    // RFC 7748 Curve25519 low-order points (masked to 255 bits), same wire defense as Go.
    private val LOW_ORDER_HEX = listOf(
        "0000000000000000000000000000000000000000000000000000000000000000",
        "0100000000000000000000000000000000000000000000000000000000000000",
        "e0eb7a7c3b41b8ae1656e3faf19fc46ada098deb9c32b1fd866205165f49b800",
        "5f9c95bca3508c24b1d0b1559c83ef5b04445cc4581c8e86d8224eddd09f1157",
        "ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
        "edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
        "eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
    )

    data class Pair(val privateKey: ByteArray, val publicKey: ByteArray) {
        fun publicBase64(): String = b64url(publicKey)
        fun clear() {
            privateKey.fill(0)
            publicKey.fill(0)
        }
    }

    fun derive(vaultKey: ByteArray, vaultIdRaw: String): Pair {
        require(vaultKey.size == 32) { "vault key must be 32 bytes" }
        val vaultId = vaultIdRaw.trim()
        require(vaultId.isNotEmpty() && vaultId.toByteArray(Charsets.UTF_8).size <= 128 && wellFormedUnicode(vaultId)) { "vault_id is invalid" }
        require(vaultId.none { Character.isISOControl(it) || Character.getType(it.code) == Character.FORMAT.toInt() }) { "vault_id is invalid" }
        val gen = HKDFBytesGenerator(SHA256Digest())
        gen.init(HKDFParameters(vaultKey, SALT, vaultId.toByteArray(Charsets.UTF_8)))
        val priv = ByteArray(32)
        gen.generateBytes(priv, 0, priv.size)
        val pub = ByteArray(32)
        X25519.generatePublicKey(priv, 0, pub, 0)
        return Pair(priv, pub)
    }

    fun b64url(raw: ByteArray): String = Base64.encodeToString(raw, Base64.NO_WRAP or Base64.URL_SAFE or Base64.NO_PADDING)

    fun decodePublic(encoded: String): ByteArray {
        require(encoded.isNotBlank() && encoded.trim() == encoded) { "intake_pub must be canonical base64url" }
        val raw = try {
            Base64.decode(encoded, Base64.NO_WRAP or Base64.URL_SAFE or Base64.NO_PADDING)
        } catch (e: IllegalArgumentException) {
            throw IllegalArgumentException("intake_pub must be canonical base64url")
        }
        require(raw.size == 32 && b64url(raw) == encoded) { "intake_pub must be canonical base64url" }
        require(!isLowOrder(raw)) { "intake_pub must be a non-low-order X25519 public key" }
        return raw
    }

    /** Six-digit human fingerprint: SHA-256(domain || raw public key), first 32-bit big-endian modulo one million. */
    fun fingerprint(encoded: String): String {
        val raw = decodePublic(encoded)
        val digest = MessageDigest.getInstance("SHA-256")
        digest.update(FP_INFO)
        val sum = digest.digest(raw)
        val n = ((sum[0].toLong() and 0xff) shl 24) or
            ((sum[1].toLong() and 0xff) shl 16) or
            ((sum[2].toLong() and 0xff) shl 8) or
            (sum[3].toLong() and 0xff)
        val mod = n % 1_000_000L
        return "%03d %03d".format(mod / 1000, mod % 1000)
    }

    private fun isLowOrder(raw: ByteArray): Boolean {
        if (raw.size != 32) return false
        val masked = raw.copyOf()
        masked[31] = (masked[31].toInt() and 0x7f).toByte()
        return LOW_ORDER_HEX.any { masked.contentEquals(hexToBytes(it)) }
    }

    private fun hexToBytes(hex: String): ByteArray = ByteArray(hex.length / 2) { i ->
        hex.substring(i * 2, i * 2 + 2).toInt(16).toByte()
    }

    private fun wellFormedUnicode(value: String): Boolean {
        var i = 0
        while (i < value.length) {
            val ch = value[i]
            if (Character.isHighSurrogate(ch)) {
                if (i + 1 >= value.length || !Character.isLowSurrogate(value[i + 1])) return false
                i += 2
            } else if (Character.isLowSurrogate(ch)) {
                return false
            } else {
                i++
            }
        }
        return true
    }
}
