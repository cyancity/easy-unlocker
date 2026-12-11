package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.SortLetters
import io.github.cyancity.easyunlocker.data.VaultItem

/** 选条目弹层里搜得到的字段：名字、标题、别名、变量名、用途。 */
internal fun pickerMatches(item: VaultItem, query: String): Boolean {
    val q = query.trim().lowercase()
    if (q.isEmpty()) return true
    val meta = ItemMeta.of(item)
    val hay = listOf(item.name, meta.title, meta.varName, meta.purpose, meta.purposeShort) + item.aliases
    return hay.any { it.lowercase().contains(q) }
}

/**
 * 「放出哪一条」/「用哪条 CA 签」：顶上搜索框，第一行固定是新建入口，下面每行方块 + 名字 + 用途。
 * 选 CA 时能当 CA 的条目带个小标签。
 */
@Composable
fun PickerSheet(
    items: List<VaultItem>,
    forCA: Boolean,
    onAddNew: () -> Unit,
    initialQuery: String = "",
    onChoose: (String) -> Unit,
) {
    val c = Eu.c
    var query by rememberSaveable { mutableStateOf(initialQuery) }
    val shown = remember(items, query) { items.filter { pickerMatches(it, query) } }
    SheetTitle(if (forCA) "用哪条 CA 签" else "放出哪一条")
    if (items.size > 5) {
        PickerSearch(query) { query = it }
        Spacer(Modifier.height(8.dp))
    }
    PickerRow(
        tile = { IconTile(EuIcons.Plus, accent = true) },
        title = "新建一条，存好就选用它",
        titleColor = c.accentText,
        onClick = onAddNew,
    )
    shown.forEach { item ->
        val meta = ItemMeta.of(item)
        val display = ItemMeta.displayName(item)
        val caReady = forCA && (OpenSshKey.parseOrNull(item.note) ?: OpenSshKey.parseOrNull(item.secret)) != null
        Box(Modifier.fillMaxWidth().height(1.dp).background(c.hair))
        PickerRow(
            tile = { CategoryTile(SortLetters.tileGlyph(display), meta.category) },
            title = display,
            sub = meta.listPurpose.ifBlank { if (display != item.name) item.name else "" },
            aliases = item.aliases,
            tag = if (caReady) "可当 CA" else null,
            onClick = { onChoose(item.id) },
        )
    }
    if (shown.isEmpty() && query.isNotBlank()) {
        Text(
            "没找到「${query.trim()}」，可以点上面新建一条。",
            style = Eu.t.body,
            color = c.muted,
            modifier = Modifier.padding(top = 16.dp, start = 4.dp),
        )
    }
}

@Composable
internal fun PickerSearch(value: String, placeholder: String = "搜名字、别名或用途", onChange: (String) -> Unit) {
    val c = Eu.c
    val shape = RoundedCornerShape(50)
    Row(
        Modifier
            .fillMaxWidth()
            .height(EuDimens.field)
            .clip(shape)
            .background(c.field)
            .border(1.dp, c.hair, shape)
            .padding(start = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(EuIcons.Search, null, tint = c.muted, modifier = Modifier.size(20.dp))
        Spacer(Modifier.width(10.dp))
        BasicTextField(
            value = value,
            onValueChange = onChange,
            singleLine = true,
            textStyle = Eu.t.name.copy(fontWeight = FontWeight.Normal, color = c.fg),
            cursorBrush = SolidColor(c.accent),
            modifier = Modifier.weight(1f).semantics { contentDescription = placeholder },
            decorationBox = { inner ->
                Box {
                    if (value.isEmpty()) Text(placeholder, style = Eu.t.name.copy(fontWeight = FontWeight.Normal), color = c.muted, maxLines = 1)
                    inner()
                }
            },
        )
        if (value.isNotEmpty()) EuIconButton(EuIcons.X, "清空搜索", { onChange("") }, tint = c.muted) else Spacer(Modifier.width(14.dp))
    }
}

@Composable
private fun IconTile(icon: ImageVector, accent: Boolean) {
    val c = Eu.c
    Box(
        Modifier.size(EuDimens.tile).clip(RoundedCornerShape(EuDimens.rCtrl)).background(if (accent) c.accentQuiet else c.fgSoft),
        contentAlignment = Alignment.Center,
    ) { Icon(icon, null, tint = if (accent) c.accentText else c.muted, modifier = Modifier.size(22.dp)) }
}

@Composable
private fun PickerRow(
    tile: @Composable () -> Unit,
    title: String,
    onClick: () -> Unit,
    titleColor: Color = Eu.c.fg,
    sub: String = "",
    aliases: List<String> = emptyList(),
    tag: String? = null,
) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.listRow)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 4.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        tile()
        Column(Modifier.weight(1f)) {
            Text(title, style = Eu.t.name, color = titleColor, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (sub.isNotBlank()) Text(sub, style = Eu.t.small, color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (aliases.isNotEmpty()) {
                Text(
                    "别名 ${aliases.joinToString("，")}",
                    style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize),
                    color = c.muted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (tag != null) StatusChip(tag, Tone.Ok)
    }
}

/**
 * 批准页就地新建条目。保存成功后由 ViewModel 把新条目选进发起这张表单的请求卡（requestId 绑定）；
 * 校验或写库失败只把错误留在表单里，不关弹层。
 */
@Composable
fun AddItemSheet(
    requestId: String,
    prefill: String,
    forCA: Boolean,
    error: String,
    onChange: () -> Unit,
    onCancel: () -> Unit,
    onSave: (String, String, String, String) -> Boolean,
) {
    val c = Eu.c
    var name by remember(prefill) { mutableStateOf(prefill) }
    var secret by remember { mutableStateOf("") }
    var note by remember { mutableStateOf("") }
    var showSecret by remember { mutableStateOf(false) }
    SheetTitle(
        "新建一条",
        lead = if (forCA) {
            "这条会当 CA 用：密码或备注里要有一把 OpenSSH ed25519 私钥，可以点下面生成。"
        } else {
            "存好就选给这次请求用，以后在凭据库里也能找到。"
        },
    )
    Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
        EuTextField(
            name,
            { name = it; onChange() },
            label = "名称",
            placeholder = "OPENAI_API_KEY",
            mono = true,
            error = error.ifBlank { null },
        )
        EuTextField(
            secret,
            { secret = it; onChange() },
            label = "密码（短值，token 或密码）",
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
                label = "备注（长文本，可空）",
                placeholder = "SSH 私钥、整段 .env 放这里",
                mono = true,
                multiline = true,
            )
            if (OpenSshKey.looksLikePrivateKey(note)) {
                Text("备注里是一把 SSH 私钥，这条可以当 CA 给 easyGet ssh 签证书。", style = Eu.t.small, color = c.accentText, modifier = Modifier.padding(top = 6.dp))
            } else {
                Text("要当 SSH CA 用的话，可以生成一把私钥填进备注。", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(top = 6.dp))
                EuButton("生成一把 SSH CA 私钥", {
                    note = OpenSshKey.generate().toPem()
                    onChange()
                }, style = BtnStyle.Text, icon = EuIcons.CatKey)
            }
        }
    }
    Spacer(Modifier.height(20.dp))
    EuButton(
        "保存并选用",
        {
            // 保存失败时错误已经在表单里，弹层留着让用户改；成功才关。
            if (onSave(requestId, name, secret, note)) onCancel()
        },
        style = BtnStyle.Primary,
        wide = true,
    )
    Spacer(Modifier.height(10.dp))
    EuButton("取消", onCancel, style = BtnStyle.Soft, wide = true)
}
