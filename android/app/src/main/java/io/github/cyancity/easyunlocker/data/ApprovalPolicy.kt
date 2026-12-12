package io.github.cyancity.easyunlocker.data

sealed class ApprovalValidation {
    data class Allowed(val request: PendingRequest, val approvedLeaseTtl: Int) : ApprovalValidation()
    data class TargetChanged(val reason: String) : ApprovalValidation()
    data class Rejected(val reason: String) : ApprovalValidation()
}

/**
 * Pure security policy for mobile request approvals.
 *
 * Disk-write requests (any secret-releasing write whose delivery is not explicitly "ephemeral",
 * including delivery="file", legacy empty delivery, --write-to, or single-key .env writes)
 * must always require fresh biometric confirmation and can never be leased or batch-approved.
 */
object ApprovalPolicy {
    const val VIA_BIOMETRIC = "biometric"
    const val VIA_DEVICE_CREDENTIAL = "device_credential"
    const val VIA_PASSWORD = "password"
    const val VIA_NONE = ""

    fun isPutRequest(req: PendingRequest): Boolean = req.mode.equals("put", ignoreCase = true)

    fun isDiskWrite(req: PendingRequest): Boolean {
        if (req.mode == "sign" || isPutRequest(req)) return false
        if (ReservedItem.isListRequest(req.item)) return false
        return req.delivery.trim().lowercase() != Delivery.EPHEMERAL
    }

    /** easyGet fill 面向外部网页 DOM，不纳入免认证租约。 */
    fun isFillRequest(req: PendingRequest): Boolean {
        val target = req.target.trim().lowercase()
        return target.startsWith("browser-fill:") || target.startsWith("fill:")
    }

    /** 仅当 mode=="write"、已配对设备(deviceId 非空)、lease_mode=="revocable"、不落盘且非 fill/#items 时允许签发可吊销租约（最高 30 天）。 */
    fun isRevocableLease(req: PendingRequest): Boolean =
        req.mode == "write" &&
            req.deviceId.isNotBlank() &&
            BundleWire.isRevocableMode(req.leaseMode) &&
            !isDiskWrite(req) &&
            !ReservedItem.isListRequest(req.item) &&
            !isFillRequest(req)

    fun effectiveMaxLeaseTtl(req: PendingRequest): Int {
        if (req.mode != "write" || isDiskWrite(req) || ReservedItem.isListRequest(req.item) || isFillRequest(req)) {
            return 0
        }
        if (BundleWire.isRevocableMode(req.leaseMode) && req.deviceId.isBlank()) {
            return 0
        }
        return BundleWire.clampLeaseTtl(req.lease_ttl, req.leaseMode)
    }

    /** 审批卡默认选中的租约时长：revocable 为 min(req.lease_ttl, 2592000)，落盘/fill/ssh 恒为 0。 */
    fun defaultLeaseTtl(req: PendingRequest): Int = effectiveMaxLeaseTtl(req)

    fun leaseOptionsFor(req: PendingRequest): List<Pair<Int, String>> {
        val max = effectiveMaxLeaseTtl(req)
        if (max <= 0) return emptyList()
        return BundleWire.leaseOptionsFor(max, if (isRevocableLease(req)) LeaseMode.REVOCABLE else null)
    }

    fun resolveApprovedLeaseTtl(req: PendingRequest, selectedTtl: Int): Int {
        val maxLease = effectiveMaxLeaseTtl(req)
        if (maxLease <= 0) return 0
        return selectedTtl.coerceIn(0, maxLease)
    }

    fun isBatchAllowed(req: PendingRequest): Boolean =
        ReservedItem.isBundleRequest(req.item) && !isDiskWrite(req)

    /**
     * 这次批准会签出任何租约（30 天可吊销的，或老式最长 8 小时不可吊销的）：之后同类请求免批。
     * 不按新旧区分，否则请求方省掉 lease_mode 就能降级成密码批准。
     */
    fun grantsLease(req: PendingRequest): Boolean =
        resolveApprovedLeaseTtl(req, req.selectedLeaseTtl) > 0

    /** put 覆盖、落盘与一切租约批准：每次都要强生物识别，不能用密码、系统 PIN 或无认证放行。只有「仅这次」才允许兜底。 */
    fun requiresBiometricConfirmation(req: PendingRequest): Boolean = isPutRequest(req) || isDiskWrite(req) || grantsLease(req)

    /** App 里改写已有条目（覆盖值）同样每次要强生物识别；新建不用。 */
    fun checkItemSave(overwriting: Boolean, via: String): String? =
        if (overwriting && via != VIA_BIOMETRIC) "覆盖已有条目每次都必须通过指纹确认" else null

    /**
     * Maps BiometricPrompt authenticationType to an auditable fail-closed via string.
     */
    fun resolveBiometricAuthVia(
        authenticationType: Int,
        typeBiometric: Int,
        typeDeviceCredential: Int,
        requireBiometric: Boolean,
    ): String = when (authenticationType) {
        typeBiometric -> VIA_BIOMETRIC
        typeDeviceCredential -> VIA_DEVICE_CREDENTIAL
        // Unknown authentication types never masquerade as biometric; when
        // biometric is required they fail closed as VIA_NONE.
        else -> if (requireBiometric) VIA_NONE else VIA_DEVICE_CREDENTIAL
    }

    /**
     * Returns null when the approval attempt is allowed, or a user-facing rejection message.
     */
    fun checkApprovalAllowed(req: PendingRequest, via: String): String? {
        if (ReservedItem.isBundleRequest(req.item) && !isBatchAllowed(req)) {
            return "包含落盘标记的请求不允许批量批准，请拒绝或改用单条指纹确认"
        }
        if (requiresBiometricConfirmation(req) && via != VIA_BIOMETRIC) {
            return when {
                isPutRequest(req) -> "覆盖已有条目每次都必须通过指纹确认，不能改用密码批准"
                isDiskWrite(req) -> "落盘请求每次都必须通过指纹确认，不能跳过或改用密码批准"
                else -> "租约批准每次都必须通过指纹确认，不能改用密码；不要租约可把时长选为「仅这次」"
            }
        }
        return null
    }

    /**
     * Combines target-pin verification and policy checks for approval orchestration.
     */
    fun validateApproval(
        currentPending: List<PendingRequest>,
        currentSelectedId: String?,
        expectedRequestId: String,
        via: String,
    ): ApprovalValidation {
        val target = PendingSelection.verifyApprovalTarget(currentPending, currentSelectedId, expectedRequestId)
            ?: return ApprovalValidation.TargetChanged("待批准请求已变化，已重置勾选，请重新核对后再批准")
        checkApprovalAllowed(target, via)?.let { reason ->
            return ApprovalValidation.Rejected(reason)
        }
        return ApprovalValidation.Allowed(target, resolveApprovedLeaseTtl(target, target.selectedLeaseTtl))
    }

    fun diskTargetLabel(target: String): String =
        target.trim().ifBlank { "未提供目标路径（请核对请求）" }
}
