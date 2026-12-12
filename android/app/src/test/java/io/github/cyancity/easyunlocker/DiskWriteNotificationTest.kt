package io.github.cyancity.easyunlocker

import android.app.Notification
import androidx.core.app.NotificationCompat
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.VaultAuthFlow
import io.github.cyancity.easyunlocker.data.VaultWriteEvent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.ZoneOffset

class DiskWriteNotificationTest {

    @Test
    fun clearApprovalNotificationsNeverCancelsDiskWriteChannelOrTag() {
        val active = listOf(
            ActiveNotificationRef(id = 101, tag = null, channelId = Notifications.CHANNEL_ID),
            ActiveNotificationRef(id = 102, tag = "fcm", channelId = null),
            ActiveNotificationRef(id = 201, tag = Notifications.DISK_WRITE_NOTIFICATION_TAG, channelId = Notifications.DISK_WRITE_CHANNEL_ID),
            ActiveNotificationRef(id = 202, tag = null, channelId = Notifications.DISK_WRITE_CHANNEL_ID),
            ActiveNotificationRef(id = 203, tag = Notifications.DISK_WRITE_NOTIFICATION_TAG, channelId = "other"),
            ActiveNotificationRef(id = 301, tag = null, channelId = Notifications.VAULT_WRITE_CHANNEL_ID),
            ActiveNotificationRef(id = 302, tag = Notifications.VAULT_WRITE_NOTIFICATION_TAG, channelId = "other"),
        )
        val toCancel = Notifications.selectApprovalNotificationsToCancel(active)
        assertEquals(listOf(101, 102), toCancel.map { it.id })
    }

    @Test
    fun formatDiskWriteNotificationRendersConfirmedUnconfirmedAndFallback() {
        val confirmed = DiskWriteEvent(
            id = "ev-1",
            requestId = "req-1",
            deviceId = "dev-1",
            deviceName = "prod-web",
            item = "OPENAI_API_KEY",
            path = "/srv/app/.env",
            envKey = "OPENAI_API_KEY",
            status = "confirmed",
            approvedAt = "2026-12-11T08:00:00Z",
            writtenAt = "2026-12-11T08:05:00Z",
            createdAt = "2026-12-11T08:05:00Z",
        )
        val c = Notifications.formatDiskWriteNotification(confirmed, ZoneOffset.UTC)
        assertEquals("凭据已写入磁盘", c.title)
        assertTrue(c.shortText.contains("prod-web"))
        assertTrue(c.shortText.contains("OPENAI_API_KEY [OPENAI_API_KEY]"))
        assertTrue(c.shortText.contains("/srv/app/.env"))
        assertTrue(c.shortText.contains("08:05"))

        val unconfirmed = confirmed.copy(status = "unconfirmed", envKey = "", writtenAt = "")
        val u = Notifications.formatDiskWriteNotification(unconfirmed, ZoneOffset.UTC)
        assertTrue(u.title.contains("未确认"))
        assertTrue(u.bigText.contains("30 秒"))

        val fallback = Notifications.formatDiskWriteNotification(null, ZoneOffset.UTC)
        assertEquals(Notifications.FALLBACK_DISK_WRITE_TITLE, fallback.title)
        assertEquals(Notifications.FALLBACK_DISK_WRITE_BODY, fallback.shortText)
        assertEquals(Notifications.FALLBACK_DISK_WRITE_BODY, fallback.bigText)
    }

