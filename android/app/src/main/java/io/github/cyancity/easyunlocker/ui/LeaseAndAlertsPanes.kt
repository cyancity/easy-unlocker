package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.graphics.vector.ImageVector
import io.github.cyancity.easyunlocker.ItemLeasePrompt
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.deviceDate
import kotlinx.coroutines.delay
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

private val AUDIT_TIME_FMT: DateTimeFormatter = DateTimeFormatter.ofPattern("yyyy-MM-dd HH:mm:ss", Locale.CHINA)
private val AUDIT_SHORT_FMT: DateTimeFormatter = DateTimeFormatter.ofPattern("MM-dd HH:mm", Locale.CHINA)

internal fun formatAuditTimestamp(stamp: String, short: Boolean = false): String {
    val clean = stamp.trim()
    if (clean.isEmpty()) return "--"
    val fmt = if (short) AUDIT_SHORT_FMT else AUDIT_TIME_FMT
    return runCatching { Instant.parse(clean).atZone(ZoneId.systemDefault()).format(fmt) }.getOrDefault(clean)
}

/** 租约到期时间：当天写「今天 20:10」，其他写「1 月 9 日」；认不出就退回原文日期。 */
internal fun leaseExpiry(expiresAt: String, now: Long, zone: ZoneId = ZoneId.systemDefault()): String {
    val at = runCatching { Instant.parse(expiresAt.trim()).atZone(zone) }.getOrNull() ?: return deviceDate(expiresAt)
    val today = Instant.ofEpochMilli(now).atZone(zone).toLocalDate()
    return if (at.toLocalDate() == today) {
        "今天 %02d:%02d".format(at.hour, at.minute)
    } else {
        "${at.monthValue} 月 ${at.dayOfMonth} 日"
    }
}

/** 中文和英文、数字相邻时加一个空格（"吊销 build-runner-02 的全部租约"、"今天 20:10 到期"）。 */
internal fun cjkJoin(vararg parts: String): String = parts.filter { it.isNotEmpty() }.fold("") { acc, part ->
    if (acc.isEmpty()) part else {
        val a = acc.last()
        val b = part.first()
        val latin = { ch: Char -> ch.code < 128 && ch.isLetterOrDigit() }
        if (latin(a) != latin(b) && (latin(a) || latin(b)) && !a.isWhitespace() && !b.isWhitespace()) "$acc $part" else acc + part
    }
}

private fun leaseFieldLabel(lease: ActiveLease): String = when (lease.field.ifBlank { lease.requestedField }) {
    VaultField.NOTE -> "备注"
    VaultField.PASSWORD -> "密码"
    else -> "默认栏"
}

/** 子页面骨架（7.6 末尾的子页写法）：玻璃返回栏（返回 [back]）+ 滚动内容，底部留出手势条和键盘。 */
@Composable
internal fun SubPage(
    back: String,
    title: String,
    onBack: () -> Unit,
    onRefresh: (() -> Unit)? = null,
    backIcon: ImageVector = EuIcons.Left,
    actions: (@Composable RowScope.() -> Unit)? = null,
    bottomPad: Dp = 0.dp,
    content: @Composable ColumnScope.() -> Unit,
) {
    var barH by remember { mutableStateOf(0.dp) }
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    EuPage {
        Column(
            Modifier
                .fillMaxSize()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(top = barH + 12.dp, bottom = maxOf(navBottom + 24.dp, bottomPad + 16.dp))
                .padding(horizontal = EuDimens.page),
            verticalArrangement = Arrangement.spacedBy(12.dp),
            content = content,
        )
        EuAppBar(
            back,
            onBack,
            title = title,
            onHeight = { barH = it },
            backIcon = backIcon,
            actions = actions ?: onRefresh?.let { r -> { EuIconButton(EuIcons.Refresh, "刷新", r) } },
        )
    }
}

@Composable
internal fun Intro(text: String) {
    Text(text, style = Eu.t.body, color = Eu.c.muted, modifier = Modifier.padding(horizontal = 4.dp))
}

@Composable
internal fun CardBox(content: @Composable ColumnScope.() -> Unit) {
    val c = Eu.c
    Column(
        Modifier.fillMaxWidth().euCard(RoundedCornerShape(EuDimens.rCard), c).clip(RoundedCornerShape(EuDimens.rCard)),
        content = content,
    )
}

@Composable
internal fun Hair() {
    Box(Modifier.fillMaxWidth().height(1.dp).background(Eu.c.hair))
}

