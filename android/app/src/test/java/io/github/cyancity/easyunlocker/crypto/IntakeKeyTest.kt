package io.github.cyancity.easyunlocker.crypto

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class IntakeKeyTest {
    @Test
    fun deriveMatchesGoCrossPlatformVector() {
        val vaultKey = ByteArray(32) { it.toByte() }
        val pair = IntakeKey.derive(vaultKey, "vault-test")
        try {
            assertEquals("131db7d44990036d0e2df474b95659a4d3e6d198bbd46c92f7a937d3d20f1469", pair.privateKey.toHex())
            assertEquals("6ac6bf0d7f6008f23f2a0e05daa7555535580a12208c9a4e3cde65bb5ff89b0e", pair.publicKey.toHex())
            assertEquals("asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4", pair.publicBase64())
        } finally {
            pair.clear()
        }
        assertTrue(pair.privateKey.all { it == 0.toByte() })
        assertTrue(pair.publicKey.all { it == 0.toByte() })
    }

    @Test
    fun fingerprintMatchesGoVectorAndRejectsLowOrderKeys() {
        assertEquals("077 405", IntakeKey.fingerprint("asa_DX9gCPI_Kg4F2qdVVTVYChIgjJpOPN5lu1_4mw4"))
        assertThrows(IllegalArgumentException::class.java) {
            IntakeKey.fingerprint("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
        }
    }

    @Test
    fun deriveRejectsBadVaultKeyOrId() {
        assertThrows(IllegalArgumentException::class.java) { IntakeKey.derive(ByteArray(8), "vault-test") }
        val key = ByteArray(32)
        listOf("", "vault\nid", "vault\u200bid").forEach { id ->
            assertThrows("bad vault_id accepted: $id", IllegalArgumentException::class.java) { IntakeKey.derive(key, id) }
        }
    }

    private fun ByteArray.toHex(): String = joinToString("") { "%02x".format(it) }
}
