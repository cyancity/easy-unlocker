package io.github.cyancity.easyunlocker.crypto

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class BoxPayloadTest {
    private val recipientSk = "131db7d44990036d0e2df474b95659a4d3e6d198bbd46c92f7a937d3d20f1469".hexToBytes()
    private val recipientPk = "6ac6bf0d7f6008f23f2a0e05daa7555535580a12208c9a4e3cde65bb5ff89b0e".hexToBytes()
    private val binding = "easy-unlocker/v1/put/0123456789abcdef0123456789abcdef"

    @Test
    fun openReadsIndependentGoCompatibleEnvelopeVector() {
        val envelope = "v2.NYBy1jZYgNGu6jKa35EhODhR7SGijjt16WXQ0s0WYlQAAQIDBAUGBwgJCgtHRNagR6VR_je36K0qhGP1hRGYAdFVC4Vz7MmKLq1fzTU"
        val opened = BoxPayload.open(recipientSk, binding, envelope)
        try {
            assertEquals("put-vector-secret", String(opened, Charsets.UTF_8))
        } finally {
            opened.fill(0)
        }
    }

    @Test
    fun sealOpenRoundTripsAndRejectsWrongBindingOrRecipient() {
        val plaintext = "phone-vault-secret".toByteArray(Charsets.UTF_8)
        val envelope = BoxPayload.seal(IntakeKey.b64url(recipientPk), binding, plaintext)
        val opened = BoxPayload.open(recipientSk, binding, envelope)
        try {
            assertEquals("phone-vault-secret", String(opened, Charsets.UTF_8))
        } finally {
            opened.fill(0)
        }
        assertThrows(IllegalArgumentException::class.java) {
            BoxPayload.open(recipientSk, binding + "-wrong", envelope)
        }
        val other = IntakeKey.derive(ByteArray(32) { (it + 1).toByte() }, "vault-test")
        try {
            assertThrows(IllegalArgumentException::class.java) {
                BoxPayload.open(other.privateKey, binding, envelope)
            }
        } finally {
            other.clear()
        }
    }

    @Test
    fun validPublicKeyAcceptsRealKeyAndRejectsLowOrderPoints() {
        assertTrue(BoxPayload.isValidPublicKey(IntakeKey.b64url(recipientPk)))
        // All-zero u-coordinate is a low-order X25519 point; agreement must fail.
        assertFalse(BoxPayload.isValidPublicKey(IntakeKey.b64url(ByteArray(32))))
        // u = 1 (p-1 form) is also low-order.
        assertFalse(BoxPayload.isValidPublicKey(IntakeKey.b64url(ByteArray(32).also { it[0] = 1 })))
        assertFalse(BoxPayload.isValidPublicKey("not-base64!!"))
        assertFalse(BoxPayload.isValidPublicKey(""))
    }

    private fun String.hexToBytes(): ByteArray = ByteArray(length / 2) { i -> substring(i * 2, i * 2 + 2).toInt(16).toByte() }
}
