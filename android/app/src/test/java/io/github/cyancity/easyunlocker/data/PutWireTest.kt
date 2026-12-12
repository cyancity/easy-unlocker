package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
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

}
