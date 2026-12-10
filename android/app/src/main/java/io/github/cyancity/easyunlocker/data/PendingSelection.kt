package io.github.cyancity.easyunlocker.data

/**
 * Pure selection and target-verification rules for pending approvals.
 *
 * Ensures the request displayed on screen is always identical to the request approved or denied,
 * even when polling returns requests in a different order or the active request disappears mid-interaction.
 */
object PendingSelection {
    /**
     * Resolves the single request to display from [live].
     * Pins [selectedId] as long as it remains in [live] so polling order changes never swap cards.
     */
    fun resolveDisplayedPending(live: List<PendingRequest>, selectedId: String?): PendingRequest? {
        if (live.isEmpty()) return null
        if (!selectedId.isNullOrBlank()) {
            live.firstOrNull { it.request_id == selectedId }?.let { return it }
        }
        return live.first()
    }

    /**
     * Verifies that [expectedRequestId] is still both the active displayed selection and present
     * in [currentPending]. Returns null if the displayed request changed or vanished mid-interaction.
     */
    fun verifyApprovalTarget(
        currentPending: List<PendingRequest>,
        currentSelectedId: String?,
        expectedRequestId: String,
    ): PendingRequest? {
        if (expectedRequestId.isBlank() || currentSelectedId != expectedRequestId) return null
        return currentPending.firstOrNull { it.request_id == expectedRequestId }
    }

    /** Unchecks all bundle rows so a newly surfaced request requires explicit user confirmation. */
    fun resetBundleChecks(req: PendingRequest): PendingRequest {
        if (req.bundleRows.isEmpty()) return req
        return req.copy(bundleRows = req.bundleRows.map { it.copy(checked = false) })
    }
}