    @Test
    fun pushHandlerFetchesMatchingGatewayAndFallsBackSafelyOnFailure() {
        val p1 = Pairing("id-1", "Main", "https://gw1.example.com/", "tok-1")
        val p2 = Pairing("id-2", "Backup", "https://gw2.example.com", "tok-2")
        val sampleEvent = DiskWriteEvent(
            id = "ev-42",
            requestId = "req-42",
            deviceId = "dev-1",
            deviceName = "arm-free",
            item = "API_KEY",
            path = "/srv/app/.env",
            status = "confirmed",
            approvedAt = "2026-12-11T08:00:00Z",
            writtenAt = "2026-12-11T08:00:01Z",
            createdAt = "2026-12-11T08:00:01Z",
        )

        // Non-disk_write push is ignored so existing approval/join notifications are untouched.
        var shownCount = 0
        val ignored = DiskWritePushHandler.handleDataMessage(
            data = mapOf("kind" to "request", "request_id" to "req-1"),
            pairings = listOf(p1, p2),
            fetchEvent = { _, _ -> error("must not fetch") },
            showNotification = { _, _, _ -> shownCount++ },
        )
        assertFalse(ignored)
        assertEquals(0, shownCount)

        // Matching gateway fetches event ONLY from the normalized matching gateway and shows rich notification.
        val queriedUrls = mutableListOf<String>()
        var capturedEvent: DiskWriteEvent? = null
        var capturedEventId = ""
        val handledOk = DiskWritePushHandler.handleDataMessage(
            data = mapOf(
                Notifications.EXTRA_KIND to Notifications.KIND_DISK_WRITE,
                Notifications.EXTRA_EVENT_ID to "ev-42",
                Notifications.EXTRA_GATEWAY to "HTTPS://GW1.EXAMPLE.COM",
            ),
            pairings = listOf(p1, p2),
            fetchEvent = { pairing, eventId ->
                queriedUrls.add(pairing.url)
                assertEquals("ev-42", eventId)
                sampleEvent
            },
            showNotification = { eventId, _, event ->
                capturedEventId = eventId
                capturedEvent = event
            },
        )
        assertTrue(handledOk)
        assertEquals(listOf("https://gw1.example.com/"), queriedUrls)
        assertEquals("ev-42", capturedEventId)
        assertNotNull(capturedEvent)
        assertEquals("arm-free", capturedEvent!!.deviceName)

        // Network failure / exception must never crash and must emit safe fallback notification (event == null).
        var fallbackCalled = false
        var fallbackEvent: DiskWriteEvent? = sampleEvent
        val handledFail = DiskWritePushHandler.handleDataMessage(
            data = mapOf(
                Notifications.EXTRA_KIND to Notifications.KIND_DISK_WRITE,
                Notifications.EXTRA_EVENT_ID to "ev-99",
                Notifications.EXTRA_GATEWAY to "https://gw1.example.com",
            ),
            pairings = listOf(p1),
            fetchEvent = { _, _ -> throw RuntimeException("timeout") },
            showNotification = { _, _, event ->
                fallbackCalled = true
                fallbackEvent = event
            },
        )
        assertTrue(handledFail)
        assertTrue(fallbackCalled)
        assertNull(fallbackEvent)

        // Unknown gateway never leaks event_id to unrelated gateways and still emits fallback notification.
        val leaked = mutableListOf<String>()
        var unknownGatewayFallback = false
        val handledUnknown = DiskWritePushHandler.handleDataMessage(
            data = mapOf(
                Notifications.EXTRA_KIND to Notifications.KIND_DISK_WRITE,
                Notifications.EXTRA_EVENT_ID to "ev-secret",
                Notifications.EXTRA_GATEWAY to "https://unknown.example.com",
            ),
            pairings = listOf(p1, p2),
            fetchEvent = { pairing, _ ->
                leaked.add(pairing.url)
                null
            },
            showNotification = { _, _, event ->
                unknownGatewayFallback = (event == null)
            },
        )
        assertTrue(handledUnknown)
        assertTrue(leaked.isEmpty())
        assertTrue(unknownGatewayFallback)
    }