@Composable
internal fun SkeletonCards() {
    Column(Modifier.semantics { contentDescription = "正在读取" }, verticalArrangement = Arrangement.spacedBy(12.dp)) {
        repeat(2) {
            CardBox {
                Column(Modifier.padding(18.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    SkeletonBar(0.5f, height = 16.dp)
                    SkeletonBar(0.8f)
                    SkeletonBar(0.65f)
                }
            }
        }
    }
}

/**
 * 原地确认：点一下变成 danger 实心「确认…」+ 关闭，[timeoutMs] 内不点自动复原。
 * 吊销这类动作都走它，免得一下点错。
 *
 * [resetKey] 是这次确认针对的目标（租约 id、设备 id、事件 id 之类）：目标一换，确认态就清掉。
 * 在列表里用时外面还要包 `key(目标 id)`，不然 Compose 按位置复用状态，前一行点过的确认态
 * 会落到挪上来的另一行上，点一次就吊销错目标（审查 P1-1）。
 */
@Composable
internal fun InlineConfirm(
    label: String,
    confirmLabel: String,
    onConfirm: () -> Unit,
    modifier: Modifier = Modifier,
    wide: Boolean = false,
    timeoutMs: Long = 5000,
    resetKey: Any? = Unit,
) {
    var armed by remember(resetKey) { mutableStateOf(false) }
    LaunchedEffect(armed, resetKey) {
        if (armed) {
            delay(timeoutMs)
            armed = false
        }
    }
    if (!armed) {
        if (wide) {
            EuButton(label, { armed = true }, modifier, style = BtnStyle.GhostDanger, wide = true)
        } else {
            TextDangerButton(label, modifier) { armed = true }
        }
    } else {
        Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            EuButton(
                confirmLabel,
                {
                    armed = false
                    onConfirm()
                },
                if (wide) Modifier.weight(1f) else Modifier,
                style = BtnStyle.Danger,
                wide = wide,
            )
            EuIconButton(EuIcons.X, "先不$label", { armed = false }, tint = Eu.c.muted)
        }
    }
}

@Composable
private fun TextDangerButton(text: String, modifier: Modifier = Modifier, onClick: () -> Unit) {
    Box(
        modifier
            .heightIn(min = EuDimens.touch)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 10.dp),
        contentAlignment = Alignment.Center,
    ) { Text(text, style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = Eu.c.dangerText) }
}

// ---------- 已授权租约（7.8） ----------

