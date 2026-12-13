package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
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
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.SortLetters

/** 条目的更多菜单：编辑 / 改排序首字母 / 删除。 */
@Composable
fun ItemMenuSheet(sortSub: String, onEdit: () -> Unit, onSort: () -> Unit, onDelete: () -> Unit) {
    SheetTitle("条目操作")
    MenuItem(EuIcons.Pencil, "编辑名称、密码、用途和备注", onEdit)
    MenuItem(EuIcons.Sort, "改排序首字母", onSort, sub = sortSub)
    MenuItem(EuIcons.Trash, "删除这条凭据", onDelete, danger = true)
}

/** 菜单里「改排序首字母」的副标题。 */
fun sortLetterSub(meta: ItemMeta, current: Char): String {
    val group = if (current == SortLetters.OTHER) "# 组" else "$current 组"
    return if (meta.sortLetter != null) "现在排在 $group，你手动改的" else "现在排在 $group，按读音自动排"
}

/** 排序首字母：6 列网格，「自动」占两格，再 A 到 Z 和 #；当前项 accentQuiet 底。 */
@Composable
fun SortLetterSheet(manual: Char?, auto: Char, onPick: (Char?) -> Unit) {
    val c = Eu.c
    SheetTitle("排序首字母", "选一个字母，这条就排进那一组。选「自动」就按名字读音排。")
    val cells: List<Pair<Char?, String>> = listOf<Pair<Char?, String>>(null to "自动（$auto）") + SortLetters.ALL.map { it to it.toString() }
    // 自动占两格：按格子宽度算，一行 6 格。
    val rows = mutableListOf<List<Pair<Char?, String>>>()
    var row = mutableListOf<Pair<Char?, String>>()
    var used = 0
    cells.forEach { cell ->
        val span = if (cell.first == null) 2 else 1
        if (used + span > 6) { rows += row; row = mutableListOf(); used = 0 }
        row += cell; used += span
    }
    if (row.isNotEmpty()) rows += row
    Column(Modifier.fillMaxWidth().padding(top = 4.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        rows.forEach { r ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                var span = 0
                r.forEach { (letter, label) ->
                    val w = if (letter == null) 2f else 1f
                    span += w.toInt()
                    val on = letter == manual
                    Box(
                        Modifier
                            .weight(w)
                            .height(EuDimens.touch)
                            .clip(RoundedCornerShape(EuDimens.rCtrl))
                            .background(if (on) c.accentQuiet else c.fgSoft)
                            .clickable(role = Role.RadioButton) { onPick(letter) }
                            .semantics {
                                selected = on
                                contentDescription = if (letter == null) "自动，按读音排在 $auto 组" else groupSpoken(letter)
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            label,
                            style = Eu.t.name.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Medium),
                            color = if (on) c.accentText else c.fg,
                            textAlign = TextAlign.Center,
                        )
                    }
                }
                if (span < 6) Spacer(Modifier.weight((6 - span).toFloat()))
            }
        }
    }
}

/** 删除确认：danger 实心 + 浅底取消。 */
@Composable
fun ConfirmDeleteSheet(name: String, onConfirm: () -> Unit, onCancel: () -> Unit) {
    SheetTitle("删除“$name”？", "删除后撤销不了，只能靠密文备份加恢复码找回。")
    Column(Modifier.fillMaxWidth().padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        EuButton("删除这条凭据", onConfirm, style = BtnStyle.Danger, wide = true, height = EuDimens.mainButton)
        EuButton("取消", onCancel, wide = true, height = EuDimens.mainButton)
    }
}

/** 编辑页的报错挂在哪：名称类挂名称框下；其余（密码备注都空、指纹没过、写盘失败）挂在底部主按钮上方，滚到哪都看得见。 */
internal fun isNameError(error: String): Boolean =
    error.startsWith("给它一个名称") || error.contains("保留名") || error.contains("名称或别名已经存在")

/**
 * 编辑和添加（实现说明 7.4 编辑页）：名称 | 用途 | 密码（遮挡 + 显示切换）| 备注 + 生成 SSH CA 私钥；
 * 玻璃顶栏「取消」，底部玻璃操作栏放主按钮。名称出错在框下行内报，不弹窗。
 */
