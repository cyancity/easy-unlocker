package io.github.cyancity.easyunlocker.data

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class LeaseWireTest {

    @Test
    fun prepareLeaseBundleKeepsLeaseIdsConsistentAcrossPayloadAndGrantsForSingleAndBundle() {
        val vaultItemA = VaultItem(id = "vid-1", name = "OpenAI Prod", secret = "sk-prod")
        val vaultItemB = VaultItem(id = "vid-2", name = "Deploy Key", secret = "", note = "note-secret")

        val singleReq = PendingRequest(
            request_id = "req-single",
            item = "openai",
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            field = "",
            lease_ttl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
            leaseMode = LeaseMode.REVOCABLE,
            deviceId = "dev-1",
        )
        val singlePrepared = BundleWire.prepareLeaseBundle(
            req = singleReq,
            entries = listOf(
                BundleGrantInput(
                    env = BundleWire.safeSingleEnvName(singleReq.item),
                    requestedItem = singleReq.item,
                    requestedField = singleReq.field,
                    vaultItem = vaultItemA,
                    releasedField = VaultField.PASSWORD,
                    value = vaultItemA.secret,
                ),
            ),
            approvedLeaseTtl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
        )
        assertEquals(2592000, singlePrepared.leaseTtl)
        assertEquals(1, singlePrepared.grants.size)
        val singleJson = JSONObject(String(singlePrepared.payloadBytes, Charsets.UTF_8))
        val singlePayloadLeaseId = singleJson.getJSONArray("items").getJSONObject(0).getString("lease_id")
        assertTrue(BundleWire.isValidLeaseId(singlePayloadLeaseId))
        assertEquals(singlePayloadLeaseId, singlePrepared.grants[0].id)
        assertEquals("openai", singlePrepared.grants[0].item)
        assertEquals("OpenAI Prod", singlePrepared.grants[0].vaultItem)
        assertEquals("vid-1", singlePrepared.grants[0].vaultItemId)
        assertEquals(VaultField.PASSWORD, singlePrepared.grants[0].field)
        assertEquals(2592000, singlePrepared.grants[0].ttl)

        val bundleReq = PendingRequest(
            request_id = "req-bundle",
            item = ReservedItem.BUNDLE,
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = 7200,
            leaseMode = LeaseMode.REVOCABLE,
            deviceId = "dev-1",
        )
        val bundlePrepared = BundleWire.prepareLeaseBundle(
            req = bundleReq,
            entries = listOf(
                BundleGrantInput("OPENAI_API_KEY", "openai", "", vaultItemA, VaultField.PASSWORD, "sk-prod"),
                BundleGrantInput("DEPLOY_NOTE", "deploy", VaultField.NOTE, vaultItemB, VaultField.NOTE, "note-secret"),
            ),
            approvedLeaseTtl = 7200,
        )
        assertEquals(2, bundlePrepared.grants.size)
        val bundleJson = JSONObject(String(bundlePrepared.payloadBytes, Charsets.UTF_8))
        val payloadItems = bundleJson.getJSONArray("items")
        assertEquals(payloadItems.getJSONObject(0).getString("lease_id"), bundlePrepared.grants[0].id)
        assertEquals(payloadItems.getJSONObject(1).getString("lease_id"), bundlePrepared.grants[1].id)
        assertFalse(bundlePrepared.grants[0].id == bundlePrepared.grants[1].id)
        assertEquals(VaultField.NOTE, bundlePrepared.grants[1].requestedField)
    }

    @Test
    fun prepareLeaseBundleNeverIssuesGrantsForDiskWriteOneShotFillBlankDeviceOrNonWriteMode() {
        val item = VaultItem(id = "vid-1", name = "Secret", secret = "s")
        val entry = listOf(BundleGrantInput("SECRET", "secret", "", item, VaultField.PASSWORD, "s"))

        val diskReq = PendingRequest(
            item = "secret",
            mode = "write",
            delivery = Delivery.FILE,
            target = "/app/.env",
            lease_ttl = 2592000,
            leaseMode = LeaseMode.REVOCABLE,
            deviceId = "dev-1",
        )
        val diskPrepared = BundleWire.prepareLeaseBundle(diskReq, entry, 2592000)
        assertEquals(0, diskPrepared.leaseTtl)
        assertTrue(diskPrepared.grants.isEmpty())
        assertFalse(JSONObject(String(diskPrepared.payloadBytes, Charsets.UTF_8)).getJSONArray("items").getJSONObject(0).has("lease_id"))

        val oneShotReq = diskReq.copy(delivery = Delivery.EPHEMERAL, target = "")
        val oneShotPrepared = BundleWire.prepareLeaseBundle(oneShotReq, entry, 0)
        assertEquals(0, oneShotPrepared.leaseTtl)
        assertTrue(oneShotPrepared.grants.isEmpty())
        assertFalse(JSONObject(String(oneShotPrepared.payloadBytes, Charsets.UTF_8)).getJSONArray("items").getJSONObject(0).has("lease_id"))

        val fillReq = oneShotReq.copy(target = "browser-fill:https://example.com")
        val fillPrepared = BundleWire.prepareLeaseBundle(fillReq, entry, 2592000)
        assertEquals(0, fillPrepared.leaseTtl)
        assertTrue(fillPrepared.grants.isEmpty())

        val globalPairingReq = oneShotReq.copy(deviceId = "")
        val globalPrepared = BundleWire.prepareLeaseBundle(globalPairingReq, entry, 2592000)
        assertEquals(0, globalPrepared.leaseTtl)
        assertTrue(globalPrepared.grants.isEmpty())
        assertFalse(JSONObject(String(globalPrepared.payloadBytes, Charsets.UTF_8)).getJSONArray("items").getJSONObject(0).has("lease_id"))

        val nonWriteReq = oneShotReq.copy(mode = "")
        val nonWritePrepared = BundleWire.prepareLeaseBundle(nonWriteReq, entry, 2592000)
        assertEquals(0, nonWritePrepared.leaseTtl)
        assertTrue(nonWritePrepared.grants.isEmpty())
        assertFalse(JSONObject(String(nonWritePrepared.payloadBytes, Charsets.UTF_8)).getJSONArray("items").getJSONObject(0).has("lease_id"))
    }

    @Test
    fun eventIdWhitelistRejectsTraversalAndSpecialCharsWithoutNetworkCall() {
        assertTrue(BrokerClient.isValidEventId("0123456789abcdef0123456789abcdef"))
        assertTrue(BrokerClient.isValidEventId("ev_123-ABC"))
        assertTrue(BrokerClient.isValidEventId("a".repeat(128)))

        val badIds = listOf(
            "",
            ".",
            "..",
            "../other",
            "a/b",
            "a\\b",
            "ev?x=1",
            "ev#frag",
            "%2e%2e",
            " ev1",
            "ev1\n",
            "a".repeat(129),
        )
        val offlineClient = BrokerClient("http://127.0.0.1:1", "tok", connectTimeoutMs = 50, readTimeoutMs = 50)
        badIds.forEach { bad ->
            assertFalse("Expected invalid event_id: $bad", BrokerClient.isValidEventId(bad))
            assertNull("Must reject without network call for $bad", offlineClient.diskWriteEvent(bad))
        }
    }

    @Test
    fun brokerClientSerializesDecisionWithLeaseGrantsAndRevokeBodies() {
        val grant = LeaseGrant(
            id = "0123456789abcdef0123456789abcdef",
            item = "openai",
            vaultItem = "OpenAI Prod",
            vaultItemId = "vid-1",
            field = VaultField.PASSWORD,
            requestedField = "",
            ttl = 2592000,
        )
        val decisionJson = JSONObject(BrokerClient.buildDecisionBody("approve", "v2.abc", listOf(grant)))
        assertEquals("approve", decisionJson.getString("decision"))
        assertEquals("v2.abc", decisionJson.getString("payload"))
        val arr = decisionJson.getJSONArray("lease_grants")
        assertEquals(1, arr.length())
        val gObj = arr.getJSONObject(0)
        assertEquals("0123456789abcdef0123456789abcdef", gObj.getString("id"))
        assertEquals("openai", gObj.getString("item"))
        assertEquals("OpenAI Prod", gObj.getString("vault_item"))
        assertEquals("vid-1", gObj.getString("vault_item_id"))
        assertEquals("password", gObj.getString("field"))
        assertFalse(gObj.has("requested_field"))
        assertEquals(2592000, gObj.getInt("ttl"))

        val plainDecision = JSONObject(BrokerClient.buildDecisionBody("approve", "v2.abc"))
        assertFalse(plainDecision.has("lease_grants"))

        val byId = JSONObject(BrokerClient.buildLeaseRevokeBody(id = "0123456789abcdef0123456789abcdef"))
        assertEquals("0123456789abcdef0123456789abcdef", byId.getString("id"))
        assertEquals(1, byId.length())

        val byDevice = JSONObject(BrokerClient.buildLeaseRevokeBody(deviceId = "dev-9"))
        assertEquals("dev-9", byDevice.getString("device_id"))
        assertEquals(1, byDevice.length())

        val byItem = JSONObject(BrokerClient.buildLeaseRevokeBody(vaultItemId = "vid-1"))
        assertEquals("vid-1", byItem.getString("vault_item_id"))
        assertEquals(1, byItem.length())

        val allBody = JSONObject(BrokerClient.buildLeaseRevokeBody(all = true))
        assertTrue(allBody.getBoolean("all"))
        assertEquals(1, allBody.length())
    }

    @Test(expected = IllegalArgumentException::class)
    fun brokerClientRejectsEmptyLeaseRevokeSelector() {
        BrokerClient.buildLeaseRevokeBody(id = "  ", deviceId = "", vaultItemId = null, all = false)
    }

    @Test
    fun brokerClientParsesLeasesDiskWriteEventsAndPendingLeaseMode() {
        val leasesRaw = """
            {
              "leases": [
                {
                  "id": "0123456789abcdef0123456789abcdef",
                  "device_id": "dev-1",
                  "device_name": "arm-free",
                  "item": "openai",
                  "vault_item": "OpenAI Prod",
                  "vault_item_id": "vid-1",
                  "field": "password",
                  "mode": "no_disk",
                  "created_at": "2026-12-01T00:00:00Z",
                  "expires_at": "2026-12-31T00:00:00Z",
                  "use_count": 12
                }
              ]
            }
        """.trimIndent()
        val leases = BrokerClient.parseLeasesJson(leasesRaw)
        assertEquals(1, leases.size)
        assertEquals("arm-free", leases[0].deviceName)
        assertEquals("OpenAI Prod", leases[0].vaultItem)
        assertEquals("vid-1", leases[0].vaultItemId)
        assertEquals(12, leases[0].useCount)
        val nowMs = java.time.Instant.parse("2026-12-11T00:00:00Z").toEpochMilli()
        assertEquals(20, leases[0].remainingDays(nowMs))
        assertEquals("剩余 20 天", leases[0].remainingLabel(nowMs))

        val eventsRaw = """
            {
              "events": [
                {
                  "id": "ev-1",
                  "request_id": "req-1",
                  "device_id": "dev-1",
                  "device_name": "prod-box",
                  "item": "DB_PASS",
                  "path": "/srv/app/.env",
                  "env_key": "DB_PASS",
                  "status": "confirmed",
                  "approved_at": "2026-12-11T08:00:00Z",
                  "written_at": "2026-12-11T08:00:02Z",
                  "created_at": "2026-12-11T08:00:02Z"
                },
                {
                  "id": "ev-2",
                  "request_id": "req-2",
                  "device_id": "dev-2",
                  "device_name": "staging",
                  "item": "STRIPE_KEY",
                  "path": "/tmp/s.env",
                  "status": "unconfirmed",
                  "approved_at": "2026-12-11T08:05:00Z",
                  "created_at": "2026-12-11T08:05:30Z"
                }
              ]
            }
        """.trimIndent()
        val events = BrokerClient.parseDiskWriteEventsJson(eventsRaw)
        assertEquals(2, events.size)
        assertFalse(events[0].isUnconfirmed)
        assertEquals("DB_PASS", events[0].envKey)
        assertTrue(events[1].isUnconfirmed)

        val singleEvent = BrokerClient.parseDiskWriteEventJson(
            """{"id":"ev-9","request_id":"req-9","device_id":"dev-9","device_name":"mac","item":"K","path":"/a/.env","status":"confirmed","approved_at":"2026-12-11T09:00:00Z","created_at":"2026-12-11T09:00:01Z"}""",
        )
        assertNotNull(singleEvent)
        assertEquals("mac", singleEvent!!.deviceName)

        val pendingRaw = """
            [
              {"request_id":"p-rev","item":"K1","mode":"write","delivery":"ephemeral","lease_ttl":2592000,"lease_mode":"revocable","device_id":"dev-1","device_name":"arm-free"},
              {"request_id":"p-leg","item":"K2","mode":"write","delivery":"ephemeral","lease_ttl":2592000},
              {"request_id":"p-disk","item":"K3","mode":"write","delivery":"file","lease_ttl":2592000,"lease_mode":"revocable","target":"/app/.env"}
            ]
        """.trimIndent()
        val pending = BrokerClient.parsePendingJson(pendingRaw).associateBy { it.request_id }
        assertEquals("revocable", pending["p-rev"]!!.leaseMode)
        assertEquals(2592000, pending["p-rev"]!!.lease_ttl)
        assertEquals("dev-1", pending["p-rev"]!!.deviceId)
        assertEquals(28800, pending["p-leg"]!!.lease_ttl)
        assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(pending["p-disk"]!!))
    }
}
