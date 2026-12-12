package io.github.cyancity.easyunlocker.crypto

import android.util.Base64
import org.bouncycastle.crypto.digests.SHA256Digest
import org.bouncycastle.crypto.engines.AESEngine
import org.bouncycastle.crypto.generators.HKDFBytesGenerator
import org.bouncycastle.crypto.modes.GCMBlockCipher
import org.bouncycastle.crypto.params.AEADParameters
import org.bouncycastle.crypto.params.HKDFParameters
import org.bouncycastle.crypto.params.KeyParameter
import org.bouncycastle.math.ec.rfc7748.X25519
import java.security.SecureRandom

object BoxPayload {
    private const val VERSION = "v2"
    private const val PUB = 32
    private const val NONCE = 12

    fun seal(recipientPubB64: String, requestId: String, plaintext: ByteArray): String {
        require(requestId.isNotBlank()) { "missing payload binding" }
        val recipient = b64(recipientPubB64)
        require(recipient.size == PUB) { "invalid seal public key" }
        val binding = requestId.toByteArray(Charsets.UTF_8)
        val senderSk = ByteArray(PUB)
        val senderPk = ByteArray(PUB)
        val shared = ByteArray(PUB)
        var key: ByteArray? = null
        try {
            SecureRandom().nextBytes(senderSk)
            X25519.generatePublicKey(senderSk, 0, senderPk, 0)
            require(X25519.calculateAgreement(senderSk, 0, recipient, 0, shared, 0)) { "invalid seal public key" }
            val boxKey = hkdf(shared, requestId)
            key = boxKey
            val nonce = ByteArray(NONCE).also { SecureRandom().nextBytes(it) }
            val cipher = GCMBlockCipher.newInstance(AESEngine.newInstance())
            cipher.init(true, AEADParameters(KeyParameter(boxKey), 128, nonce, binding))
            val out = ByteArray(cipher.getOutputSize(plaintext.size))
            val n = cipher.processBytes(plaintext, 0, plaintext.size, out, 0)
            cipher.doFinal(out, n)
            val raw = ByteArray(PUB + NONCE + out.size)
            System.arraycopy(senderPk, 0, raw, 0, PUB)
            System.arraycopy(nonce, 0, raw, PUB, NONCE)
            System.arraycopy(out, 0, raw, PUB + NONCE, out.size)
            return VERSION + "." + Base64.encodeToString(raw, Base64.NO_WRAP or Base64.URL_SAFE or Base64.NO_PADDING)
        } finally {
            senderSk.fill(0)
            shared.fill(0)
            key?.fill(0)
            binding.fill(0)
        }
    }


    /** Wire-format and contributory check for a recipient X25519 public key. */
    fun isValidPublicKey(encoded: String): Boolean {
        val raw = try {
            b64(encoded)
        } catch (e: Exception) {
            return false
        }
        if (raw.size != PUB) return false
        // X25519 clamps this scalar internally; the agreement result is false for low-order keys.
        val scalar = ByteArray(PUB).also { it[0] = 1 }
        val shared = ByteArray(PUB)
        return X25519.calculateAgreement(scalar, 0, raw, 0, shared, 0)
    }

    /**
     * Opens a v2 envelope with the recipient X25519 private key. [requestId] is
     * both the HKDF info and the AES-GCM AAD, so a ciphertext replayed under a
     * different request binding fails authentication. The caller owns and clears
     * the returned plaintext.
     */
    fun open(recipientSk: ByteArray, requestId: String, envelope: String): ByteArray {
        require(recipientSk.size == PUB) { "invalid box private key" }
        require(requestId.isNotBlank()) { "missing payload binding" }
        val version = envelope.substringBefore('.', missingDelimiterValue = "")
        require(version == VERSION) { "invalid box envelope" }
        val encoded = envelope.substringAfter('.', missingDelimiterValue = "")
        require(encoded.isNotEmpty()) { "invalid box envelope" }
        val raw = try {
            Base64.decode(encoded, Base64.NO_WRAP or Base64.URL_SAFE or Base64.NO_PADDING)
        } catch (e: IllegalArgumentException) {
            throw IllegalArgumentException("invalid box encoding")
        }
        require(raw.size >= PUB + NONCE + 16) { "invalid box encoding" }
        val senderPk = raw.copyOfRange(0, PUB)
        val nonce = raw.copyOfRange(PUB, PUB + NONCE)
        val ciphertext = raw.copyOfRange(PUB + NONCE, raw.size)
        val shared = ByteArray(PUB)
        val binding = requestId.toByteArray(Charsets.UTF_8)
        var key: ByteArray? = null
        try {
            require(X25519.calculateAgreement(recipientSk, 0, senderPk, 0, shared, 0)) { "cannot complete box agreement" }
            val boxKey = hkdf(shared, requestId)
            key = boxKey
            val cipher = GCMBlockCipher.newInstance(AESEngine.newInstance())
            cipher.init(false, AEADParameters(KeyParameter(boxKey), 128, nonce, binding))
            val out = ByteArray(cipher.getOutputSize(ciphertext.size))
            try {
                val n = cipher.processBytes(ciphertext, 0, ciphertext.size, out, 0)
                cipher.doFinal(out, n)
                return out
            } catch (e: Exception) {
                out.fill(0)
                throw IllegalArgumentException("box authentication failed")
            }
        } finally {
            shared.fill(0)
            key?.fill(0)
            binding.fill(0)
        }
    }

    private fun hkdf(shared: ByteArray, requestId: String): ByteArray {
        val gen = HKDFBytesGenerator(SHA256Digest())
        gen.init(HKDFParameters(shared, "easy-unlocker/v2/box/".toByteArray(Charsets.UTF_8), requestId.toByteArray(Charsets.UTF_8)))
        val key = ByteArray(32)
        gen.generateBytes(key, 0, 32)
        return key
    }

    private fun b64(value: String): ByteArray {
        val trimmed = value.trim()
        val url = Base64.decode(trimmed, Base64.NO_WRAP or Base64.URL_SAFE or Base64.NO_PADDING)
        if (url.size == PUB) return url
        return Base64.decode(trimmed, Base64.NO_WRAP)
    }

}
