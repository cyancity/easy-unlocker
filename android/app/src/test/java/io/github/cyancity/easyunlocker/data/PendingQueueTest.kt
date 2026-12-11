package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

/** 待批准队列：谁展开、处理完谁接上、批量请求换上来时要重新勾选。 */
class PendingQueueTest {
    private val now = Instant.parse("2026-12-12T06:02:00Z").toEpochMilli()

    private fun req(id: String, inSeconds: Long = 200, rows: List<BundleRowState> = emptyList(), item: String = "K_$id") =
        PendingRequest(
            request_id = id,
            item = item,
            ttl = 300,
            expires_at = Instant.ofEpochMilli(now + inSeconds * 1000).toString(),
            bundleRows = rows,
        )

    private fun join(id: String) = JoinRequest(id, "s$id", "p$id", name = "dev-$id", remoteIp = "1.1.1.1", receivedAt = "", expiresAt = "")

    @Test fun joinsComeFirstByDefault() {
        val f = PendingQueue.focus(listOf(join("j1")), listOf(req("a"), req("b")), "a", "")
        assertTrue(f is PendingQueue.Join)
        assertEquals("join:j1", f!!.key)
    }

    @Test fun tappedRequestWinsOverJoinsAndIsAlwaysTheSelectedOne() {
        val f = PendingQueue.focus(listOf(join("j1")), listOf(req("a"), req("b")), "b", "req:b")
        assertEquals("req:b", f!!.key)
        // 焦点 key 指着 b，但 selectedPending 已经被别处换成了 a：展开的必须是 a（批准校验认的那条）。
        val g = PendingQueue.focus(emptyList(), listOf(req("a"), req("b")), "a", "req:b")
        assertEquals("req:a", g!!.key)
    }

    @Test fun staleJoinFocusFallsBack() {
        val f = PendingQueue.focus(emptyList(), listOf(req("a")), "a", "join:gone")
        assertEquals("req:a", f!!.key)
        assertNull(PendingQueue.focus(emptyList(), emptyList(), null, ""))
    }

    @Test fun afterDecisionNextBundleIsUnchecked() {
        val rows = listOf(BundleRowState("A", "a", checked = true), BundleRowState("B", "b", checked = true))
        val next = PendingQueue.remove(listOf(req("a"), req("b", rows = rows, item = ReservedItem.BUNDLE)), setOf("a"), "a", now)
        assertEquals("b", next.selected!!.request_id)
        assertFalse(next.selected!!.bundleRows.any { it.checked })
        assertEquals(next.selected, next.pending.single())
    }

    @Test fun afterDecisionKeepsWhatTheUserIsLookingAt() {
        val rows = listOf(BundleRowState("A", "a", checked = true))
        val b = req("b", rows = rows, item = ReservedItem.BUNDLE)
        val next = PendingQueue.remove(listOf(req("a"), b, req("c")), setOf("a"), "b", now)
        // 用户已经在看 b（自己勾好的），不能被重置。
        assertEquals(b, next.selected)
    }

    @Test fun afterDecisionSkipsExpiredAndEmptiesCleanly() {
        val next = PendingQueue.remove(listOf(req("a"), req("old", inSeconds = -5), req("c")), setOf("a"), "a", now)
        assertEquals("c", next.selected!!.request_id)
        val none = PendingQueue.remove(listOf(req("a")), setOf("a"), "a", now)
        assertNull(none.selected)
        assertTrue(none.pending.isEmpty())
    }
}
