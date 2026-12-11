package io.github.cyancity.easyunlocker.data

/**
 * 待批准队列：加入设备申请在前，其余按到达顺序。一次只展开一张卡（焦点），其余排成一行行。
 *
 * 请求卡展开的永远是 selectedPending 解析出来的那条（[PendingSelection.resolveDisplayedPending]），
 * 批准时 [ApprovalPolicy.validateApproval] 校验的也是它，看到的和批的不会错位。
 */
object PendingQueue {
    sealed interface Entry {
        val key: String
    }

    data class Join(val req: JoinRequest) : Entry {
        override val key: String get() = joinKey(req.id)
    }

    data class Req(val req: PendingRequest) : Entry {
        override val key: String get() = reqKey(req.request_id)
    }

    fun joinKey(id: String) = "join:$id"
    fun reqKey(id: String) = "req:$id"

    fun entries(joins: List<JoinRequest>, live: List<PendingRequest>): List<Entry> =
        joins.map { Join(it) } + live.map { Req(it) }

    /**
     * 展开哪一张：用户点过的加入申请 > 用户点过的请求 > 第一条加入申请 > 当前选中的请求。
     * [focusKey] 指向的条目已经不在了就回到默认。
     */
    fun focus(joins: List<JoinRequest>, live: List<PendingRequest>, selectedId: String?, focusKey: String): Entry? {
        if (focusKey.startsWith("join:")) {
            joins.firstOrNull { joinKey(it.id) == focusKey }?.let { return Join(it) }
        }
        val req = PendingSelection.resolveDisplayedPending(live, selectedId)
        if (focusKey.startsWith("req:") && req != null) return Req(req)
        joins.firstOrNull()?.let { return Join(it) }
        return req?.let { Req(it) }
    }

    data class Next(val pending: List<PendingRequest>, val selected: PendingRequest?)

    /**
     * 拿掉 [doneIds] 之后谁接着展开：用户正看着的那条还在就留着；不然换成下一条还没过期的，
     * 新冒出来的批量请求一律取消勾选，要用户重新核对。
     */
    fun remove(pending: List<PendingRequest>, doneIds: Set<String>, selectedId: String?, nowMillis: Long): Next {
        val left = pending.filterNot { it.request_id in doneIds }
        left.firstOrNull { it.request_id == selectedId }?.let { return Next(left, it) }
        val next = left.firstOrNull { it.remainingSeconds(nowMillis) > 0 }?.let { PendingSelection.resetBundleChecks(it) }
            ?: return Next(left, null)
        return Next(left.map { if (it.request_id == next.request_id) next else it }, next)
    }
}