    @Test
    fun pushHandlerRejectsTraversalOrInvalidEventIdAndDowngradesToGenericReminder() {
        val p1 = Pairing("id-1", "Main", "https://gw1.example.com", "tok-1")
        val badIds = listOf("..", ".", "../admin", "a/b", "ev?foo=1", "%2e%2e", "a".repeat(129))
        badIds.forEach { badId ->
            var fetchCalled = false
            var shownEventId = "sentinel"
            var shownEvent: DiskWriteEvent? = DiskWriteEvent("x", "r", item = "k", path = "/tmp/x")
            val handled = DiskWritePushHandler.handleDataMessage(
                data = mapOf(
                    Notifications.EXTRA_KIND to Notifications.KIND_DISK_WRITE,
                    Notifications.EXTRA_EVENT_ID to badId,
                    Notifications.EXTRA_GATEWAY to "https://gw1.example.com",
                ),
                pairings = listOf(p1),
                fetchEvent = { _, _ ->
                    fetchCalled = true
                    null
                },
                showNotification = { eventId, _, event ->
                    shownEventId = eventId
                    shownEvent = event
                },
            )
            assertTrue(handled)
            assertFalse("Must never fetch for invalid event_id=$badId", fetchCalled)
            assertEquals("Must strip invalid event_id from notification intent", "", shownEventId)
            assertNull("Must downgrade to fallback notification for $badId", shownEvent)
        }
    }

    @Test
    fun diskWriteNotificationUsesPrivateVisibilityAndSanitizedLockscreenPublicVersion() {
        assertEquals(Notification.VISIBILITY_PRIVATE, Notifications.DISK_WRITE_CHANNEL_VISIBILITY)
        assertEquals(NotificationCompat.VISIBILITY_PRIVATE, Notifications.DISK_WRITE_NOTIFICATION_VISIBILITY)
        val pub = Notifications.publicDiskWriteNotificationContent()
        assertEquals("凭据已写入磁盘", pub.title)
        assertEquals("解锁手机查看详情", pub.shortText)
        assertFalse(pub.shortText.contains("/"))
        assertFalse(pub.bigText.contains(".env"))
    }

    @Test
    fun formatVaultWriteNotificationUsesOnlyMetadataAndSafeFallback() {
        val event = VaultWriteEvent(
            id = "vw-1",
            requestId = "req-put-1",
            writerDeviceId = "dev-phone",
            writerDeviceName = "手机批准端",
            item = "OPENAI_API_KEY",
            field = "password",
            action = "added",
            vaultItemId = "item-1",
            vaultRev = 7,
            requesterDeviceId = "dev-agent",
            requesterDeviceName = "arm-free",
            writtenAt = "2026-12-11T08:05:00Z",
            createdAt = "2026-12-11T08:05:01Z",
        )
        val c = Notifications.formatVaultWriteNotification(event, ZoneOffset.UTC)
        assertEquals("新凭据已入库", c.title)
        assertTrue(c.shortText.contains("arm-free"))
        assertTrue(c.shortText.contains("OPENAI_API_KEY"))
        assertTrue(c.bigText.contains("手机批准端"))
        assertTrue(c.bigText.contains("保险库版本：7"))
        assertFalse(c.bigText.contains("secret"))
        assertFalse(c.bigText.contains("value"))

        val fallback = Notifications.formatVaultWriteNotification(null, ZoneOffset.UTC)
        assertEquals(Notifications.FALLBACK_VAULT_WRITE_TITLE, fallback.title)
        assertEquals(Notifications.FALLBACK_VAULT_WRITE_BODY, fallback.shortText)
    }

