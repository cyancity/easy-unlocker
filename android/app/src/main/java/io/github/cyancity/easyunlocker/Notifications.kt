package io.github.cyancity.easyunlocker

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.RingtoneManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import io.github.cyancity.easyunlocker.data.BrokerClient
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.VaultWriteEvent
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

data class ActiveNotificationRef(
    val id: Int,
    val tag: String?,
    val channelId: String?,
)

data class DiskWriteNotificationContent(
    val title: String,
    val shortText: String,
    val bigText: String,
)

object Notifications {
    const val CHANNEL_ID = "unlock_v2"
    const val DISK_WRITE_CHANNEL_ID = "disk_write_v1"
    const val VAULT_WRITE_CHANNEL_ID = "vault_write_v1"
    const val DISK_WRITE_NOTIFICATION_TAG = "disk_write"
    const val VAULT_WRITE_NOTIFICATION_TAG = "vault_write"

    const val ACTION_OPEN_DISK_WRITE = "OPEN_DISK_WRITE"
    const val ACTION_OPEN_VAULT_WRITE = "OPEN_VAULT_WRITE"
    const val EXTRA_KIND = "kind"
    const val EXTRA_EVENT_ID = "event_id"
    const val EXTRA_GATEWAY = "gateway"
    const val KIND_DISK_WRITE = "disk_write"
    const val KIND_VAULT_WRITE = "vault_write"

    const val FALLBACK_VAULT_WRITE_TITLE = "新凭据已入库"
    const val FALLBACK_VAULT_WRITE_BODY = "有设备写入新的保险库条目，点开查看详情"
    const val PUBLIC_VAULT_WRITE_TITLE = "新凭据已入库"
    const val PUBLIC_VAULT_WRITE_BODY = "解锁手机查看详情"
    const val VAULT_WRITE_CHANNEL_VISIBILITY = Notification.VISIBILITY_PRIVATE
    const val VAULT_WRITE_NOTIFICATION_VISIBILITY = NotificationCompat.VISIBILITY_PRIVATE

    const val FALLBACK_DISK_WRITE_TITLE = "凭据已写入磁盘"
    const val FALLBACK_DISK_WRITE_BODY = "有设备写入磁盘凭据，点开查看详情"
    const val PUBLIC_DISK_WRITE_TITLE = "凭据已写入磁盘"
    const val PUBLIC_DISK_WRITE_BODY = "解锁手机查看详情"
    const val DISK_WRITE_CHANNEL_VISIBILITY = Notification.VISIBILITY_PRIVATE
    const val DISK_WRITE_NOTIFICATION_VISIBILITY = NotificationCompat.VISIBILITY_PRIVATE

    private val TIME_FMT: DateTimeFormatter = DateTimeFormatter.ofPattern("HH:mm", Locale.CHINA)

    /** 仅筛选审批渠道通知（排除 disk_write_v1 渠道与 disk_write 标签），供单测与运行时共用。 */
    internal fun selectApprovalNotificationsToCancel(
        active: List<ActiveNotificationRef>,
    ): List<ActiveNotificationRef> = active.filter { ref ->
        ref.channelId != DISK_WRITE_CHANNEL_ID && ref.channelId != VAULT_WRITE_CHANNEL_ID &&
            ref.tag != DISK_WRITE_NOTIFICATION_TAG && ref.tag != VAULT_WRITE_NOTIFICATION_TAG
    }

    /**
     * 仅清除审批渠道（unlock_v2）的过期通知，绝不误删落盘审计通知（disk_write_v1）。
     */
    fun clearApprovalNotifications(context: Context) {
        val nm = context.getSystemService(NotificationManager::class.java) ?: return
        val active = runCatching {
            nm.activeNotifications.map { sbn ->
                ActiveNotificationRef(
                    id = sbn.id,
                    tag = sbn.tag,
                    channelId = sbn.notification?.channelId,
                )
            }
        }.getOrDefault(emptyList())
        selectApprovalNotificationsToCancel(active).forEach { ref ->
            runCatching { nm.cancel(ref.tag, ref.id) }
        }
    }

    /** 兼容旧调用点：统一收口到只清审批渠道，避免误删落盘审计通知。 */
    fun clearAll(context: Context) = clearApprovalNotifications(context)

