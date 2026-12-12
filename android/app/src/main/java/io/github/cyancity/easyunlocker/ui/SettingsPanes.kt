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
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.HistoryEntry
import io.github.cyancity.easyunlocker.data.ImportOption
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

@Composable
fun ImportPane(
    state: UiState,
    onToggle: (Int) -> Unit,
    onToggleAll: (List<Int>) -> Unit,
    onConfirm: () -> Unit,
    onCancel: () -> Unit,
) {
    var query by remember { mutableStateOf("") }
    val visible = remember(state.importOptions, query) {
        val q = query.trim().lowercase()
        if (q.isEmpty()) {
            state.importOptions
        } else {
            state.importOptions.filter {
                it.name.lowercase().contains(q) || it.username.lowercase().contains(q)
            }
        }
    }
    val visibleIds = visible.map { it.id }
    val allOn = visibleIds.isNotEmpty() && visibleIds.all { it in state.importSelected }
    Box(Modifier.fillMaxSize()) {
        Column(Modifier.fillMaxSize()) {
            AppBar(
                title = "导入 Bitwarden",
                onBack = onCancel,
                backLabel = "取消",
                backIcon = UnlockerIcons.Close,
                trailing = {
                    if (visibleIds.isNotEmpty()) {
                        Box(
                            Modifier
                                .height(Dimens.touch)
                                .clip(RoundedCornerShape(999.dp))
                                .clickable(role = Role.Button, onClick = { onToggleAll(visibleIds) })
                                .padding(horizontal = 12.dp)
                                .focusRing(24.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                if (allOn) "取消全选" else "全选",
                                color = Tokens.accentText,
                                fontSize = 13.sp,
                                fontWeight = W650,
                            )
                        }
                    }
                },
            )
            Column(Modifier.weight(1f).fillMaxWidth().padding(horizontal = Dimens.page)) {
                Text(
                    state.importNotice,
                    color = Tokens.muted,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    modifier = Modifier.padding(bottom = 14.dp),
                )
                Field(query, { query = it }, "搜索", mono = false, placeholder = "条目名或用户名")
                // 底部留出悬浮胶囊的高度，最后一条能滚到按钮上方。
                Column(
                    Modifier
                        .weight(1f)
                        .fillMaxWidth()
                        .verticalScroll(rememberScrollState())
                        .padding(bottom = Dimens.navClearance),
                ) {
                    when {
                        state.importOptions.isEmpty() -> Text("没有可导入的条目。", color = Tokens.muted, fontSize = 13.sp)
                        visible.isEmpty() -> Text("没有匹配的条目。", color = Tokens.muted, fontSize = 13.sp)
                        else -> HairList {
                            visible.forEachIndexed { i, option ->
                                ImportRow(option, option.id in state.importSelected, i == visible.lastIndex) {
                                    onToggle(option.id)
                                }
                            }
                        }
                    }
                }
            }
        }
        Box(
            Modifier
                .align(Alignment.BottomCenter)
                .fillMaxWidth()
                .padding(start = Dimens.page, end = Dimens.page, bottom = 18.dp),
        ) {
            PrimaryButton(
                text = "导入 ${state.importSelected.size} 条",
                enabled = state.importSelected.isNotEmpty(),
                capsule = true,
                onClick = onConfirm,
            )
        }
    }
}