    @Test
    fun vaultWritePushHandlerFetchesMatchingGatewayAndRejectsInvalidEventId() {
        val p1 = Pairing("id-1", "Main", "https://gw1.example.com/", "tok-1")
        val p2 = Pairing("id-2", "Backup", "https://gw2.example.com", "tok-2")
        val event = VaultWriteEvent(
            id = "vw-42",
            requestId = "req-42",
            item = "OPENAI_API_KEY",
            requesterDeviceName = "arm-free",
        )
        var ignoredShown = 0
        val ignored = VaultWritePushHandler.handleDataMessage(
            data = mapOf("kind" to "request", "request_id" to "req-1"),
            pairings = listOf(p1),
            fetchEvent = { _, _ -> error("must not fetch") },
            showNotification = { _, _, _ -> ignoredShown++ },
        )
        assertFalse(ignored)
        assertEquals(0, ignoredShown)

        val queried = mutableListOf<String>()
        var captured: VaultWriteEvent? = null
        val handled = VaultWritePushHandler.handleDataMessage(
            data = mapOf(
                Notifications.EXTRA_KIND to Notifications.KIND_VAULT_WRITE,
                Notifications.EXTRA_EVENT_ID to "vw-42",
                Notifications.EXTRA_GATEWAY to "HTTPS://GW1.EXAMPLE.COM",
            ),
            pairings = listOf(p1, p2),
            fetchEvent = { pairing, eventId ->
                queried += pairing.url
                assertEquals("vw-42", eventId)
                event
            },
            showNotification = { _, _, ev -> captured = ev },
        )
        assertTrue(handled)
        assertEquals(listOf("https://gw1.example.com/"), queried)
        assertEquals("arm-free", captured?.requesterDeviceName)

        var fetchCalled = false
        var strippedId = "sentinel"
        val invalidHandled = VaultWritePushHandler.handleDataMessage(
            data = mapOf(
                Notifications.EXTRA_KIND to Notifications.KIND_VAULT_WRITE,
                Notifications.EXTRA_EVENT_ID to "../bad",
                Notifications.EXTRA_GATEWAY to "https://gw1.example.com",
            ),
            pairings = listOf(p1),
            fetchEvent = { _, _ ->
                fetchCalled = true
                null
            },
            showNotification = { eventId, _, _ -> strippedId = eventId },
        )
        assertTrue(invalidHandled)
        assertFalse(fetchCalled)
        assertEquals("", strippedId)
    }

    @Test
    fun vaultWriteNotificationUsesPrivateVisibilityAndSanitizedLockscreenPublicVersion() {
        assertEquals(Notification.VISIBILITY_PRIVATE, Notifications.VAULT_WRITE_CHANNEL_VISIBILITY)
        assertEquals(NotificationCompat.VISIBILITY_PRIVATE, Notifications.VAULT_WRITE_NOTIFICATION_VISIBILITY)
        val pub = Notifications.publicVaultWriteNotificationContent()
        assertEquals("新凭据已入库", pub.title)
        assertEquals("解锁手机查看详情", pub.shortText)
        assertFalse(pub.bigText.contains("OPENAI"))
    }

    @Test
    fun revokePromptRetentionAndLockGenGuardProtectRetryAndLockedState() {
        val prompt = ItemLeasePrompt(
            vaultItemId = "vid-1",
            itemName = "OPENAI_API_KEY",
            actionLabel = "已修改",
            activeCount = 2,
        )
        // Failure must keep prompt open so user can retry immediately.
        assertEquals(prompt, nextItemLeasePromptAfterRevoke(prompt, clearPrompt = true, succeeded = false))
        // Success with clearPrompt dismisses the prompt.
        assertNull(nextItemLeasePromptAfterRevoke(prompt, clearPrompt = true, succeeded = true))
        // Unrelated revocations do not dismiss the prompt.
        assertEquals(prompt, nextItemLeasePromptAfterRevoke(prompt, clearPrompt = false, succeeded = true))

        // In-flight disk-write detail callback must be dropped when vault is locked or lockGen advanced.
        assertTrue(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = true, startedLockGen = 3, currentLockGen = 3))
        assertFalse(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = false, startedLockGen = 3, currentLockGen = 3))
        assertFalse(VaultAuthFlow.shouldApplyUnlockedUiUpdate(isUnlocked = true, startedLockGen = 3, currentLockGen = 4))
    }
}
