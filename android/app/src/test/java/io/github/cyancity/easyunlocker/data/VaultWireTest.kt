package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class VaultWireTest {
    @Test
    fun plaintextRoundTripKeepsStampsAndTombstones() {
        val vault = VaultPlaintext(
            items = listOf(VaultItem("a", "github", listOf("gh"), "s", "n", updatedAt = 1_700_000_000_123L)),
            vaultId = "v1",
            tombstones = mapOf("gone" to 42L),
        )

        assertEquals(vault, VaultCodec.decodePlain(VaultCodec.encodePlain(vault)))
    }

    @Test
    fun legacyPlaintextWithoutSyncFieldsDecodesAsUnstamped() {
        val raw = """{"items":[{"id":"a","name":"github","aliases":[],"secret":"s","note":null}],"vault_id":"v1"}"""

        val decoded = VaultCodec.decodePlain(raw)

        assertEquals(0L, decoded.items.single().updatedAt)
        assertEquals("", decoded.items.single().note)
        assertTrue(decoded.tombstones.isEmpty())
    }

    @Test
    fun pullWithRevIsFetchedWithThatRev() {
        val pulled = BrokerClient.parseVaultPull(200, """{"blob":"{\"v\":1}","wrap":"w","rev":7,"updated_at":"2026-01-01T00:00:00Z"}""")

        assertEquals(VaultPull.Fetched("{\"v\":1}", "w", 7L), pulled)
    }

    @Test
    fun pullFromLegacyBrokerHasNoRev() {
        val pulled = BrokerClient.parseVaultPull(200, """{"blob":"x","wrap":"","updated_at":"2026-01-01T00:00:00Z"}""")

        assertEquals(VaultPull.Fetched("x", "", null), pulled)
    }

    @Test
    fun pullStatusCodesMapToNotModifiedMissingOrError() {
        assertEquals(VaultPull.NotModified, BrokerClient.parseVaultPull(304, ""))
        assertEquals(VaultPull.Missing, BrokerClient.parseVaultPull(404, """{"status":"failed"}"""))
        assertThrows(RuntimeException::class.java) { BrokerClient.parseVaultPull(401, "") }
        assertThrows(IllegalArgumentException::class.java) { BrokerClient.parseVaultPull(200, """{"blob":""}""") }
    }

    @Test
    fun pullIgnoresNegativeOrFractionalRev() {
        assertEquals(VaultPull.Fetched("x", "", null), BrokerClient.parseVaultPull(200, """{"blob":"x","rev":-1}"""))
        assertEquals(VaultPull.Fetched("x", "", null), BrokerClient.parseVaultPull(200, """{"blob":"x","rev":1.5}"""))
    }

    @Test
    fun pushResultsCarryRevWhenTheBrokerReportsIt() {
        assertEquals(VaultPush.Stored(3L), BrokerClient.parseVaultPush(200, """{"status":"ok","rev":3}"""))
        assertEquals(VaultPush.Stored(null), BrokerClient.parseVaultPush(200, """{"status":"ok"}"""))
        assertEquals(VaultPush.Conflict(9L), BrokerClient.parseVaultPush(409, """{"status":"conflict","rev":9}"""))
        assertThrows(RuntimeException::class.java) { BrokerClient.parseVaultPush(400, "") }
    }
}