@Composable
fun LeasesPane(
    state: UiState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onRevokeSingle: (String) -> Unit,
    onRevokeDevice: (String) -> Unit,
    onRevokeAll: () -> Unit,
    nowOverride: Long? = null,
) {
    val now = nowOverride ?: System.currentTimeMillis()
    val grouped = remember(state.leases) { state.leases.groupBy { it.deviceId.ifBlank { "unknown" } } }
    SubPage("设置", "已授权租约", onBack, onRefresh) {
        Intro("只给不落盘的请求。吊销后网关上的密钥分片立刻销毁，那台机器下次换片就永久失效。")
        when {
            state.leasesLoading && state.leases.isEmpty() -> SkeletonCards()
            state.leasesError.isNotBlank() && state.leases.isEmpty() -> CardBox {
                EmptyState(EuIcons.Offline, "读不到租约", state.leasesError) { EuButton("重试", onRefresh, style = BtnStyle.Primary, icon = EuIcons.Refresh) }
            }
            state.leases.isEmpty() -> CardBox {
                EmptyState(EuIcons.Link, "现在没有免批租约", "批准不落盘的请求时选了时长，这里就会列出来，随时能吊销。")
            }
            else -> {
                grouped.forEach { (deviceId, list) -> key(deviceId) {
                    val label = list.firstOrNull()?.deviceName?.ifBlank { null } ?: if (deviceId == "unknown") "不知道是哪台" else deviceId
                    CardBox {
                        Row(
                            Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 12.dp, bottom = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            Box(Modifier.size(EuDimens.tile).clip(RoundedCornerShape(EuDimens.rCtrl)).background(Eu.c.fgSoft), contentAlignment = Alignment.Center) {
                                Icon(EuIcons.Laptop, null, tint = Eu.c.fg, modifier = Modifier.size(22.dp))
                            }
                            Column(Modifier.weight(1f)) {
                                Text(label, style = Eu.t.name.copy(fontWeight = FontWeight.SemiBold), color = Eu.c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Text("${list.size} 条免批租约", style = Eu.t.small, color = Eu.c.muted)
                            }
                            // 不知道是哪台机器的组不给吊销整机（照旧）。
                            // 这台的租约一变（多了、少了、换了），确认态就清掉，按钮上的条数总是当下的。
                            if (deviceId != "unknown") {
                                InlineConfirm("吊销整机", "确认吊销 ${list.size} 条", { onRevokeDevice(deviceId) }, resetKey = list.map { it.id })
                            }
                        }
                        list.forEach { lease ->
                            key(lease.id) {
                                Hair()
                                LeaseRow(lease, state, now) { onRevokeSingle(lease.id) }
                            }
                        }
                    }
                } }
                InlineConfirm(
                    "全部吊销（${state.leases.size} 条）",
                    "再点一次，吊销全部 ${state.leases.size} 条",
                    onRevokeAll,
                    wide = true,
                    timeoutMs = 3000,
                    resetKey = state.leases.map { it.id },
                )
            }
        }
    }
}

@Composable
private fun LeaseRow(lease: ActiveLease, state: UiState, now: Long, onRevoke: () -> Unit) {
    val c = Eu.c
    val item = state.items.firstOrNull { it.id == lease.vaultItemId }
    val title = item?.let { ItemMeta.displayName(it) } ?: lease.vaultItem.ifBlank { lease.item }
    val remain = lease.remainingLabel(now)
    val expired = remain == "已过期"
    val expiry = leaseExpiry(lease.expiresAt, now)
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(title, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                StatusChip(leaseFieldLabel(lease))
            }
            val storedName = item?.name ?: lease.vaultItem
            if (storedName.isNotBlank() && !storedName.equals(lease.item, ignoreCase = true)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("请求名", style = Eu.t.small, color = c.muted)
                    Text(lease.item, style = Eu.t.mono, color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            Text(
                if (expired || expiry.isBlank()) "$remain，已用 ${lease.useCount} 次" else "$remain，${cjkJoin(expiry, "到期")}，已用 ${lease.useCount} 次",
                style = Eu.t.small,
                color = if (expired) c.warnText else c.muted,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
        InlineConfirm("吊销", "确认", onRevoke, resetKey = lease.id)
    }
}

// ---------- 落盘记录（7.7） ----------

@Composable
fun DiskWritesPane(
    state: UiState,
    onBack: () -> Unit,
    onRefresh: () -> Unit,
    onOpenEvent: (String) -> Unit,
) {
    SubPage("设置", "落盘记录", onBack, onRefresh) {
        Intro("近 7 天各台机器回报的写盘记录，批准后 30 秒没收到回执的会标出来。最多 50 条。")
        when {
            state.diskWritesLoading && state.diskWriteEvents.isEmpty() -> SkeletonCards()
            state.diskWritesError.isNotBlank() && state.diskWriteEvents.isEmpty() -> CardBox {
                EmptyState(EuIcons.Offline, "读不到落盘记录", state.diskWritesError) { EuButton("重试", onRefresh, style = BtnStyle.Primary, icon = EuIcons.Refresh) }
            }
            state.diskWriteEvents.isEmpty() -> CardBox {
                EmptyState(EuIcons.Disk, "近 7 天没有写盘", "批准“写到磁盘”的请求后，这里会留一条记录。")
            }
            else -> CardBox {
                state.diskWriteEvents.forEachIndexed { i, ev ->
                    if (i > 0) Hair()
                    DiskWriteRow(ev) { onOpenEvent(ev.id) }
                }
            }
        }
    }
}

private fun deviceOf(event: DiskWriteEvent): String = event.deviceName.ifBlank { event.deviceId.ifBlank { "不知道是哪台" } }

@Composable
private fun DiskWriteStatus(event: DiskWriteEvent) {
    if (event.isUnconfirmed) StatusChip("没收到回执", Tone.Warn, icon = EuIcons.Alert) else StatusChip("已落盘", Tone.Ok, icon = EuIcons.Check)
}

@Composable
private fun DiskWriteRow(event: DiskWriteEvent, onClick: () -> Unit) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onClick)
            .padding(start = 16.dp, end = 12.dp, top = 14.dp, bottom = 14.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(event.item, style = Eu.t.name, color = c.fg, modifier = Modifier.weight(1f, fill = false))
                if (event.envKey.isNotBlank() && event.envKey != event.item) {
                    Text(event.envKey, style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize), color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                DiskWriteStatus(event)
                Text(
                    "${deviceOf(event)}，${formatAuditTimestamp(event.writtenAt.ifBlank { event.createdAt }, short = true)}",
                    style = Eu.t.small,
                    color = c.muted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Text(event.path, style = Eu.t.mono, color = c.fg, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        Icon(EuIcons.Right, null, tint = c.muted, modifier = Modifier.padding(top = 2.dp).size(20.dp))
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
    val c = Eu.c
    val event = state.openDiskWriteEvent ?: state.diskWriteEvents.firstOrNull { it.id == state.openDiskWriteEventId }
    val matchedVaultItemId = remember(event, state.items, state.leases) {
        if (event == null) "" else {
            state.leases.firstOrNull { it.item.equals(event.item, ignoreCase = true) && it.vaultItemId.isNotBlank() }?.vaultItemId
                ?: state.items.firstOrNull {
                    it.name.equals(event.item, ignoreCase = true) || it.aliases.any { a -> a.equals(event.item, ignoreCase = true) }
                }?.id.orEmpty()
        }
    }
    SubPage("落盘记录", "落盘详情", onBack) {
        when {
            state.diskWritesLoading && event == null -> SkeletonCards()
            event == null -> CardBox {
                EmptyState(
                    EuIcons.Disk,
                    "读不到这条落盘记录",
                    state.diskWritesError.ifBlank { "可能已经过期，或者现在连不上网关。" },
                ) { EuButton("看全部落盘记录", onOpenList, style = BtnStyle.Soft) }
            }
            else -> {
                if (event.isUnconfirmed) {
                    Notice(
                        Tone.Warn,
                        "批准后 30 秒没收到写盘回执",
                        body = "那台机器可能已经拿到明文，但异常退出或断网了。核查一下，需要的话吊销它的租约。",
                    )
                }
                CardBox {
                    InfoList(
                        buildList {
                            add("机器" to { Text(deviceOf(event), style = Eu.t.body, color = c.fg) })
                            add("凭据" to { Text(event.item, style = Eu.t.body, color = c.fg) })
                            if (event.envKey.isNotBlank()) add("变量名" to { Text(event.envKey, style = Eu.t.mono, color = c.fg) })
                            add("写到" to { Text(event.path.ifBlank { "--" }, style = Eu.t.mono, color = c.fg) })
                            add("写入时间" to { Text(formatAuditTimestamp(event.writtenAt.ifBlank { event.createdAt }), style = Eu.t.body, color = c.fg) })
                            add("批准时间" to { Text(formatAuditTimestamp(event.approvedAt), style = Eu.t.body, color = c.fg) })
                            add("状态" to { DiskWriteStatus(event) })
                        },
                        Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
                    )
                }
                Column(Modifier.fillMaxWidth().padding(top = 4.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    // 不知道是哪台机器时不给吊销整机。
                    if (event.deviceId.isNotBlank()) {
                        InlineConfirm(
                            cjkJoin("吊销", deviceOf(event), "的全部租约"),
                            cjkJoin("确认吊销", deviceOf(event), "的全部租约"),
                            { onRevokeDeviceLeases(event.deviceId) },
                            wide = true,
                            resetKey = event.id to event.deviceId,
                        )
                    }
                    if (matchedVaultItemId.isNotBlank()) {
                        InlineConfirm(
                            "吊销这条凭据的租约",
                            "确认吊销这条凭据的租约",
                            { onRevokeItemLeases(matchedVaultItemId) },
                            wide = true,
                            resetKey = event.id to matchedVaultItemId,
                        )
                    }
                    EuButton("看全部已授权租约", onOpenLeases, style = BtnStyle.Text, wide = true)
                }
            }
        }
    }
}

@Composable
fun RevokeItemLeasesSheet(prompt: ItemLeasePrompt, onRevoke: () -> Unit, onDismiss: () -> Unit) {
    val what = if (prompt.actionLabel == "已删除") "删掉了" else "改过了"
    SheetTitle(
        "吊销关联租约？",
        "“${prompt.itemName}”$what，还有 ${prompt.activeCount} 条免批租约在用它。吊销后，那些机器不能再用旧值。",
    )
    Column(Modifier.fillMaxWidth().padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        EuButton("吊销关联租约（${prompt.activeCount} 条）", onRevoke, style = BtnStyle.Danger, wide = true, height = EuDimens.mainButton)
        EuButton("先不吊销", onDismiss, wide = true, height = EuDimens.mainButton)
    }
}