    fun ensureChannel(context: Context) {
        if (Build.VERSION.SDK_INT < 26) return
        val nm = context.getSystemService(NotificationManager::class.java) ?: return
        nm.deleteNotificationChannel("unlock")
        val sound = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_NOTIFICATION)
        val audio = AudioAttributes.Builder()
            .setUsage(AudioAttributes.USAGE_NOTIFICATION)
            .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
            .build()
        if (nm.getNotificationChannel(CHANNEL_ID) == null) {
            val approvalChannel = NotificationChannel(CHANNEL_ID, "批准请求", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "Agent 请求批准"
                lockscreenVisibility = Notification.VISIBILITY_PUBLIC
                setShowBadge(true)
                enableLights(true)
                enableVibration(true)
                vibrationPattern = longArrayOf(0, 160, 80, 160)
                setSound(sound, audio)
            }
            nm.createNotificationChannel(approvalChannel)
        }
        if (nm.getNotificationChannel(DISK_WRITE_CHANNEL_ID) == null) {
            val diskWriteChannel = NotificationChannel(
                DISK_WRITE_CHANNEL_ID,
                "落盘审计提醒",
                NotificationManager.IMPORTANCE_HIGH,
            ).apply {
                description = "设备将凭据写入磁盘时的实时审计与未确认兜底告警"
                lockscreenVisibility = DISK_WRITE_CHANNEL_VISIBILITY
                setShowBadge(true)
                enableLights(true)
                enableVibration(true)
                vibrationPattern = longArrayOf(0, 220, 100, 220)
                setSound(sound, audio)
            }
            nm.createNotificationChannel(diskWriteChannel)
        }
        if (nm.getNotificationChannel(VAULT_WRITE_CHANNEL_ID) == null) {
            val vaultWriteChannel = NotificationChannel(
                VAULT_WRITE_CHANNEL_ID,
                "入库审计提醒",
                NotificationManager.IMPORTANCE_HIGH,
            ).apply {
                description = "Agent 新增凭据入库时的实时审计提醒"
                lockscreenVisibility = VAULT_WRITE_CHANNEL_VISIBILITY
                setShowBadge(true)
                enableLights(true)
                enableVibration(true)
                vibrationPattern = longArrayOf(0, 180, 90, 180)
                setSound(sound, audio)
            }
            nm.createNotificationChannel(vaultWriteChannel)
        }
    }

    internal fun formatEventTime(stamp: String, zoneId: ZoneId = ZoneId.systemDefault()): String {
        val text = stamp.trim()
        if (text.isEmpty()) return ""
        return runCatching {
            Instant.parse(text).atZone(zoneId).format(TIME_FMT)
        }.getOrDefault("")
    }

    internal fun formatDiskWriteNotification(
        event: DiskWriteEvent?,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): DiskWriteNotificationContent {
        if (event == null) {
            return DiskWriteNotificationContent(
                title = FALLBACK_DISK_WRITE_TITLE,
                shortText = FALLBACK_DISK_WRITE_BODY,
                bigText = FALLBACK_DISK_WRITE_BODY,
            )
        }
        val device = event.deviceName.ifBlank { event.deviceId.ifBlank { "未知设备" } }
        val itemLabel = if (event.envKey.isNotBlank()) "${event.item} [${event.envKey}]" else event.item
        val time = formatEventTime(event.writtenAt.ifBlank { event.approvedAt.ifBlank { event.createdAt } }, zoneId)
        val timeSuffix = if (time.isNotBlank()) " ($time)" else ""
        return if (event.isUnconfirmed) {
            DiskWriteNotificationContent(
                title = "落盘告警（未确认写盘路径）",
                shortText = "$device · $itemLabel → ${event.path}$timeSuffix",
                bigText = "设备「$device」已领取「$itemLabel」但 30 秒内未回报写盘路径。\n申请路径：${event.path}${if (time.isNotBlank()) "\n时间：$time" else ""}\n点开查看详情或一键吊销该设备租约。",
            )
        } else {
            DiskWriteNotificationContent(
                title = FALLBACK_DISK_WRITE_TITLE,
                shortText = "$device · $itemLabel → ${event.path}$timeSuffix",
                bigText = "设备：$device\n条目：$itemLabel\n路径：${event.path}${if (time.isNotBlank()) "\n时间：$time" else ""}\n点开查看详情或一键吊销相关租约。",
            )
        }
    }

    /** 锁屏脱敏版本：绝不暴露设备名、条目名或文件路径。 */
    internal fun publicDiskWriteNotificationContent(): DiskWriteNotificationContent =
        DiskWriteNotificationContent(
            title = PUBLIC_DISK_WRITE_TITLE,
            shortText = PUBLIC_DISK_WRITE_BODY,
            bigText = PUBLIC_DISK_WRITE_BODY,
        )

    internal fun formatVaultWriteNotification(
        event: VaultWriteEvent?,
        zoneId: ZoneId = ZoneId.systemDefault(),
    ): DiskWriteNotificationContent {
        if (event == null) {
            return DiskWriteNotificationContent(
                title = FALLBACK_VAULT_WRITE_TITLE,
                shortText = FALLBACK_VAULT_WRITE_BODY,
                bigText = FALLBACK_VAULT_WRITE_BODY,
            )
        }
        val requester = event.requesterDeviceName.ifBlank { event.requesterDeviceId.ifBlank { "未知设备" } }
        val writer = event.writerDeviceName.ifBlank { event.writerDeviceId.ifBlank { "未知批准端" } }
        val fieldLabel = if (event.field == VaultField.NOTE) "备注" else "密码"
        val time = formatEventTime(event.writtenAt.ifBlank { event.createdAt }, zoneId)
        val timeSuffix = if (time.isNotBlank()) " ($time)" else ""
        return DiskWriteNotificationContent(
            title = FALLBACK_VAULT_WRITE_TITLE,
            shortText = "$requester · ${event.item}$timeSuffix",
            bigText = "请求设备：$requester\n写入批准端：$writer\n条目：${event.item}\n栏位：$fieldLabel\n保险库版本：${event.vaultRev}${if (time.isNotBlank()) "\n时间：$time" else ""}\n只含元数据；通知和网关都不包含条目值。",
        )
    }

    /** 锁屏脱敏版本：绝不暴露设备名或条目名。 */
    internal fun publicVaultWriteNotificationContent(): DiskWriteNotificationContent =
        DiskWriteNotificationContent(
            title = PUBLIC_VAULT_WRITE_TITLE,
            shortText = PUBLIC_VAULT_WRITE_BODY,
            bigText = PUBLIC_VAULT_WRITE_BODY,
        )

    fun showVaultWriteNotification(
        context: Context,
        eventId: String,
        gateway: String,
        event: VaultWriteEvent?,
    ) {
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            return
        }
        ensureChannel(context)
        val nm = context.getSystemService(NotificationManager::class.java) ?: return
        val safeEventId = if (BrokerClient.isValidEventId(eventId)) eventId else ""
        val content = formatVaultWriteNotification(event)
        val publicContent = publicVaultWriteNotificationContent()
        val notifId = notificationIdForEvent(safeEventId)
        val launchIntent = Intent(context, MainActivity::class.java).apply {
            action = ACTION_OPEN_VAULT_WRITE
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP
            putExtra(EXTRA_KIND, KIND_VAULT_WRITE)
            if (safeEventId.isNotEmpty()) putExtra(EXTRA_EVENT_ID, safeEventId)
            if (gateway.isNotBlank()) putExtra(EXTRA_GATEWAY, gateway)
        }
        val pi = PendingIntent.getActivity(
            context,
            notifId,
            launchIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val publicVersion = NotificationCompat.Builder(context, VAULT_WRITE_CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_unlocker)
            .setContentTitle(publicContent.title)
            .setContentText(publicContent.shortText)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .build()
        val notification = NotificationCompat.Builder(context, VAULT_WRITE_CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_unlocker)
            .setContentTitle(content.title)
            .setContentText(content.shortText)
            .setStyle(NotificationCompat.BigTextStyle().bigText(content.bigText))
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .setVisibility(VAULT_WRITE_NOTIFICATION_VISIBILITY)
            .setPublicVersion(publicVersion)
            .setAutoCancel(true)
            .setContentIntent(pi)
            .build()
        runCatching { nm.notify(VAULT_WRITE_NOTIFICATION_TAG, notifId, notification) }
    }

    internal fun notificationIdForEvent(eventId: String): Int {
        val clean = if (BrokerClient.isValidEventId(eventId)) eventId else ""
        return if (clean.isEmpty()) {
            0x44570000 or ((System.currentTimeMillis() and 0xFFFFL).toInt())
        } else {
            0x44570000 or (clean.hashCode() and 0xFFFF)
        }
    }

    fun showDiskWriteNotification(
        context: Context,
        eventId: String,
        gateway: String,
        event: DiskWriteEvent?,
    ) {
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            return
        }
        ensureChannel(context)
        val nm = context.getSystemService(NotificationManager::class.java) ?: return
        val safeEventId = if (BrokerClient.isValidEventId(eventId)) eventId else ""
        val content = formatDiskWriteNotification(event)
        val publicContent = publicDiskWriteNotificationContent()
        val notifId = notificationIdForEvent(safeEventId)
        val launchIntent = Intent(context, MainActivity::class.java).apply {
            action = ACTION_OPEN_DISK_WRITE
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP
            putExtra(EXTRA_KIND, KIND_DISK_WRITE)
            if (safeEventId.isNotEmpty()) putExtra(EXTRA_EVENT_ID, safeEventId)
            if (gateway.isNotBlank()) putExtra(EXTRA_GATEWAY, gateway)
        }
        val pi = PendingIntent.getActivity(
            context,
            notifId,
            launchIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE,
        )
        val publicVersion = NotificationCompat.Builder(context, DISK_WRITE_CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_unlocker)
            .setContentTitle(publicContent.title)
            .setContentText(publicContent.shortText)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setCategory(NotificationCompat.CATEGORY_ALARM)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
            .build()
        val notification = NotificationCompat.Builder(context, DISK_WRITE_CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_unlocker)
            .setContentTitle(content.title)
            .setContentText(content.shortText)
            .setStyle(NotificationCompat.BigTextStyle().bigText(content.bigText))
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setCategory(NotificationCompat.CATEGORY_ALARM)
            .setVisibility(DISK_WRITE_NOTIFICATION_VISIBILITY)
            .setPublicVersion(publicVersion)
            .setAutoCancel(true)
            .setContentIntent(pi)
            .build()
        runCatching { nm.notify(DISK_WRITE_NOTIFICATION_TAG, notifId, notification) }
    }
}
