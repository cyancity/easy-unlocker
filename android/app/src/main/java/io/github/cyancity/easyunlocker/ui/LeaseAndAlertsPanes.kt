package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.ItemLeasePrompt
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.deviceDate
import kotlinx.coroutines.delay
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

private val AUDIT_TIME_FMT: DateTimeFormatter = DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm:ss", Locale.CHINA)

private fun formatAuditTimestamp(stamp: String): String {
    val clean = stamp.trim()
    if (clean.isEmpty()) return "—"
    return runCatching { Instant.parse(clean).atZone(ZoneId.systemDefault()).format(AUDIT_TIME_FMT) }.getOrDefault(clean)
}

private fun leaseFieldLabel(lease: ActiveLease): String = when (lease.field.ifBlank { lease.requestedField }) {
    VaultField.NOTE -> "备注"
    VaultField.PASSWORD -> "密码"
    else -> "默认栏"
}

@Composable
private fun MiniActionPill(label: String, danger: Boolean = false, onClick: () -> Unit) {
    val shape = RoundedCornerShape(999.dp)
    Box(
        Modifier
            .clip(shape)
            .background(if (danger) Tokens.dangerQuiet else Tokens.raised)
            .border(1.dp, if (danger) Tokens.danger else Tokens.borderStrong, shape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 6.dp)
            .focusRing(999.dp),
    ) {
        Text(
            label,
            color = if (danger) Tokens.dangerText else Tokens.accentText,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            fontWeight = W650,
        )
    }
}

@Composable
private fun DangerButton(text: String, onClick: () -> Unit) {
    Box(
        Modifier
            .fillMaxWidth()
            .height(Dimens.mainButton)
            .clip(RoundedCornerShape(Dimens.rButton))
            .background(Tokens.danger)
            .clickable(role = Role.Button, onClick = onClick)
            .focusRing(Dimens.rButton),
        contentAlignment = Alignment.Center,
    ) {
        Text(text, color = Tokens.onDanger, fontSize = 16.sp, fontWeight = W650)
    }
}

@Composable
fun LeasesPane(
    state: UiState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onRevokeSingle: (String) -> Unit,
    onRevokeDevice: (String) -> Unit,
    onRevokeAll: () -> Unit,
) {
    var revokeAllArmed by remember { mutableStateOf(false) }
    LaunchedEffect(revokeAllArmed) {
        if (revokeAllArmed) {
            delay(3000)
            revokeAllArmed = false
        }
    }
    val now = System.currentTimeMillis()
    val grouped = remember(state.leases) { state.leases.groupBy { it.deviceId.ifBlank { "unknown" } } }

    Column(Modifier.fillMaxSize()) {
        AppBar("已授权租约", onBack, trailing = { MiniActionPill("刷新", onClick = onRefresh) })
        Column(
            Modifier.weight(1f).fillMaxWidth().padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState()).padding(top = 8.dp, bottom = 20.dp),
        ) {
            Text(
                "仅限不落盘请求。点击吊销会立刻销毁 Broker 侧密钥分片，对应机器下次换片即永久失效。",
                color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp, modifier = Modifier.padding(bottom = 16.dp),
            )
            when {
                state.leasesLoading && state.leases.isEmpty() -> SkeletonBlock(state.brokerUrl.ifBlank { "broker" })
                state.leasesError.isNotBlank() && state.leases.isEmpty() -> {
                    Text(state.leasesError, color = Tokens.dangerText, fontSize = 13.sp, lineHeight = 19.sp)
                    Spacer(Modifier.height(12.dp))
                    QuietButton("重试", onClick = onRefresh)
                }
                state.leases.isEmpty() -> Text(
                    "当前没有活跃的免认证租约。在批准页勾选「30 天（仅不落盘）」等租约后会显示在这里。",
                    color = Tokens.muted, fontSize = 13.sp, lineHeight = 20.sp, modifier = Modifier.padding(top = 20.dp),
                )
                else -> grouped.entries.forEachIndexed { idx, (deviceId, list) ->
                    val deviceLabel = list.firstOrNull()?.deviceName?.ifBlank { deviceId } ?: deviceId
                    Row(
                        Modifier.fillMaxWidth().padding(top = if (idx == 0) 0.dp else 20.dp, bottom = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Column(Modifier.weight(1f)) {
                            Text(
                                deviceLabel,
                                color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                            )
                            Text("${list.size} 条活跃租约", color = Tokens.muted, fontSize = 11.sp)
                        }
                        if (deviceId != "unknown") {
                            MiniActionPill("吊销整机", danger = true) { onRevokeDevice(deviceId) }
                        }
                    }
                    HairList {
                        list.forEachIndexed { i, lease ->
                            LeaseItemRow(lease, now, i == list.lastIndex) { onRevokeSingle(lease.id) }
                        }
                    }
                }
            }
        }
        if (state.leases.isNotEmpty()) {
            ActionsColumn {
                DangerButton(
                    if (revokeAllArmed) "再点一次确认全部吊销（${state.leases.size} 条）" else "全部吊销（${state.leases.size} 条）",
                ) {
                    if (revokeAllArmed) {
                        revokeAllArmed = false
                        onRevokeAll()
                    } else {
                        revokeAllArmed = true
                    }
                }
            }
        }
    }
}