@Composable
private fun ImportRow(option: ImportOption, selected: Boolean, last: Boolean, onToggle: () -> Unit) {
    Row(
        Modifier
            .fillMaxWidth()
            .height(Dimens.listRow)
            .clickable(role = Role.Button, onClick = onToggle)
            .padding(vertical = 12.dp)
            .focusRing(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(
                option.name,
                color = Tokens.fg,
                fontFamily = FontFamily.Monospace,
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (option.username.isNotBlank() && option.username.lowercase() != option.name.lowercase()) {
                Text(
                    option.username,
                    color = Tokens.muted,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 13.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(top = 4.dp),
                )
            }
        }
        if (selected) {
            Icon(UnlockerIcons.Check, contentDescription = null, tint = Tokens.accent, modifier = Modifier.size(18.dp))
        } else {
            Box(Modifier.size(18.dp).clip(CircleShape).border(1.dp, Tokens.borderStrong, CircleShape))
        }
    }
    if (!last) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
}

@Composable
fun HistoryPane(entries: List<HistoryEntry>, onOpen: (String) -> Unit, onBack: () -> Unit) {
    var filter by remember { mutableStateOf("all") }
    val filtered = if (filter == "all") entries else entries.filter { it.decision == filter }
    Column(Modifier.fillMaxSize()) {
        AppBar("批准记录", onBack)
        Row(
            Modifier
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .padding(bottom = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            HistoryFilterPill("全部", filter == "all") { filter = "all" }
            HistoryFilterPill("已放行", filter == "approved") { filter = "approved" }
            HistoryFilterPill("已拒绝", filter == "denied") { filter = "denied" }
            HistoryFilterPill("已超时", filter == "expired") { filter = "expired" }
        }
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState()),
        ) {
            if (entries.isEmpty()) {
                Column(
                    Modifier.fillMaxWidth().padding(top = 48.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    Icon(UnlockerIcons.Bell, contentDescription = null, tint = Tokens.dim, modifier = Modifier.size(30.dp))
                    Text("还没有记录", color = Tokens.fg, fontSize = 20.sp, fontWeight = W650, lineHeight = 28.sp, letterSpacing = 0.sp)
                    Text(
                        "放行、拒绝和超时会留在这台手机上，不上传。",
                        color = Tokens.muted,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                        textAlign = TextAlign.Center,
                    )
                }
            } else {
                if (filtered.isEmpty()) {
                    Text(
                        "这个状态下还没有记录。",
                        color = Tokens.muted,
                        fontSize = 12.sp,
                        modifier = Modifier.padding(top = 14.dp),
                    )
                } else {
                    HairList {
                        filtered.forEachIndexed { i, e ->
                            HistoryRow(e, last = i == filtered.lastIndex, onClick = { onOpen(e.requestId) })
                        }
                    }
                    Text(
                        "放行、拒绝和超时会留在这台手机上，不上传。",
                        color = Tokens.muted,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                        modifier = Modifier.padding(top = 14.dp),
                    )
                }
            }
        }
    }
}

@Composable
private fun HistoryFilterPill(label: String, active: Boolean, onClick: () -> Unit) {
    val shape = RoundedCornerShape(999.dp)
    Box(
        Modifier
            .clip(shape)
            .background(if (active) Tokens.accentQuiet else Tokens.raised)
            .border(1.dp, if (active) Tokens.accent else Tokens.borderStrong, shape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 7.dp)
            .focusRing(999.dp),
    ) {
        Text(
            label,
            color = if (active) Tokens.accentText else Tokens.muted,
            fontFamily = FontFamily.Monospace,
            fontSize = 12.sp,
            fontWeight = W650,
        )
    }
}

@Composable
private fun HistoryRow(entry: HistoryEntry, last: Boolean, onClick: () -> Unit) {
    val whenText = SimpleDateFormat("M月d日 HH:mm", Locale.CHINA).format(Date(entry.at))
    val (label, ok, warn) = when (entry.decision) {
        "approved" -> Triple("已放行", true, false)
        "denied" -> Triple("已拒绝", false, false)
        else -> Triple("已超时", false, true)
    }
    val who = entry.requester.ifBlank { "未知" }
    Row(
        Modifier
            .fillMaxWidth()
            .height(Dimens.listRow)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(vertical = 12.dp)
            .focusRing(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(
                entry.item,
                color = Tokens.fg,
                fontFamily = FontFamily.Monospace,
                fontSize = 16.sp,
                fontWeight = FontWeight.SemiBold,
                letterSpacing = (-0.32).sp,
            )
            Text(
                "$who · $whenText",
                color = Tokens.muted,
                fontFamily = FontFamily.Monospace,
                fontSize = 13.sp,
                modifier = Modifier.padding(top = 4.dp),
            )
        }
        Chip(label, warn = warn, ok = ok)
        Icon(
            UnlockerIcons.Chevron,
            contentDescription = null,
            tint = Tokens.dim,
            modifier = Modifier.padding(start = 6.dp).size(15.dp),
        )
    }
    if (!last) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
}

/** 记录详情（对齐 iOS HistoryDetailView）：请求快照卡 + 处理结果分组列表。 */
@Composable
fun HistoryDetailPane(entry: HistoryEntry, onBack: () -> Unit) {
    val whenText = SimpleDateFormat("M月d日 HH:mm", Locale.CHINA).format(Date(entry.at))
    Column(Modifier.fillMaxSize()) {
        AppBar("记录详情", onBack)
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState())
                .padding(top = 10.dp),
        ) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(Dimens.rCard))
                    .background(Tokens.surface)
                    .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
                    .padding(16.dp),
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(
                        Modifier
                            .size(44.dp)
                            .clip(RoundedCornerShape(12.dp))
                            .background(Tokens.raised),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(UnlockerIcons.Terminal, contentDescription = null, tint = Tokens.muted, modifier = Modifier.size(21.dp))
                    }
                    Column(Modifier.weight(1f).padding(horizontal = 12.dp)) {
                        Text(
                            entry.requester.ifBlank { "未知" },
                            color = Tokens.fg,
                            fontSize = 17.sp,
                            fontWeight = FontWeight.SemiBold,
                        )
                        Text("$whenText 发起", color = Tokens.muted, fontSize = 14.sp, modifier = Modifier.padding(top = 1.dp))
                    }
                    DecisionChip(entry.decision)
                }
                Text(
                    entry.item,
                    color = Tokens.fg,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 24.sp,
                    fontWeight = FontWeight.SemiBold,
                    letterSpacing = (-0.7).sp,
                    modifier = Modifier.padding(top = 18.dp),
                )
                if (entry.purpose.isNotBlank()) {
                    HistoryFieldLabel("用途", Modifier.padding(top = 14.dp))
                    Text(
                        entry.purpose,
                        color = Tokens.fg,
                        fontSize = 14.sp,
                        lineHeight = 21.sp,
                        modifier = Modifier.padding(top = 5.dp),
                    )
                }
                if (entry.commandLine.isNotBlank()) {
                    HistoryFieldLabel("命令", Modifier.padding(top = 14.dp))
                    Box(Modifier.padding(top = 5.dp)) {
                        CommandBlock(entry.commandLine)
                    }
                }
            }
            Text(
                "处理结果",
                color = Tokens.muted,
                fontFamily = FontFamily.Monospace,
                fontSize = 11.sp,
                letterSpacing = 1.1.sp,
                modifier = Modifier.padding(top = 22.dp, bottom = 8.dp),
            )
            HairList {
                HistoryDetailRow("结果", decisionText(entry.decision), decisionColor(entry.decision))
                HistoryDetailRow("批准方式", viaText(entry.via))
                HistoryDetailRow("交付字段", entry.field.ifBlank { "—" })
                HistoryDetailRow("耗时", tookText(entry), last = true)
            }
            Text(
                "这是当时那条请求的完整快照，值本身不留痕。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 14.dp),
            )
        }
    }
}

