package io.github.cyancity.easyunlocker.data

/**
 * Pure security policy for mobile request approvals.
 *
 * Disk-write requests (any secret-releasing write whose delivery is not explicitly "ephemeral",
 * including delivery="file", legacy empty delivery, --write-to, or single-key .env writes)
 * must always require fresh biometric confirmation and can never be leased or batch-approved.
 */
object ApprovalPolicy {
    const val VIA_BIOMETRIC = "biometric"
    const val VIA_PASSWORD = "password"

    fun isDiskWrite(req: PendingRequest): Boolean {
        if (req.mode == "sign") return false
        if (ReservedItem.isListRequest(req.item)) return false
        return req.delivery.trim().lowercase() != Delivery.EPHEMERAL
    }

    fun effectiveMaxLeaseTtl(req: PendingRequest): Int {
        if (isDiskWrite(req) || req.mode == "sign" || ReservedItem.isListRequest(req.item)) {
            return 0
        }
        return BundleWire.clampLeaseTtl(req.lease_ttl)
    }

    fun leaseOptionsFor(req: PendingRequest): List<Pair<Int, String>> =
        BundleWire.leaseOptionsFor(effectiveMaxLeaseTtl(req))

    fun resolveApprovedLeaseTtl(req: PendingRequest, selectedTtl: Int): Int {
        val maxLease = effectiveMaxLeaseTtl(req)
        if (maxLease <= 0) return 0
        return selectedTtl.coerceIn(0, maxLease)
    }

    fun isBatchAllowed(req: PendingRequest): Boolean =
        ReservedItem.isBundleRequest(req.item) && !isDiskWrite(req)

    fun requiresBiometricConfirmation(req: PendingRequest): Boolean = isDiskWrite(req)

    /**
     * Returns null when the approval attempt is allowed, or a user-facing rejection message.
     */
    fun checkApprovalAllowed(req: PendingRequest, via: String): String? {
        if (ReservedItem.isBundleRequest(req.item) && !isBatchAllowed(req)) {
            return "包含落盘标记的请求不允许批量批准，请拒绝或改用单条指纹确认"
        }
        if (requiresBiometricConfirmation(req) && via != VIA_BIOMETRIC) {
            return "落盘请求每次都必须通过指纹确认，不能跳过或改用密码批准"
        }
        return null
    }

    fun diskTargetLabel(target: String): String =
        target.trim().ifBlank { "未提供目标路径（请核对请求）" }
}