@Composable
private fun LeaseItemRow(lease: ActiveLease, nowMillis: Long, last: Boolean, onRevoke: () -> Unit) {
    val displayItem = lease.vaultItem.ifBlank { lease.item }
    val expiry = deviceDate(lease.expiresAt).ifBlank { lease.expiresAt.take(10) }
    val remain = lease.remainingLabel(nowMillis)
    Row(
        Modifier.fillMaxWidth().padding(vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    displayItem,
                    color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 14.sp, fontWeight = FontWeight.SemiBold,
                    maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false),
                )
                Chip(leaseFieldLabel(lease))
            }
            if (lease.vaultItem.isNotBlank() && lease.vaultItem != lease.item) {
                Text("请求名：${lease.item}", color = Tokens.muted, fontFamily = FontFamily.Monospace, fontSize = 11.sp, modifier = Modifier.padding(top = 2.dp))
            }
            Text(
                "$remain · 到期 $expiry · 已用 ${lease.useCount} 次",
                color = Tokens.muted, fontFamily = FontFamily.Monospace, fontSize = 11.sp, lineHeight = 16.sp,
                modifier = Modifier.padding(top = 4.dp),
            )
        }
        MiniActionPill("吊销", danger = true, onClick = onRevoke)
    }
    if (!last) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
}

@Composable
fun DiskWritesPane(
    state: UiState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onOpenEvent: (String) -> Unit,
) {
    Column(Modifier.fillMaxSize()) {
        AppBar("落盘记录", onBack, trailing = { MiniActionPill("刷新", onClick = onRefresh) })
        Column(
            Modifier.weight(1f).fillMaxWidth().padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState()).padding(top = 8.dp, bottom = 20.dp),
        ) {
            Text(
                "近 7 天内设备回报的凭据写盘记录与 30 秒未确认兜底告警（最多 50 条）。",
                color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp, modifier = Modifier.padding(bottom = 16.dp),
            )
            when {
                state.diskWritesLoading && state.diskWriteEvents.isEmpty() -> SkeletonBlock(state.brokerUrl.ifBlank { "broker" })
                state.diskWritesError.isNotBlank() && state.diskWriteEvents.isEmpty() -> {
                    Text(state.diskWritesError, color = Tokens.dangerText, fontSize = 13.sp, lineHeight = 19.sp)
                    Spacer(Modifier.height(12.dp))
                    QuietButton("重试", onClick = onRefresh)
                }
                state.diskWriteEvents.isEmpty() -> Text("近 7 天没有磁盘写入审计记录。", color = Tokens.muted, fontSize = 13.sp, modifier = Modifier.padding(top = 20.dp))
                else -> Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    state.diskWriteEvents.forEach { ev -> DiskWriteEventCard(ev) { onOpenEvent(ev.id) } }
                }
            }
        }
    }
}

@Composable
private fun DiskWriteEventCard(event: DiskWriteEvent, onClick: () -> Unit) {
    val shape = RoundedCornerShape(Dimens.rCard)
    val itemTitle = if (event.envKey.isNotBlank()) "${event.item} [${event.envKey}]" else event.item
    val device = event.deviceName.ifBlank { event.deviceId.ifBlank { "未知设备" } }
    val time = formatAuditTimestamp(event.writtenAt.ifBlank { event.createdAt })
    Column(
        Modifier.fillMaxWidth().clip(shape).background(Tokens.surface)
            .border(1.dp, if (event.isUnconfirmed) Tokens.warn else Tokens.border, shape)
            .clickable(role = Role.Button, onClick = onClick).padding(14.dp),
    ) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween) {
            Text(
                itemTitle,
                color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650,
                maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f).padding(end = 8.dp),
            )
            Chip(if (event.isUnconfirmed) "未确认告警" else "已落盘", warn = event.isUnconfirmed)
        }
        Text("$device · $time", color = Tokens.muted, fontFamily = FontFamily.Monospace, fontSize = 11.sp, modifier = Modifier.padding(top = 6.dp))
        Text(
            event.path,
            color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 12.sp, lineHeight = 18.sp,
            maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 6.dp),
        )
    }
}

