package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test

class PutWireTest {
    @Test
    fun pendingParserCarriesPutCipherAndRequestKey() {
        val parsed = BrokerClient.parsePendingJson("""[{"request_id":"req-put","item":"new-item","mode":"put","state":"waiting","put_payload":"v2.sealed","request_key":"0123456789abcdef0123456789abcdef","seal_public_key":"clientpub"}]""").single()
        assertEquals("put", parsed.mode)
        assertEquals("v2.sealed", parsed.put_payload)
        assertEquals("0123456789abcdef0123456789abcdef", parsed.request_key)
        assertEquals("easyGet put new-item", parsed.commandLine)
    }

    @Test
    fun decisionPathRejectsTraversalAndWhitespace() {
        assertEquals("/v1/decision/req-put_1", BrokerClient.decisionPath("req-put_1"))
        listOf("", "../x", "a/b", "a\\b", "req 1", "%2e%2e").forEach {
            assertThrows(IllegalArgumentException::class.java) { BrokerClient.decisionPath(it) }
        }
    }

    @Test
    fun vaultWriteEventParserCarriesOnlyAuditMetadata() {
        val ev = BrokerClient.parseVaultWriteEventJson("""{"id":"ev-1","request_id":"req-1","writer_device_id":"dev-phone","writer_device_name":"phone","requester_device_id":"dev-box","requester_device_name":"build box","item":"new-item","field":"note","action":"added","vault_item_id":"vid-1","vault_rev":7,"written_at":"2026-12-11T16:00:00Z","created_at":"2026-12-11T16:00:01Z"}""")
        assertEquals("ev-1", ev?.id)
        assertEquals("build box", ev?.requesterDeviceName)
        assertEquals("new-item", ev?.item)
        assertEquals(7L, ev?.vaultRev)
        assertNull(BrokerClient.parseVaultWriteEventJson("""{"id":"../bad","request_id":"req-1"}"""))
    }
}
