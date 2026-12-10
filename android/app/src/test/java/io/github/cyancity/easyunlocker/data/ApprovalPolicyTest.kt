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
        val ephemeralReq = PendingRequest(item = "API_KEY", mode = "write", delivery = Delivery.EPHEMERAL)
        val ephemeralCaseReq = PendingRequest(item = "API_KEY", mode = "write", delivery = " EPHEMERAL ")
        val signReq = PendingRequest(item = "ssh-ca", mode = "sign", delivery = "")
        val listReq = PendingRequest(item = ReservedItem.LIST, mode = "write", delivery = "")

        assertTrue(ApprovalPolicy.isDiskWrite(fileReq))
        assertTrue(ApprovalPolicy.isDiskWrite(legacyEmptyReq))
        assertTrue(ApprovalPolicy.isDiskWrite(envKeyReq))
        assertFalse(ApprovalPolicy.isDiskWrite(ephemeralReq))
        assertFalse(ApprovalPolicy.isDiskWrite(ephemeralCaseReq))
        assertFalse(ApprovalPolicy.isDiskWrite(signReq))
        assertFalse(ApprovalPolicy.isDiskWrite(listReq))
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
    fun diskWriteRequestsAlwaysRequireBiometricAndRejectPasswordOrEmptyVia() {
        val diskReq = PendingRequest(
            item = "WEBHOOK_SECRET",
            mode = "write",
            delivery = Delivery.FILE,
            target = "/srv/app/.env",
        )
        val ephemeralReq = PendingRequest(
            item = "API_KEY",
            mode = "write",
            delivery = Delivery.EPHEMERAL,
        )

        assertTrue(ApprovalPolicy.requiresBiometricConfirmation(diskReq))
        assertNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ApprovalPolicy.VIA_BIOMETRIC))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ApprovalPolicy.VIA_PASSWORD))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(diskReq, ""))

        assertFalse(ApprovalPolicy.requiresBiometricConfirmation(ephemeralReq))
        assertNull(ApprovalPolicy.checkApprovalAllowed(ephemeralReq, ApprovalPolicy.VIA_BIOMETRIC))
        assertNull(ApprovalPolicy.checkApprovalAllowed(ephemeralReq, ApprovalPolicy.VIA_PASSWORD))
    }

    @Test
    fun batchApprovalIsBlockedWhenBundleCarriesDiskWriteDelivery() {
        val ephemeralBundle = PendingRequest(
            item = ReservedItem.BUNDLE,
            mode = "write",
            delivery = Delivery.EPHEMERAL,
            lease_ttl = 7200,
        )
        val fileBundle = ephemeralBundle.copy(delivery = Delivery.FILE, target = "/srv/app/.env")
        val emptyDeliveryBundle = ephemeralBundle.copy(delivery = "")
        val envFileBundle = ephemeralBundle.copy(delivery = "env_file", target = "/srv/app/.env")

        assertTrue(ApprovalPolicy.isBatchAllowed(ephemeralBundle))
        assertNull(ApprovalPolicy.checkApprovalAllowed(ephemeralBundle, ApprovalPolicy.VIA_BIOMETRIC))

        assertFalse(ApprovalPolicy.isBatchAllowed(fileBundle))
        assertFalse(ApprovalPolicy.isBatchAllowed(emptyDeliveryBundle))
        assertFalse(ApprovalPolicy.isBatchAllowed(envFileBundle))

        assertNotNull(ApprovalPolicy.checkApprovalAllowed(fileBundle, ApprovalPolicy.VIA_BIOMETRIC))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(fileBundle, ApprovalPolicy.VIA_PASSWORD))
        assertNotNull(ApprovalPolicy.checkApprovalAllowed(emptyDeliveryBundle, ApprovalPolicy.VIA_BIOMETRIC))
        assertEquals(0, ApprovalPolicy.effectiveMaxLeaseTtl(fileBundle))
    }

    @Test
    fun diskTargetLabelShowsExplicitPathOrFallback() {
        assertEquals("/srv/app/.env", ApprovalPolicy.diskTargetLabel(" /srv/app/.env "))
        assertEquals("/srv/app/.env#WEBHOOK_SECRET", ApprovalPolicy.diskTargetLabel("/srv/app/.env#WEBHOOK_SECRET"))
        assertTrue(ApprovalPolicy.diskTargetLabel("   ").isNotBlank())
    }
}
