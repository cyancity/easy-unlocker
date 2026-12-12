package io.github.cyancity.easyunlocker

import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import io.github.cyancity.easyunlocker.data.BrokerClient
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PairingStore
import io.github.cyancity.easyunlocker.data.VaultWriteEvent
import io.github.cyancity.easyunlocker.data.normalizeGatewayUrl

/**
 * 纯逻辑处理器：分离自 FirebaseMessagingService 以便 JUnit 单测覆盖落盘拉取、匹配与失败兜底。
 */
internal object DiskWritePushHandler {
    private const val FETCH_TIMEOUT_MS = 5000

    fun resolveTargetPairings(gateway: String, pairings: List<Pairing>): List<Pairing> {
        val valid = pairings.filter { it.url.isNotBlank() && it.deviceToken.isNotBlank() }
        val cleanGateway = gateway.trim()
        if (cleanGateway.isEmpty()) return valid
        val norm = normalizeGatewayUrl(cleanGateway)
        return valid.filter { normalizeGatewayUrl(it.url) == norm }
    }

    fun handleDataMessage(
        data: Map<String, String>,
        pairings: List<Pairing>,
        fetchEvent: (Pairing, String) -> DiskWriteEvent?,
        showNotification: (eventId: String, gateway: String, event: DiskWriteEvent?) -> Unit,
    ): Boolean {
        if (data[Notifications.EXTRA_KIND]?.trim() != Notifications.KIND_DISK_WRITE) {
            return false
        }
        val rawEventId = data[Notifications.EXTRA_EVENT_ID].orEmpty()
        val safeEventId = if (BrokerClient.isValidEventId(rawEventId)) rawEventId else ""
        val gateway = data[Notifications.EXTRA_GATEWAY]?.trim().orEmpty()
        var fetched: DiskWriteEvent? = null
        var resolvedGateway = gateway
        if (safeEventId.isNotEmpty()) {
            val targets = resolveTargetPairings(gateway, pairings)
            for (pairing in targets) {
                val ev = runCatching { fetchEvent(pairing, safeEventId) }.getOrNull()
                if (ev != null) {
                    fetched = ev
                    if (resolvedGateway.isBlank()) resolvedGateway = pairing.url
                    break
                }
            }
        }
        runCatching { showNotification(safeEventId, resolvedGateway, fetched) }
        return true
    }

    fun fetchWithTimeout(pairing: Pairing, eventId: String): DiskWriteEvent? =
        BrokerClient(
            brokerUrl = pairing.url,
            deviceToken = pairing.deviceToken,
            connectTimeoutMs = FETCH_TIMEOUT_MS,
            readTimeoutMs = FETCH_TIMEOUT_MS,
        ).diskWriteEvent(eventId)
}

/** kind=vault_write 的后台拉取与本地通知；data-only 推送本身不含任何条目元数据。 */
internal object VaultWritePushHandler {
    private const val FETCH_TIMEOUT_MS = 5000

    fun handleDataMessage(
        data: Map<String, String>,
        pairings: List<Pairing>,
        fetchEvent: (Pairing, String) -> VaultWriteEvent?,
        showNotification: (eventId: String, gateway: String, event: VaultWriteEvent?) -> Unit,
    ): Boolean {
        if (data[Notifications.EXTRA_KIND]?.trim() != Notifications.KIND_VAULT_WRITE) {
            return false
        }
        val rawEventId = data[Notifications.EXTRA_EVENT_ID].orEmpty()
        val safeEventId = if (BrokerClient.isValidEventId(rawEventId)) rawEventId else ""
        val gateway = data[Notifications.EXTRA_GATEWAY]?.trim().orEmpty()
        var fetched: VaultWriteEvent? = null
        var resolvedGateway = gateway
        if (safeEventId.isNotEmpty()) {
            val targets = DiskWritePushHandler.resolveTargetPairings(gateway, pairings)
            for (pairing in targets) {
                val ev = runCatching { fetchEvent(pairing, safeEventId) }.getOrNull()
                if (ev != null) {
                    fetched = ev
                    if (resolvedGateway.isBlank()) resolvedGateway = pairing.url
                    break
                }
            }
        }
        runCatching { showNotification(safeEventId, resolvedGateway, fetched) }
        return true
    }

    fun fetchWithTimeout(pairing: Pairing, eventId: String): VaultWriteEvent? =
        BrokerClient(
            brokerUrl = pairing.url,
            deviceToken = pairing.deviceToken,
            connectTimeoutMs = FETCH_TIMEOUT_MS,
            readTimeoutMs = FETCH_TIMEOUT_MS,
        ).vaultWriteEvent(eventId)
}

/**
 * 处理 data-only 高优先级 FCM 推送（方案 N2：落盘审计通知）。
 *
 * 零敏感元数据经过 Google FCM：消息仅带 kind/event_id/gateway，
 * 后台直接读取 filesDir/pairings.json（无需解锁保险库）拉取事件详情并本地弹通知。
 */
class PushMessagingService : FirebaseMessagingService() {
    override fun onNewToken(token: String) {
        if (token.isBlank()) return
        runCatching {
            val pairings = PairingStore(applicationContext).load()
            pairings.filter { it.url.isNotBlank() && it.deviceToken.isNotBlank() }.forEach { pairing ->
                runCatching {
                    BrokerClient(
                        brokerUrl = pairing.url,
                        deviceToken = pairing.deviceToken,
                        connectTimeoutMs = 5000,
                        readTimeoutMs = 5000,
                    ).registerPushToken(token)
                }
            }
        }
    }

    override fun onMessageReceived(message: RemoteMessage) {
        runCatching {
            val data = message.data
            if (data.isEmpty()) return
            val pairings = PairingStore(applicationContext).load()
            val handledDisk = DiskWritePushHandler.handleDataMessage(
                data = data,
                pairings = pairings,
                fetchEvent = { pairing, eventId -> DiskWritePushHandler.fetchWithTimeout(pairing, eventId) },
                showNotification = { eventId, gateway, event ->
                    Notifications.showDiskWriteNotification(applicationContext, eventId, gateway, event)
                },
            )
            if (!handledDisk) {
                VaultWritePushHandler.handleDataMessage(
                    data = data,
                    pairings = pairings,
                    fetchEvent = { pairing, eventId -> VaultWritePushHandler.fetchWithTimeout(pairing, eventId) },
                    showNotification = { eventId, gateway, event ->
                        Notifications.showVaultWriteNotification(applicationContext, eventId, gateway, event)
                    },
                )
            }
        }
    }
}
