package io.github.cyancity.easyunlocker.data

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BundleJoinTest {
    @Test
    fun bundleWireEncodesValidSchema() {
        val raw = BundleWire.encode(
            listOf(
                BundleApprovedItem("OPENAI_API_KEY", "openai", VaultField.PASSWORD, "val-1"),
                BundleApprovedItem("DEPLOY_KEY", "deploy", VaultField.NOTE, "val-2"),
            ),
            leaseTtl = 7200,
        )
        val json = JSONObject(String(raw, Charsets.UTF_8))
        assertEquals(1, json.getInt("v"))
        assertEquals("bundle", json.getString("kind"))
        assertEquals(7200, json.getInt("lease_ttl"))
        val items = json.getJSONArray("items")
        assertEquals(2, items.length())
        assertEquals("OPENAI_API_KEY", items.getJSONObject(0).getString("env"))
        assertEquals("note", items.getJSONObject(1).getString("field"))
    }

    @Test
    fun leaseOptionsNeverExceedRequestedTtl() {
        assertTrue(BundleWire.leaseOptionsFor(0).isEmpty())
        assertTrue(BundleWire.leaseOptionsFor(-10).isEmpty())
        assertEquals(listOf(0, 900), BundleWire.leaseOptionsFor(900).map { it.first })
        assertEquals(listOf(0, 900, 7200), BundleWire.leaseOptionsFor(7200).map { it.first })
        assertEquals(listOf(0, 900, 7200, 28800), BundleWire.leaseOptionsFor(28800).map { it.first })
        assertEquals(listOf(0, 900, 7200, 28800), BundleWire.leaseOptionsFor(99999).map { it.first })
    }

    @Test
    fun clampLeaseTtlBoundsNegativeAndExcessiveValues() {
        assertEquals(0, BundleWire.clampLeaseTtl(-1))
        assertEquals(0, BundleWire.clampLeaseTtl(0))
        assertEquals(7200, BundleWire.clampLeaseTtl(7200))
        assertEquals(28800, BundleWire.clampLeaseTtl(28800))
        assertEquals(28800, BundleWire.clampLeaseTtl(999999))
    }

    @Test
    fun joinSasMatchesCliFormatAndDeterminism() {
        val sas = BundleWire.computeJoinSas("session-1234567890", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
        assertEquals("2930 68", sas)
        assertEquals(7, sas.length)
        assertEquals(' ', sas[4])
        assertEquals(sas, BundleWire.computeJoinSas("session-1234567890", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"))
    }

    @Test
    fun reservedItemBlocksBundleName() {
        assertTrue(ReservedItem.isBundleRequest("#bundle"))
        assertTrue(ReservedItem.isReserved("#bundle"))
        assertTrue(ReservedItem.isReserved("#items"))
        assertFalse(ReservedItem.isReserved("openai"))
    }

    @Test
    fun safeSingleEnvNameNormalizesNonIdentifiers() {
        assertEquals("OPENAI_API_KEY", BundleWire.safeSingleEnvName("OPENAI_API_KEY"))
        assertEquals("openai", BundleWire.safeSingleEnvName("openai"))
        assertEquals("EASYGET_SECRET", BundleWire.safeSingleEnvName("my-api-key"))
        assertEquals("EASYGET_SECRET", BundleWire.safeSingleEnvName("github.com"))
    }
}