@Composable
fun DiskWriteDetailPane(
    state: UiState,
    onBack: () -> Unit,
    onRevokeDeviceLeases: (String) -> Unit,
    onRevokeItemLeases: (String) -> Unit,
    onOpenLeases: () -> Unit,
    onOpenList: () -> Unit,
) {
    val event = state.openDiskWriteEvent ?: state.diskWriteEvents.firstOrNull { it.id == state.openDiskWriteEventId }
    val matchedVaultItemId = remember(event, state.items, state.leases) {
        if (event == null) "" else {
            state.leases.firstOrNull { it.item.equals(event.item, ignoreCase = true) && it.vaultItemId.isNotBlank() }?.vaultItemId
                ?: state.items.firstOrNull {
                    it.name.equals(event.item, ignoreCase = true) || it.aliases.any { a -> a.equals(event.item, ignoreCase = true) }
                }?.id.orEmpty()
        }
    }

    Column(Modifier.fillMaxSize()) {
        AppBar("落盘详情", onBack)
        Column(
            Modifier.weight(1f).fillMaxWidth().padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState()).padding(top = 10.dp, bottom = 20.dp),
        ) {
            when {
                state.diskWritesLoading && event == null -> SkeletonBlock(state.brokerUrl.ifBlank { "broker" })
                event == null -> {
                    Text(
                        state.diskWritesError.ifBlank { "未能拉取该条落盘详情（可能已过期或网络离线）。" },
                        color = Tokens.warnText, fontSize = 13.sp, lineHeight = 20.sp,
                    )
                    Spacer(Modifier.height(14.dp))
                    QuietButton("查看全部落盘记录", onClick = onOpenList)
                }
                else -> {
                    if (event.isUnconfirmed) {
                        val warnShape = RoundedCornerShape(Dimens.rCard)
                        Column(
                            Modifier.fillMaxWidth().padding(bottom = 14.dp).clip(warnShape)
                                .background(Tokens.warnQuiet).border(1.5.dp, Tokens.warn, warnShape).padding(14.dp),
                        ) {
                            Text("30 秒未确认兜底告警", color = Tokens.warnText, fontSize = 14.sp, fontWeight = W650)
                            Text(
                                "批准后 30 秒内未收到设备写盘回执，设备可能已领取明文但异常退出或被断网。请核查该机器并按需一键吊销租约。",
                                color = Tokens.warnText, fontSize = 12.sp, lineHeight = 18.sp, modifier = Modifier.padding(top = 4.dp),
                            )
                        }
                    }
                    val cardShape = RoundedCornerShape(Dimens.rCard)
                    Column(
                        Modifier.fillMaxWidth().clip(cardShape).background(Tokens.surface)
                            .border(1.dp, Tokens.border, cardShape).padding(16.dp),
                        verticalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        DetailLine("机器", event.deviceName.ifBlank { event.deviceId.ifBlank { "未知设备" } })
                        DetailLine("条目", if (event.envKey.isNotBlank()) "${event.item}（键：${event.envKey}）" else event.item)
                        DetailLine("落盘路径", event.path)
                        DetailLine("写入时间", formatAuditTimestamp(event.writtenAt.ifBlank { event.createdAt }))
                        DetailLine("批准时间", formatAuditTimestamp(event.approvedAt))
                        DetailLine("状态", if (event.isUnconfirmed) "未确认兜底告警" else "设备已确认写入")
                    }
                }
            }
        }
        ActionsColumn {
            if (event != null && event.deviceId.isNotBlank()) {
                DangerButton("一键吊销该设备全部租约") { onRevokeDeviceLeases(event.deviceId) }
                Spacer(Modifier.height(8.dp))
            }
            if (matchedVaultItemId.isNotBlank()) {
                QuietButton("吊销该条目关联租约") { onRevokeItemLeases(matchedVaultItemId) }
                Spacer(Modifier.height(8.dp))
            }
            QuietButton("查看全部已授权租约", onClick = onOpenLeases)
        }
    }
}

@Composable
private fun DetailLine(label: String, value: String) {
    Column(Modifier.fillMaxWidth()) {
        Text(label, color = Tokens.muted, fontFamily = FontFamily.Monospace, fontSize = 11.sp, letterSpacing = 1.sp)
        Text(value.ifBlank { "—" }, color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 14.sp, lineHeight = 20.sp, modifier = Modifier.padding(top = 4.dp))
    }
}

@Composable
fun RevokeItemLeasesSheet(prompt: ItemLeasePrompt, onRevoke: () -> Unit, onDismiss: () -> Unit) {
    Text("吊销关联租约？", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(horizontal = 6.dp))
    Text(
        "「${prompt.itemName}」${prompt.actionLabel}，当前仍有 ${prompt.activeCount} 条免认证租约关联此条目。立即吊销可避免相关设备继续使用旧凭据。",
        color = Tokens.muted, fontSize = 13.sp, lineHeight = 19.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp, bottom = 18.dp),
    )
    DangerButton("一键吊销关联租约（${prompt.activeCount} 条）", onClick = onRevoke)
    Spacer(Modifier.height(10.dp))
    QuietButton("暂不吊销", onClick = onDismiss)
}
