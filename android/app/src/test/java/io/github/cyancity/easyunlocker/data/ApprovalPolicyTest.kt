package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ApprovalPolicyTest {

    @Test
    fun diskWriteDetectionIsFailClosedForNonEphemeralWriteRequests() {
        val fileReq = PendingRequest(item = "WEBHOOK_SECRET", mode = "write", delivery = Delivery.FILE, target = "/srv/app/.env")
        val legacyEmptyReq = PendingRequest(item = "WEBHOOK_SECRET", mode = "write", delivery = "", target = "/srv/app/.env")
        val envKeyReq = PendingRequest(item = "WEBHOOK_SECRET", mode = "write", delivery = "env_file", target = "/srv/app/.env#WEBHOOK_SECRET")
        val unknownModeReq = PendingRequest(item = "WEBHOOK_SECRET", mode = "", delivery = "")
        val ephemeralReq = PendingRequest(item = "API_KEY", mode = "write", delivery = Delivery.EPHEMERAL)
        val ephemeralCaseReq = PendingRequest(item = "API_KEY", mode = "write", delivery = " EPHEMERAL ")
        val signReq = PendingRequest(item = "ssh-ca", mode = "sign", delivery = "")
        val listReq = PendingRequest(item = ReservedItem.LIST, mode = "write", delivery = "")

        assertTrue(ApprovalPolicy.isDiskWrite(fileReq))
        assertTrue(ApprovalPolicy.isDiskWrite(legacyEmptyReq))
        assertTrue(ApprovalPolicy.isDiskWrite(envKeyReq))
        assertTrue(ApprovalPolicy.isDiskWrite(unknownModeReq))
        assertFalse(ApprovalPolicy.isDiskWrite(ephemeralReq))
        assertFalse(ApprovalPolicy.isDiskWrite(ephemeralCaseReq))
        assertFalse(ApprovalPolicy.isDiskWrite(signReq))
        assertFalse(ApprovalPolicy.isDiskWrite(listReq))
    }

    @Test
    fun brokerPendingJsonParsingIsFailClosedForMalformedDeliveryFields() {
        val raw = """
            [
              {"request_id":"r-missing","item":"K1","mode":"write","target":"/a/.env"},
              {"request_id":"r-null","item":"K2","mode":"write","delivery":null,"target":"/b/.env"},
              {"request_id":"r-num","item":"K3","mode":"write","delivery":123,"target":"/c/.env"},
              {"request_id":"r-bool","item":"K4","mode":"write","delivery":true,"target":"/d/.env"},
              {"request_id":"r-obj","item":"K5","mode":"write","delivery":{"kind":"ephemeral"},"target":"/e/.env"},
              {"request_id":"r-arr","item":"K6","mode":"write","delivery":["ephemeral"],"target":"/f/.env"},
              {"request_id":"r-unknown","item":"K7","mode":"write","delivery":"env_file","target":"/g/.env"},
              {"request_id":"r-file","item":"K8","mode":"write","delivery":"file","lease_ttl":7200,"target":"/h/.env"},
              {"request_id":"r-ephemeral","item":"K9","mode":"write","delivery":"ephemeral","lease_ttl":7200}
            ]
        """.trimIndent()
        val parsed = BrokerClient.parsePendingJson(raw).associateBy { it.request_id }

        listOf("r-missing", "r-null", "r-num", "r-bool", "r-obj", "r-arr", "r-unknown", "r-file").forEach { id ->
            val req = parsed[id]!!
            assertTrue("Expected $id to be fail-closed disk-write", ApprovalPolicy.isDiskWrite(req))
            assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(req))
        }
        val eph = parsed["r-ephemeral"]!!
        assertFalse(ApprovalPolicy.isDiskWrite(eph))
        assertEquals(7200, ApprovalPolicy.effectiveMaxLeaseTtl(eph))
    }

    @Test
    fun diskWriteRequestsNeverAllowLeaseOrAutoApprovalCache() {
        val fileWithLease = PendingRequest(
            item = "WEBHOOK_SECRET",
            mode = "write",
            delivery = Delivery.FILE,
            target = "/srv/app/.env",
            lease_ttl = 7200,
        )
        val legacyWithLease = fileWithLease.copy(delivery = "", lease_ttl = 28800)
        val envWriteWithLease = fileWithLease.copy(delivery = "env_file", lease_ttl = 900)
        val ephemeralWithLease = fileWithLease.copy(delivery = Delivery.EPHEMERAL, target = "", lease_ttl = 7200)

        assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(fileWithLease))
        assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(legacyWithLease))
        assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(envWriteWithLease))
        assertTrue(ApprovalPolicy.leaseOptionsFor(fileWithLease).isEmpty())
        assertEquals(0, ApprovalPolicy.resolveApprovedLeaseTtl(fileWithLease, 7200))

        assertEquals(7200, ApprovalPolicy.effectiveMaxLeaseTtl(ephemeralWithLease))
        assertEquals(listOf(0, 900, 7200), ApprovalPolicy.leaseOptionsFor(ephemeralWithLease).map { it.first })
        assertEquals(900, ApprovalPolicy.resolveApprovedLeaseTtl(ephemeralWithLease, 900))
    }

    @Test
    fun diskWriteRequestsRejectEmptyDeviceCredentialAndPasswordVia() {
        val diskReq = PendingRequest(
            request_id = "req-disk",
            item = "WEBHOOK_SECRET",
            mode = "write",
            delivery = Delivery.FILE,
            target = "/srv/app/.env",
            lease_ttl = 7200,
            selectedLeaseTtl = 7200,
        )
        val ephemeralReq = PendingRequest(
            request_id = "req-eph",
            item = "API_KEY",
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = 7200,
            selectedLeaseTtl = 0,
        )

        assertTrue(ApprovalPolicy.requiresBiometricConfirmation(diskReq))
        assertNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ApprovalPolicy.VIA_BIOMETRIC))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ApprovalPolicy.VIA_PASSWORD))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ApprovalPolicy.VIA_DEVICE_CREDENTIAL))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ApprovalPolicy.VIA_NONE))

        // Orchestration validateApproval checks negative via + card switch + vanished target.
        assertTrue(
            ApprovalPolicy.validateApproval(listOf(diskReq), "req-disk", "req-disk", ApprovalPolicy.VIA_NONE)
                is ApprovalValidation.Rejected,
        )
        assertTrue(
            ApprovalPolicy.validateApproval(listOf(diskReq), "req-disk", "req-disk", ApprovalPolicy.VIA_DEVICE_CREDENTIAL)
                is ApprovalValidation.Rejected,
        )
        assertTrue(
            ApprovalPolicy.validateApproval(listOf(diskReq), "req-disk", "req-disk", ApprovalPolicy.VIA_PASSWORD)
                is ApprovalValidation.Rejected,
        )
        val okDisk = ApprovalPolicy.validateApproval(listOf(diskReq), "req-disk", "req-disk", ApprovalPolicy.VIA_BIOMETRIC)
        assertTrue(okDisk is ApprovalValidation.Allowed)
        assertEquals(0, (okDisk as ApprovalValidation.Allowed).approvedLeaseTtl)

        // Card switch or missing target is always rejected with TargetChanged.
        assertTrue(
            ApprovalPolicy.validateApproval(listOf(diskReq, ephemeralReq), "req-disk", "req-eph", ApprovalPolicy.VIA_BIOMETRIC)
                is ApprovalValidation.TargetChanged,
        )
        assertTrue(
            ApprovalPolicy.validateApproval(listOf(diskReq), "req-disk", "req-gone", ApprovalPolicy.VIA_BIOMETRIC)
                is ApprovalValidation.TargetChanged,
        )

        // Non-disk ephemeral request approved "this time only" allows device_credential, password, or no-lock fallback.
        val okEph = ApprovalPolicy.validateApproval(listOf(ephemeralReq), "req-eph", "req-eph", ApprovalPolicy.VIA_DEVICE_CREDENTIAL)
        assertTrue(okEph is ApprovalValidation.Allowed)
        assertEquals(0, (okEph as ApprovalValidation.Allowed).approvedLeaseTtl)
        // Picking any lease (even a legacy short one) makes it biometric-only.
        val leased = ephemeralReq.copy(selectedLeaseTtl = 900)
        assertTrue(
            ApprovalPolicy.validateApproval(listOf(leased), "req-eph", "req-eph", ApprovalPolicy.VIA_DEVICE_CREDENTIAL)
                is ApprovalValidation.Rejected,
        )
    }

    @Test
    fun batchApprovalIsBlockedWhenBundleCarriesDiskWriteDelivery() {
        val ephemeralBundle = PendingRequest(
            request_id = "req-b-eph",
            item = ReservedItem.BUNDLE,
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = 7200,
        )
        val fileBundle = ephemeralBundle.copy(request_id = "req-b-file", delivery = Delivery.FILE, target = "/srv/app/.env")
        val emptyDeliveryBundle = ephemeralBundle.copy(request_id = "req-b-empty", delivery = "")
        val envFileBundle = ephemeralBundle.copy(request_id = "req-b-env", delivery = "env_file", target = "/srv/app/.env")

        assertTrue(ApprovalPolicy.isBatchAllowed(ephemeralBundle))
        assertNull(ApprovalPolicy.checkApprovalAllowed(ephemeralBundle, ApprovalPolicy.VIA_BIOMETRIC))

        assertFalse(ApprovalPolicy.isBatchAllowed(fileBundle))
        assertFalse(ApprovalPolicy.isBatchAllowed(emptyDeliveryBundle))
        assertFalse(ApprovalPolicy.isBatchAllowed(envFileBundle))

        assertTrue(
            ApprovalPolicy.validateApproval(listOf(fileBundle), "req-b-file", "req-b-file", ApprovalPolicy.VIA_BIOMETRIC)
                is ApprovalValidation.Rejected,
        )
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(fileBundle, ApprovalPolicy.VIA_PASSWORD))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(emptyDeliveryBundle, ApprovalPolicy.VIA_BIOMETRIC))
        assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(fileBundle))
    }

    @Test
    fun resolveBiometricAuthViaDistinguishesBiometricAndDeviceCredential() {
        assertEquals(
            ApprovalPolicy.VIA_BIOMETRIC,
            ApprovalPolicy.resolveBiometricAuthVia(2, typeBiometric = 2, typeDeviceCredential = 1, requireBiometric = false),
        )
        assertEquals(
            ApprovalPolicy.VIA_DEVICE_CREDENTIAL,
            ApprovalPolicy.resolveBiometricAuthVia(1, typeBiometric = 2, typeDeviceCredential = 1, requireBiometric = false),
        )
        assertEquals(
            ApprovalPolicy.VIA_DEVICE_CREDENTIAL,
            ApprovalPolicy.resolveBiometricAuthVia(-1, typeBiometric = 2, typeDeviceCredential = 1, requireBiometric = false),
        )
        // Unknown authentication types must never masquerade as biometric.
        assertEquals(
            ApprovalPolicy.VIA_NONE,
            ApprovalPolicy.resolveBiometricAuthVia(-1, typeBiometric = 2, typeDeviceCredential = 1, requireBiometric = true),
        )
    }

    @Test
    fun diskTargetLabelShowsExplicitPathOrFallback() {
        assertEquals("/srv/app/.env", ApprovalPolicy.diskTargetLabel(" /srv/app/.env "))
        assertEquals("/srv/app/.env#WEBHOOK_SECRET", ApprovalPolicy.diskTargetLabel("/srv/app/.env#WEBHOOK_SECRET"))
        assertTrue(ApprovalPolicy.diskTargetLabel("   ").isNotBlank())
    }

    @Test
    fun revocable30DayLeaseOptionsOnlyAllowedForEphemeralNonFillNonSshRequests() {
        val revocable30d = PendingRequest(
            request_id = "r-30d",
            item = "OPENAI_API_KEY",
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
            leaseMode = LeaseMode.REVOCABLE,
            deviceId = "dev-1",
        )
        assertTrue(ApprovalPolicy.isRevocableLease(revocable30d))
        assertEquals(2592000, ApprovalPolicy.effectiveMaxLeaseTtl(revocable30d))
        assertEquals(2592000, ApprovalPolicy.defaultLeaseTtl(revocable30d))
        val options = ApprovalPolicy.leaseOptionsFor(revocable30d)
        assertEquals(
            listOf(
                0 to "仅这次",
                7200 to "2 小时",
                28800 to "8 小时",
                2592000 to "30 天（仅不落盘）",
            ),
            options,
        )

        // Default selection clamps excessive requested TTL to 2592000.
        val excessive = revocable30d.copy(lease_ttl = 9_999_999)
        assertEquals(2592000, ApprovalPolicy.defaultLeaseTtl(excessive))
        assertEquals(2592000, ApprovalPolicy.resolveApprovedLeaseTtl(excessive, 9_999_999))

        // Shorter requested TTL (e.g. 7 days) is preserved as upper bound & default.
        val sevenDays = revocable30d.copy(lease_ttl = 7 * 86400)
        assertEquals(7 * 86400, ApprovalPolicy.defaultLeaseTtl(sevenDays))
        assertEquals(listOf(0, 7200, 28800, 7 * 86400), ApprovalPolicy.leaseOptionsFor(sevenDays).map { it.first })

        // Legacy non-revocable request remains capped at 8 hours (28800s).
        val legacy = revocable30d.copy(leaseMode = null)
        assertFalse(ApprovalPolicy.isRevocableLease(legacy))
        assertEquals(28800, ApprovalPolicy.effectiveMaxLeaseTtl(legacy))
        assertEquals(listOf(0, 900, 7200, 28800), ApprovalPolicy.leaseOptionsFor(legacy).map { it.first })
    }

    @Test
    fun diskWriteFillSshListGlobalPairingTokenAndNonWriteModeStrictlyForbidRevocableLease() {
        val base = PendingRequest(
            request_id = "r-base",
            item = "API_KEY",
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
            leaseMode = LeaseMode.REVOCABLE,
            deviceId = "dev-1",
        )
        val forbidden = listOf(
            base.copy(delivery = Delivery.FILE, target = "/app/.env"),
            base.copy(delivery = "", target = "/app/.env"),
            base.copy(delivery = "env_file", target = "/app/.env#API_KEY"),
            base.copy(target = "browser-fill:https://example.com"),
            base.copy(target = "fill:https://example.com"),
            base.copy(mode = "sign", target = ""),
            base.copy(mode = "", target = ""),
            base.copy(mode = "read", target = ""),
            base.copy(deviceId = "", target = ""),
            base.copy(deviceId = "   ", target = ""),
            base.copy(item = ReservedItem.LIST, target = ""),
        )
        forbidden.forEach { req ->
            assertFalse("Expected revocable lease forbidden for $req", ApprovalPolicy.isRevocableLease(req))
            assertEquals("Expected max lease 0 for $req", 0, ApprovalPolicy.effectiveMaxLeaseTtl(req))
            assertTrue("Expected empty lease options for $req", ApprovalPolicy.leaseOptionsFor(req).isEmpty())
            assertEquals("Expected resolved lease 0 for $req", 0, ApprovalPolicy.resolveApprovedLeaseTtl(req, 2592000))
        }
    }
}
