package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.json.JSONObject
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

    @Test
    fun unknownTopLevelAndItemFieldsSurviveDecodeAndEncode() {
        val raw = """{"items":[{"id":"a","name":"github","aliases":[],"secret":"s","note":"","updated_at":5,""" +
            """"totp":{"digits":6},"url":"example","tags":["x",1,null],"pinned":true}],""" +
            """"vault_id":"v1","deleted":{},"origin":"cli","schema":2}"""

        val decoded = VaultCodec.decodePlain(raw)
        val again = JSONObject(VaultCodec.encodePlain(decoded))
        val item = again.getJSONArray("items").getJSONObject(0)

        assertEquals(setOf("totp", "url", "tags", "pinned"), decoded.items.single().extra.keys)
        assertEquals(setOf("origin", "schema"), decoded.extra.keys)
        assertEquals(6, item.getJSONObject("totp").getInt("digits"))
        assertEquals("example", item.getString("url"))
        assertEquals(3, item.getJSONArray("tags").length())
        assertTrue(item.getJSONArray("tags").isNull(2))
        assertTrue(item.getBoolean("pinned"))
        assertEquals("cli", again.getString("origin"))
        assertEquals(2, again.getInt("schema"))
        assertEquals(decoded, VaultCodec.decodePlain(again.toString()))
    }

    @Test
    fun nullVaultIdDecodesAsEmptyNotTheWordNull() {
        assertEquals("", VaultCodec.decodePlain("""{"items":[],"vault_id":null}""").vaultId)
        assertEquals("", VaultCodec.decodePlain("""{"items":[]}""").vaultId)
    }

    @Test
    fun strictDecodeRejectsMissingOrNonArrayItems() {
        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain("""{"vault_id":"v1"}""", strict = true) }
        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain("""{"items":{}}""", strict = true) }
        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain("""{"items":null}""", strict = true) }
        assertTrue(VaultCodec.decodePlain("""{"vault_id":"v1"}""").items.isEmpty())
    }

    @Test
    fun strictDecodeRejectsBlankIdsBlankNamesAndReservedNames() {
        fun one(id: String, name: String) = """{"items":[{"id":"$id","name":"$name","aliases":[],"secret":"s"}]}"""

        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain(one(" ", "github"), strict = true) }
        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain(one("a", ""), strict = true) }
        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain(one("a", "#items"), strict = true) }
        assertThrows(IllegalArgumentException::class.java) { VaultCodec.decodePlain(one("a", "#BUNDLE"), strict = true) }
        assertEquals("github", VaultCodec.decodePlain(one("a", "github"), strict = true).items.single().name)
    }
}
