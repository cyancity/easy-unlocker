package io.github.cyancity.easyunlocker.data

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class PutProtocolTest {
    private val now = 1_800_000_000L

    private fun payloadJson(mutate: (JSONObject) -> Unit = {}): String {
        val o = JSONObject()
            .put("v", 1)
            .put("kind", "put")
            .put("item", "android-google-services")
            .put("aliases", org.json.JSONArray().put("google-services.json"))
            .put("category", "key")
            .put("field", VaultField.NOTE)
            .put("value", "{\"api_key\":\"secret\"}")
            .put("created_at", now)
            .put("filename", "google-services.json")
            .put("content_type", "application/json")
            .put("on_conflict", PutProtocol.CONFLICT_FAIL)
            .put("origin", "agent-put")
        mutate(o)
        return o.toString()
    }

    @Test
    fun decodeAcceptsValidPayloadAndExposesOnlyMetadataPreview() {
        val p = PutProtocol.decodePayload(payloadJson().toByteArray(Charsets.UTF_8))
        assertEquals("android-google-services", p.item)
        assertEquals(VaultField.NOTE, p.field)
        assertEquals("agent-put", p.origin)
        val preview = p.preview()
        assertEquals(p.valueBytes, preview.valueBytes)
        assertFalse(JSONObject().put("x", preview).toString().contains("api_key"))
    }

    @Test
    fun decodeMatchesGoStrictJsonSemantics() {
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.decodePayload(payloadJson { it.put("unexpected", "x") }.toByteArray(Charsets.UTF_8))
        }
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.decodePayload(payloadJson().replace("\"item\"", "\"ITEM\"").toByteArray(Charsets.UTF_8))
        }
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.decodePayload((payloadJson() + " {}").toByteArray(Charsets.UTF_8))
        }
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.decodePayload(byteArrayOf(0xff.toByte(), 0xfe.toByte()))
        }
    }

    @Test
    fun integralJsonNumbersMatchGoStrictLexicalSemantics() {
        listOf("1.0", "1e0", "1.5", "\"1\"", "true", "null").forEach { replacement ->
            assertThrows("v=$replacement accepted", IllegalArgumentException::class.java) {
                PutProtocol.decodePayload(payloadJson().replace("\"v\":1", "\"v\":$replacement").toByteArray(Charsets.UTF_8))
            }
        }
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.decodePayload(payloadJson().replace("\"created_at\":$now", "\"created_at\":${now}.0").toByteArray(Charsets.UTF_8))
        }
    }

    @Test
    fun validationRejectsUnsafeMetadataWithoutLeakingValueInErrors() {
        val secret = "must-never-appear-in-error"
        val raw = payloadJson {
            it.put("value", secret)
            it.put("filename", "../google-services.json")
        }.toByteArray(Charsets.UTF_8)
        val err = assertThrows(IllegalArgumentException::class.java) { PutProtocol.decodePayload(raw) }
        assertFalse(err.message.orEmpty().contains(secret))
    }

    @Test
    fun freshnessAndRequestBindingAreEnforced() {
        val p = PutProtocol.decodePayload(payloadJson().toByteArray(Charsets.UTF_8))
        PutProtocol.validateFreshness(p, now + PutProtocol.MAX_CLOCK_SKEW_SECONDS)
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.validateFreshness(p, now + PutProtocol.MAX_CLOCK_SKEW_SECONDS + 1)
        }
        PutProtocol.validateForRequest(p, "android-google-services")
        assertThrows(IllegalArgumentException::class.java) { PutProtocol.validateForRequest(p, "other-item") }
    }

    @Test
    fun receiptEncodingUsesMetadataOnlyShape() {
        val raw = PutProtocol.encodeReceipt("android-google-services", VaultField.NOTE, PutProtocol.ACTION_UPDATED, 7)
        val obj = JSONObject(String(raw, Charsets.UTF_8))
        assertEquals(1, obj.getInt("v"))
        assertEquals("put_receipt", obj.getString("kind"))
        assertEquals("updated", obj.getString("action"))
        assertEquals(7L, obj.getLong("vault_rev"))
        assertFalse(obj.has("value"))
        assertFalse(obj.has("lease_id"))
        assertFalse(obj.has("lease_ttl"))
        assertThrows(IllegalArgumentException::class.java) {
            PutProtocol.encodeReceipt("android-google-services", VaultField.NOTE, PutProtocol.ACTION_UPDATED, 0)
        }
    }
}