@Composable
fun EditPane(
    isNew: Boolean,
    initialName: String,
    initialPurpose: String,
    initialSecret: String,
    initialNote: String,
    error: String,
    onChange: () -> Unit,
    onCancel: () -> Unit,
    onSave: (name: String, purpose: String, secret: String, note: String) -> Unit,
) {
    val c = Eu.c
    val density = LocalDensity.current
    var name by remember(initialName) { mutableStateOf(initialName) }
    var purpose by remember(initialPurpose) { mutableStateOf(initialPurpose) }
    var secret by remember(initialSecret) { mutableStateOf(initialSecret) }
    var note by remember(initialNote) { mutableStateOf(initialNote) }
    var showSecret by remember { mutableStateOf(false) }
    var barH by remember { mutableStateOf(0.dp) }
    val nameError = error.takeIf { it.isNotBlank() && isNameError(it) }
    val formError = error.takeIf { it.isNotBlank() && !isNameError(it) }
    // 底部操作栏：按钮 52 + 上下留白 24 + 手势条；有报错时按实际高度量。
    val baseFootH = EuDimens.mainButton + 24.dp + with(density) { WindowInsets.navigationBars.getBottom(this).toDp() }
    var measuredFootH by remember { mutableStateOf(0.dp) }
    val footH = maxOf(baseFootH, measuredFootH)
    Box(Modifier.fillMaxSize().imePadding()) {
        AmbientBackdrop()
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(start = EuDimens.page, end = EuDimens.page, top = barH + 16.dp, bottom = footH + 16.dp),
            verticalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            EuTextField(
                name,
                { name = it; onChange() },
                label = "名称",
                placeholder = "比如 OpenAI 接口密钥",
                hint = "和 easyGet 里的请求名可以不同，审批时手选对齐。",
                error = nameError,
            )
            EuTextField(
                purpose,
                { purpose = it; onChange() },
                label = "用途",
                labelNote = "显示在列表里，可空",
                placeholder = "一句话，比如：Sellerpen 发验证邮件",
                // 和详情页原地改用途一样能写多行；列表只显示第一句。
                multiline = true,
                minHeight = EuDimens.field,
            )
            EuTextField(
                secret,
                { secret = it; onChange() },
                label = "密码",
                labelNote = "短值，token 或密码",
                placeholder = "粘贴 token 或密码",
                mono = true,
                secret = !showSecret,
                trailing = {
                    EuIconButton(
                        if (showSecret) EuIcons.Eyeoff else EuIcons.Eye,
                        if (showSecret) "遮住密码" else "显示密码",
                        { showSecret = !showSecret },
                        tint = c.muted,
                    )
                },
            )
            Column {
                EuTextField(
                    note,
                    { note = it; onChange() },
                    label = "备注",
                    labelNote = "长文本，可空",
                    placeholder = "SSH 私钥、整段 .env 放这里",
                    mono = true,
                    multiline = true,
                )
                if (OpenSshKey.looksLikePrivateKey(note)) {
                    Text(
                        "备注里是一把 SSH 私钥，这条可以当 CA 给 easyGet ssh 签证书。",
                        style = Eu.t.small,
                        color = c.accentText,
                        modifier = Modifier.padding(top = 6.dp),
                    )
                } else {
                    Text("要当 SSH CA 用的话，可以生成一把私钥填进备注。", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(top = 6.dp))
                    EuButton("生成一把 SSH CA 私钥", {
                        note = OpenSshKey.generate().toPem()
                        onChange()
                    }, style = BtnStyle.Text, icon = EuIcons.CatKey)
                }
            }
        }
        EuAppBar(
            backLabel = "取消",
            onBack = onCancel,
            title = if (isNew) "添加凭据" else "编辑凭据",
            onHeight = { barH = it },
        )
        val shape = RoundedCornerShape(topStart = EuDimens.rSurface, topEnd = EuDimens.rSurface)
        Box(
            Modifier
                .align(Alignment.BottomCenter)
                .fillMaxWidth()
                .onSizeChanged { measuredFootH = with(density) { it.height.toDp() } }
                .euGlass(shape, GlassKind.Thick, float = true)
                .navigationBarsPadding()
                .padding(start = EuDimens.page, end = EuDimens.page, top = 14.dp, bottom = 10.dp),
        ) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                if (formError != null) {
                    Row(
                        Modifier.fillMaxWidth().semantics { liveRegion = LiveRegionMode.Polite },
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Icon(EuIcons.Alert, null, tint = c.dangerText, modifier = Modifier.size(18.dp))
                        Text(formError, style = Eu.t.small, color = c.dangerText)
                    }
                }
                EuButton(
                    if (isNew) "保存这条凭据" else "保存修改",
                    { onSave(name, purpose, secret, note) },
                    Modifier.fillMaxWidth(),
                    style = BtnStyle.Primary,
                    icon = EuIcons.Check,
                    wide = true,
                    height = EuDimens.mainButton,
                )
            }
        }
    }
}