@Composable
private fun HistoryFieldLabel(label: String, modifier: Modifier = Modifier) {
    Text(
        label,
        color = Tokens.muted,
        fontFamily = FontFamily.Monospace,
        fontSize = 11.sp,
        letterSpacing = 1.1.sp,
        modifier = modifier,
    )
}

@Composable
private fun HistoryDetailRow(label: String, value: String, color: Color = Tokens.muted, last: Boolean = false) {
    Row(
        Modifier.fillMaxWidth().heightIn(min = 48.dp).padding(vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, color = Tokens.fg, fontSize = 15.sp, fontWeight = FontWeight.Medium)
        Spacer(Modifier.weight(1f))
        Text(value, color = color, fontSize = 14.sp, maxLines = 1)
    }
    if (!last) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
}

@Composable
private fun DecisionChip(decision: String) {
    when (decision) {
        "approved" -> Chip("已放行", ok = true)
        "denied" -> Chip("已拒绝")
        else -> Chip("已超时", warn = true)
    }
}

private fun decisionText(decision: String): String = when (decision) {
    "approved" -> "已放行"
    "denied" -> "已拒绝"
    else -> "已超时"
}

@Composable
private fun decisionColor(decision: String): Color = when (decision) {
    "approved" -> Tokens.okText
    "denied" -> Tokens.dangerText
    else -> Tokens.warnText
}

private fun viaText(via: String): String = when (via) {
    "faceid" -> "Face ID"
    "touchid" -> "Touch ID"
    "opticid" -> "Optic ID"
    "biometric" -> "生物识别"
    "password" -> "密码"
    "" -> "—"
    else -> via
}

private fun tookText(entry: HistoryEntry): String {
    if (entry.tookMs <= 0) return "—"
    val s = entry.tookMs / 1000
    return when (entry.decision) {
        "expired" -> "$s 秒无响应"
        "denied" -> "$s 秒后拒绝"
        else -> "$s 秒"
    }
}
