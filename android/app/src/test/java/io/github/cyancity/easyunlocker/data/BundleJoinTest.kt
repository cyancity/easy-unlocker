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
        // Shared v2 vector verified identically in Go cli/join_test.go.
        val sas = BundleWire.computeJoinSas(
            "test-session-12345678",
            "test-pub-key",
            "0123456789abcdef0123456789abcdef",
        )
        assertEquals("1303 43", sas)
        assertEquals(7, sas.length)
        assertEquals(' ', sas[4])
        assertEquals(
            sas,
            BundleWire.computeJoinSas(
                "test-session-12345678",
                "test-pub-key",
                "0123456789abcdef0123456789abcdef",
            ),
        )
        assertFalse(
            sas == BundleWire.computeJoinSas(
                "test-session-12345678",
                "test-pub-key",
                "fedcba9876543210fedcba9876543210",
            ),
        )
    }

    @Test
    fun duplicateJoinAlertDetectsSameSasOrSameName() {
        val reqA = JoinRequest(
            id = "req-a",
            session = "sess-a-0000000000000001",
            pub = "pub-a",
            brokerNonce = "00000000000000000000000000000001",
            name = "dev-laptop",
            remoteIp = "198.51.100.1",
            receivedAt = "2026-01-01T00:00:00Z",
            expiresAt = "2026-01-01T00:10:00Z",
        )
        val reqSameName = reqA.copy(
            id = "req-b",
            session = "sess-b-0000000000000002",
            brokerNonce = "00000000000000000000000000000002",
            name = "DEV-LAPTOP",
        )
        val reqDistinct = reqA.copy(
            id = "req-c",
            session = "sess-c-0000000000000003",
            brokerNonce = "00000000000000000000000000000003",
            name = "build-box",
        )
        assertFalse(BundleWire.hasDuplicateJoinAlert(reqA, listOf(reqA, reqDistinct)))
        assertTrue(BundleWire.hasDuplicateJoinAlert(reqA, listOf(reqA, reqSameName)))
        assertTrue(BundleWire.hasDuplicateJoinAlert(reqSameName, listOf(reqA, reqSameName)))
    }

    @Test
    fun pendingSelectionLocksDisplayedAndApprovedTargetAcrossPollOrderFlip() {
        val reqA = PendingRequest(
            request_id = "req-A",
            item = ReservedItem.BUNDLE,
            bundleRows = listOf(BundleRowState(env = "KEY_A", item = "a", checked = true)),
        )
        val reqB = PendingRequest(
            request_id = "req-B",
            item = ReservedItem.BUNDLE,
            bundleRows = listOf(BundleRowState(env = "KEY_B", item = "b", checked = true)),
        )
        // Poll 1: [A, B] -> displays A and pins selectedId = req-A.
        val firstDisplayed = PendingSelection.resolveDisplayedPending(listOf(reqA, reqB), null)
        assertEquals("req-A", firstDisplayed?.request_id)

        // Poll 2: order flips to [B, A] -> displayed request MUST remain req-A, never silently switch to req-B!
        val flippedDisplayed = PendingSelection.resolveDisplayedPending(listOf(reqB, reqA), firstDisplayed?.request_id)
        assertEquals("req-A", flippedDisplayed?.request_id)
        val target = PendingSelection.verifyApprovalTarget(listOf(reqB, reqA), flippedDisplayed?.request_id, "req-A")
        assertEquals("req-A", target?.request_id)

        // If req-A disappears mid-interaction and selection shifts to req-B, approving expected req-A is rejected,
        // and resetBundleChecks clears all row checks on req-B so re-confirmation is mandatory.
        val afterDisappear = PendingSelection.resolveDisplayedPending(listOf(reqB), "req-A")
        assertEquals("req-B", afterDisappear?.request_id)
        assertEquals(null, PendingSelection.verifyApprovalTarget(listOf(reqB), afterDisappear?.request_id, "req-A"))
        val resetB = PendingSelection.resetBundleChecks(afterDisappear!!)
        assertTrue(resetB.bundleRows.all { !it.checked })
    }

    @Test
    fun bundleWireTruncatesOverlongUtf8ItemNameSafely() {
        val longCjk = "凭".repeat(100) // 300 UTF-8 bytes
        val raw = BundleWire.encode(
            listOf(BundleApprovedItem("LONG_KEY", longCjk, VaultField.PASSWORD, "secret-val")),
            leaseTtl = 0,
        )
        val json = JSONObject(String(raw, Charsets.UTF_8))
        val encodedItem = json.getJSONArray("items").getJSONObject(0).getString("item")
        val encodedBytes = encodedItem.toByteArray(Charsets.UTF_8)
        assertTrue(encodedBytes.size <= BundleWire.MAX_ITEM_NAME_BYTES)
        assertEquals("凭".repeat(85), encodedItem) // 85 * 3 = 255 bytes <= 256, never splits a UTF-8 char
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
