package io.github.cyancity.easyunlocker.data

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class BundleWireTest {

    @Test
    fun clampLeaseTtlEnforces30DayCapOnlyForRevocableMode() {
        assertEquals(28800, BundleWire.clampLeaseTtl(2592000))
        assertEquals(28800, BundleWire.clampLeaseTtl(2592000, null))
        assertEquals(28800, BundleWire.clampLeaseTtl(2592000, "legacy"))
        assertEquals(2592000, BundleWire.clampLeaseTtl(2592000, LeaseMode.REVOCABLE))
        assertEquals(2592000, BundleWire.clampLeaseTtl(9_000_000, LeaseMode.REVOCABLE))
        assertEquals(0, BundleWire.clampLeaseTtl(-5, LeaseMode.REVOCABLE))
    }

    @Test
    fun encodeIncludesLeaseIdAndAllows30DayTtlWhenRevocable() {
        val id1 = "0123456789abcdef0123456789abcdef"
        val id2 = "fedcba9876543210fedcba9876543210"
        val raw = BundleWire.encode(
            items = listOf(
                BundleApprovedItem("OPENAI_API_KEY", "OpenAI", VaultField.PASSWORD, "sk-1", leaseId = id1),
                BundleApprovedItem("GH_TOKEN", "GitHub", VaultField.NOTE, "ghp-2", leaseId = id2),
            ),
            leaseTtl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
            leaseMode = LeaseMode.REVOCABLE,
        )
        val json = JSONObject(String(raw, Charsets.UTF_8))
        assertEquals(1, json.getInt("v"))
        assertEquals("bundle", json.getString("kind"))
        assertEquals(2592000, json.getInt("lease_ttl"))
        val items = json.getJSONArray("items")
        assertEquals(id1, items.getJSONObject(0).getString("lease_id"))
        assertEquals(id2, items.getJSONObject(1).getString("lease_id"))
    }

    @Test
    fun encodeOmitsLeaseIdWhenBlankAndClampsLegacyTo8Hours() {
        val raw = BundleWire.encode(
            items = listOf(BundleApprovedItem("OPENAI_API_KEY", "OpenAI", VaultField.PASSWORD, "sk-1")),
            leaseTtl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
        )
        val json = JSONObject(String(raw, Charsets.UTF_8))
        assertEquals(28800, json.getInt("lease_ttl"))
        assertFalse(json.getJSONArray("items").getJSONObject(0).has("lease_id"))
    }

    @Test(expected = IllegalArgumentException::class)
    fun encodeRejectsInvalidLeaseIdFormat() {
        BundleWire.encode(
            items = listOf(BundleApprovedItem("K", "k", VaultField.PASSWORD, "v", leaseId = "NOT-HEX")),
            leaseTtl = 7200,
            leaseMode = LeaseMode.REVOCABLE,
        )
    }

    @Test(expected = IllegalArgumentException::class)
    fun encodeRejectsDuplicateLeaseIds() {
        val dup = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
        BundleWire.encode(
            items = listOf(
                BundleApprovedItem("K1", "k1", VaultField.PASSWORD, "v1", leaseId = dup),
                BundleApprovedItem("K2", "k2", VaultField.PASSWORD, "v2", leaseId = dup),
            ),
            leaseTtl = 7200,
            leaseMode = LeaseMode.REVOCABLE,
        )
    }

    @Test(expected = IllegalArgumentException::class)
    fun encodeRejectsLeaseIdWithZeroTtl() {
        BundleWire.encode(
            items = listOf(
                BundleApprovedItem("K1", "k1", VaultField.PASSWORD, "v1", leaseId = "0123456789abcdef0123456789abcdef"),
            ),
            leaseTtl = 0,
            leaseMode = LeaseMode.REVOCABLE,
        )
    }

    @Test
    fun newLeaseIdGeneratesValidUnique32LowercaseHex() {
        val a = BundleWire.newLeaseId()
        val b = BundleWire.newLeaseId()
        assertTrue(BundleWire.isValidLeaseId(a))
        assertTrue(BundleWire.isValidLeaseId(b))
        assertNotEquals(a, b)
        assertFalse(BundleWire.isValidLeaseId(a.uppercase()))
        assertFalse(BundleWire.isValidLeaseId(a.dropLast(1)))
    }

    @Test
    fun formatLeaseDurationFormatsDaysHoursMinutesSeconds() {
        assertEquals("仅这次", BundleWire.formatLeaseDuration(0))
        assertEquals("30 天", BundleWire.formatLeaseDuration(2592000))
        assertEquals("7 天", BundleWire.formatLeaseDuration(7 * 86400))
        assertEquals("8 小时", BundleWire.formatLeaseDuration(28800))
        assertEquals("15 分钟", BundleWire.formatLeaseDuration(900))
        assertEquals("45 秒", BundleWire.formatLeaseDuration(45))
    }
}
