package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.drawOutline
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.HistoryEntry
import io.github.cyancity.easyunlocker.data.ImportOption
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

// ---------- 批准记录 ----------

private val HISTORY_FILTERS = listOf("all" to "全部", "approved" to "已放行", "denied" to "已拒绝", "expired" to "已超时")

private fun historyWhen(at: Long): String = SimpleDateFormat("M 月 d 日 HH:mm", Locale.CHINA).format(Date(at))

/** 批准方式（7.6 顺手修）：不再直接露 device_credential 这类内部值。 */
internal fun viaText(via: String): String = when (via) {
    "biometric" -> "指纹"
    "device_credential" -> "锁屏密码"
    "password" -> "解锁密码"
    "faceid" -> "Face ID"
    "touchid" -> "Touch ID"
    "opticid" -> "Optic ID"
    "" -> "--"
    else -> via
}

private fun decisionText(decision: String): String = when (decision) {
    "approved" -> "已放行"
    "denied" -> "已拒绝"
    else -> "已超时"
}

@Composable
private fun DecisionChip(decision: String) = when (decision) {
    "approved" -> StatusChip("已放行", Tone.Ok, icon = EuIcons.Check)
    "denied" -> StatusChip("已拒绝", Tone.Danger, icon = EuIcons.X)
    else -> StatusChip("已超时", Tone.Warn, icon = EuIcons.Clock)
}

internal fun tookText(entry: HistoryEntry): String {
    if (entry.tookMs <= 0) return "--"
    val s = entry.tookMs / 1000
    return when (entry.decision) {
        "expired" -> "$s 秒没处理"
        "denied" -> "$s 秒后拒绝"
        else -> "$s 秒"
    }
}

@Composable
fun HistoryPane(entries: List<HistoryEntry>, onOpen: (String) -> Unit, onBack: () -> Unit) {
    var filter by rememberSaveable { mutableIntStateOf(0) }
    val key = HISTORY_FILTERS[filter].first
    val filtered = if (key == "all") entries else entries.filter { it.decision == key }
    SubPage("设置", "批准记录", onBack) {
        Intro("放行、拒绝和超时会留在这台手机上，不上传。值本身不留痕。")
        if (entries.isEmpty()) {
            CardBox { EmptyState(EuIcons.History, "还没有记录", "批准、拒绝或超时一次，这里就会有一条。") }
            return@SubPage
        }
        EuSegmented(HISTORY_FILTERS.map { it.second }, filter, { filter = it }, label = "按结果筛选")
        if (filtered.isEmpty()) {
            CardBox {
                Text("这个结果下还没有记录。", style = Eu.t.body, color = Eu.c.muted, modifier = Modifier.padding(16.dp))
            }
        } else {
            CardBox {
                filtered.forEachIndexed { i, e ->
                    if (i > 0) Hair()
                    HistoryRow(e) { onOpen(e.requestId) }
                }
            }
        }
    }
}

@Composable
private fun HistoryRow(entry: HistoryEntry, onClick: () -> Unit) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .clickable(role = Role.Button, onClick = onClick)
            .padding(start = 16.dp, end = 12.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Text(entry.item, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Row {
                Text(
                    entry.requester.ifBlank { "不知道是哪台" },
                    style = Eu.t.small,
                    color = c.muted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                // 时间不能截：机器名可省，时间整段保留（M09）。
                Text("，${historyWhen(entry.at)}", style = Eu.t.small, color = c.muted, maxLines = 1, softWrap = false)
            }
        }
        DecisionChip(entry.decision)
        Icon(EuIcons.Right, null, tint = c.muted, modifier = Modifier.size(20.dp))
    }
}

/** 记录详情：请求快照卡 + 处理结果。 */
@Composable
fun HistoryDetailPane(entry: HistoryEntry, onBack: () -> Unit) {
    val c = Eu.c
    SubPage("批准记录", "记录详情", onBack) {
        CardBox {
            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Box(Modifier.size(EuDimens.tile).clip(RoundedCornerShape(EuDimens.rCtrl)).background(c.fgSoft), contentAlignment = Alignment.Center) {
                        Icon(EuIcons.Terminal, null, tint = c.fg, modifier = Modifier.size(22.dp))
                    }
                    Column(Modifier.weight(1f)) {
                        Text(entry.requester.ifBlank { "不知道是哪台" }, style = Eu.t.name.copy(fontWeight = FontWeight.SemiBold), color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text("${historyWhen(entry.at)} 发起", style = Eu.t.small, color = c.muted)
                    }
                    DecisionChip(entry.decision)
                }
                Text(entry.item, style = Eu.t.detail, color = c.fg)
                if (entry.purpose.isNotBlank()) {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        SectionLabel("用途")
                        Text(entry.purpose, style = Eu.t.body, color = c.fg)
                    }
                }
                if (entry.commandLine.isNotBlank()) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        SectionLabel("命令")
                        MonoBlock(entry.commandLine)
                    }
                }
            }
        }
        SectionLabel("处理结果", Modifier.padding(start = 4.dp, top = 8.dp))
        CardBox {
            InfoList(
                listOf(
                    "批准方式" to { Text(viaText(entry.via), style = Eu.t.body, color = c.fg) },
                    "交付字段" to { Text(entry.field.ifBlank { "--" }, style = Eu.t.body, color = c.fg) },
                    "耗时" to { Text(tookText(entry), style = Eu.t.body, color = c.fg) },
                ),
                Modifier.padding(horizontal = 16.dp, vertical = 6.dp),
            )
        }
        Text("这是当时那条请求的完整快照，值本身不留痕。", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(horizontal = 4.dp))
    }
}

// ---------- 导入 Bitwarden ----------

internal fun importMatches(option: ImportOption, query: String): Boolean {
    val q = query.trim().lowercase()
    return q.isEmpty() || option.name.lowercase().contains(q) || option.username.lowercase().contains(q)
}

/**
 * 导入 Bitwarden：搜索 + 勾选 + 底部玻璃栏。条目用 LazyColumn 按需组合（审查 P2-6.3）：
 * 导出动辄几百上千条，勾一条只重组那一行。卡片按行切成几段画，看起来还是一张白卡。
 */
@Composable
fun ImportPane(
    state: UiState,
    onToggle: (Int) -> Unit,
    onToggleAll: (List<Int>) -> Unit,
    onConfirm: () -> Unit,
    onCancel: () -> Unit,
) {
    val c = Eu.c
    val density = LocalDensity.current
    var query by remember { mutableStateOf("") }
    val visible = remember(state.importOptions, query) { state.importOptions.filter { importMatches(it, query) } }
    val visibleIds = remember(visible) { visible.map { it.id } }
    val allOn = visibleIds.isNotEmpty() && visibleIds.all { it in state.importSelected }
    val navBottom = with(density) { WindowInsets.navigationBars.getBottom(this).toDp() }
    val footH = EuDimens.mainButton + 24.dp + navBottom
    var barH by remember { mutableStateOf(0.dp) }
    EuPage {
        LazyColumn(
            Modifier.fillMaxSize().imePadding(),
            contentPadding = PaddingValues(start = EuDimens.page, end = EuDimens.page, top = barH + 12.dp, bottom = footH + 16.dp),
        ) {
            if (state.importNotice.isNotBlank()) {
                item(key = "notice") { Box(Modifier.padding(bottom = 12.dp)) { Intro(state.importNotice) } }
            }
            item(key = "search") { Box(Modifier.padding(bottom = 12.dp)) { PickerSearch(query, "搜条目名或用户名") { query = it } } }
            when {
                state.importOptions.isEmpty() -> item(key = "empty") {
                    CardBox { EmptyState(EuIcons.Download, "没有可导入的条目", "这份导出里没有能导进来的登录或备注。") }
                }
                visible.isEmpty() -> item(key = "none") {
                    CardBox {
                        Text("没找到「${query.trim()}」。", style = Eu.t.body, color = c.muted, modifier = Modifier.padding(16.dp))
                    }
                }
                else -> itemsIndexed(visible, key = { _, o -> o.id }) { i, option ->
                    Column(Modifier.fillMaxWidth().cardSlice(first = i == 0, last = i == visible.lastIndex, c)) {
                        if (i > 0) Hair()
                        ImportRow(option, option.id in state.importSelected) { onToggle(option.id) }
                    }
                }
            }
        }
        EuAppBar(
            "取消",
            onCancel,
            title = "导入 Bitwarden",
            onHeight = { barH = it },
            backIcon = EuIcons.X,
            actions = if (visibleIds.isEmpty()) null else {
                { EuButton(if (allOn) "取消全选" else "全选", { onToggleAll(visibleIds) }, style = BtnStyle.Text) }
            },
        )
        val shape = RoundedCornerShape(topStart = EuDimens.rSurface, topEnd = EuDimens.rSurface)
        Box(
            Modifier
                .align(Alignment.BottomCenter)
                .fillMaxWidth()
                .euGlass(shape, GlassKind.Thick, float = true)
                .navigationBarsPadding()
                .padding(start = EuDimens.page, end = EuDimens.page, top = 14.dp, bottom = 10.dp),
        ) {
            EuButton(
                "导入 ${state.importSelected.size} 条",
                onConfirm,
                Modifier.fillMaxWidth(),
                style = BtnStyle.Primary,
                icon = EuIcons.Download,
                wide = true,
                enabled = state.importSelected.isNotEmpty(),
            )
        }
    }
}

/**
 * 白卡切片：第一段带上圆角、最后一段带下圆角，描边只画外沿。中间段的上下边画到裁剪区外面去，
 * 段与段之间只剩 [Hair] 那一条线。
 */
private fun Modifier.cardSlice(first: Boolean, last: Boolean, c: EuColors): Modifier {
    val r = EuDimens.rCard
    val shape = RoundedCornerShape(
        topStart = if (first) r else 0.dp,
        topEnd = if (first) r else 0.dp,
        bottomStart = if (last) r else 0.dp,
        bottomEnd = if (last) r else 0.dp,
    )
    return clip(shape).drawBehind {
        drawOutline(shape.createOutline(size, layoutDirection, this), c.surface)
        val sw = 1.dp.toPx()
        val top = if (first) 0f else -2 * sw
        val bottom = if (last) size.height else size.height + 2 * sw
        val outline = shape.createOutline(Size(size.width, bottom - top), layoutDirection, this)
        translate(top = top) { drawOutline(outline, c.hair, style = Stroke(sw * 2)) }
    }
}

@Composable
private fun ImportRow(option: ImportOption, selected: Boolean, onToggle: () -> Unit) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.settingRow)
            .toggleable(selected, role = Role.Checkbox) { onToggle() }
            .padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Text(option.name, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (option.username.isNotBlank() && !option.username.equals(option.name, ignoreCase = true)) {
                Text(option.username, style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize), color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        CheckMark(selected)
    }
}
