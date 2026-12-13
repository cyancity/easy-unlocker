package io.github.cyancity.easyunlocker.ui

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.keyframes
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.error
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.data.CredCategory
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/** 按下缩到 0.97（100ms）；移除动画时不缩。 */
@Composable
fun Modifier.pressScale(interaction: MutableInteractionSource): Modifier {
    val pressed by interaction.collectIsPressedAsState()
    val reduce = LocalReduceMotion.current
    val s by animateFloatAsState(if (pressed && !reduce) 0.97f else 1f, EuMotion.spec(EuMotion.PRESS, reduce), label = "press")
    return graphicsLayer { scaleX = s; scaleY = s }
}

enum class BtnStyle { Primary, Ghost, Soft, Text, Danger, GhostDanger, TextDanger }

/**
 * 按钮。Primary 是每屏唯一的实心主按钮（52 高），其余 48 高。
 * [done] = 复制后原地变「已复制」（okQuiet 底），宽度不变。不传（null）就是没有复制态，
 * 不再按「已复制」占宽；传了才把两个文案叠在一格量宽。读屏只读当前看得见的那个。
 */
@Composable
fun EuButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    style: BtnStyle = BtnStyle.Ghost,
    icon: ImageVector? = null,
    enabled: Boolean = true,
    wide: Boolean = false,
    done: Boolean? = null,
    doneText: String = "已复制",
    height: Dp? = null,
    busy: Boolean = false,
    /** 宽按钮放长文案时可以给 2 行，别截成看不懂的半句（M11）。 */
    maxLines: Int = 1,
) {
    val c = Eu.c
    val isDone = done == true
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val h = height ?: if (style == BtnStyle.Primary) EuDimens.mainButton else EuDimens.button
    val (bg, fg) = when (style) {
        BtnStyle.Primary -> (if (pressed) c.accentPressed else c.accent) to c.onAccent
        BtnStyle.Ghost -> (if (pressed) c.fgSoftPressed else c.fgSoft) to c.fg
        BtnStyle.Soft -> c.accentQuiet to c.accentText
        BtnStyle.Text -> (if (pressed) c.accentQuiet else Color.Transparent) to c.accentText
        BtnStyle.Danger -> c.danger to c.onAccent
        BtnStyle.GhostDanger -> (if (pressed) c.fgSoftPressed else c.fgSoft) to c.dangerText
        BtnStyle.TextDanger -> (if (pressed) c.dangerQuiet else Color.Transparent) to c.dangerText
    }
    val reduce = LocalReduceMotion.current
    val bgA by animateColorAsState(if (isDone) c.okQuiet else bg, EuMotion.spec(EuMotion.FAST, reduce), label = "btn-bg")
    val fgA = if (isDone) c.okText else fg
    val weight = if (style == BtnStyle.Primary || style == BtnStyle.Danger) FontWeight.SemiBold else FontWeight.Medium
    val shape = RoundedCornerShape(EuDimens.rCtrl)
    Box(
        modifier
            .then(if (wide) Modifier.fillMaxWidth() else Modifier)
            .heightIn(min = h)
            .widthIn(min = EuDimens.touch)
            .pressScale(interaction)
            // 禁用、提交中整颗变淡（底、字、转圈一起），不然看着像还能点（复核 M07）。
            .alpha(if (enabled && !busy) 1f else 0.5f)
            .clip(shape)
            .background(bgA)
            .clickable(interaction, indication = null, enabled = enabled && !busy, role = Role.Button, onClick = onClick)
            .padding(horizontal = if (style == BtnStyle.Text || style == BtnStyle.TextDanger) 12.dp else 18.dp),
        contentAlignment = Alignment.Center,
    ) {
        // 两个文案叠在同一格，宽度按长的那个，切换时按钮不跳宽。
        Box(contentAlignment = Alignment.Center) {
            if (busy) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    CircularProgressIndicator(Modifier.size(18.dp), color = fgA, strokeWidth = 2.dp)
                    Text(text, style = Eu.t.name.copy(fontWeight = weight), color = fgA, maxLines = maxLines, overflow = TextOverflow.Ellipsis, textAlign = TextAlign.Center)
                }
                return@Box
            }
            BtnLabel(text, icon, fgA, weight, Modifier.alpha(if (isDone) 0f else 1f).then(if (isDone) Modifier.clearAndSetSemantics { } else Modifier), maxLines)
            if (done != null) {
                BtnLabel(doneText, EuIcons.Check, fgA, weight, Modifier.alpha(if (isDone) 1f else 0f).then(if (isDone) Modifier else Modifier.clearAndSetSemantics { }), maxLines)
            }
        }
    }
}

@Composable
private fun BtnLabel(text: String, icon: ImageVector?, color: Color, weight: FontWeight, modifier: Modifier, maxLines: Int = 1) {
    Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        if (icon != null) Icon(icon, null, tint = color, modifier = Modifier.size(20.dp))
        Text(text, style = Eu.t.name.copy(fontWeight = weight), color = color, maxLines = maxLines, overflow = TextOverflow.Ellipsis, textAlign = TextAlign.Center)
    }
}

/** 48dp 圆形图标按钮。 */
@Composable
fun EuIconButton(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier, tint: Color = Eu.c.fg, enabled: Boolean = true) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    Box(
        modifier
            .size(EuDimens.touch)
            .clip(CircleShape)
            .background(if (pressed) Eu.c.fgSoftPressed else Color.Transparent)
            .clickable(interaction, indication = null, enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics { contentDescription = label }
            .alpha(if (enabled) 1f else 0.5f),
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, tint = tint, modifier = Modifier.size(24.dp))
    }
}

/** 主色圆形图标按钮（凭据库的加号）：本屏唯一主操作。 */
@Composable
fun AccentIconButton(icon: ImageVector, label: String, onClick: () -> Unit, modifier: Modifier = Modifier) {
    val c = Eu.c
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    Box(
        modifier
            .size(EuDimens.touch)
            .pressScale(interaction)
            .clip(CircleShape)
            .background(if (pressed) c.accentPressed else c.accent)
            .clickable(interaction, indication = null, role = Role.Button, onClick = onClick)
            .semantics { contentDescription = label },
        contentAlignment = Alignment.Center,
    ) {
        Icon(icon, null, tint = c.onAccent, modifier = Modifier.size(24.dp))
    }
}

enum class Tone { Neutral, Ok, Warn, Danger, Accent }

private data class ToneColors(val bg: Color, val fg: Color)

@Composable
private fun toneColors(tone: Tone): ToneColors {
    val c = Eu.c
    return when (tone) {
        Tone.Neutral -> ToneColors(c.fgSoft, c.muted)
        Tone.Ok -> ToneColors(c.okQuiet, c.okText)
        Tone.Warn -> ToneColors(c.warnQuiet, c.warnText)
        Tone.Danger -> ToneColors(c.dangerQuiet, c.dangerText)
        Tone.Accent -> ToneColors(c.accentQuiet, c.accentText)
    }
}

/** 状态小标签：28 高全圆，quiet 底 + text 字。 */
@Composable
fun StatusChip(text: String, tone: Tone = Tone.Neutral, icon: ImageVector? = null, modifier: Modifier = Modifier, mono: Boolean = false) {
    val tc = toneColors(tone)
    Row(
        modifier
            .height(28.dp)
            .clip(RoundedCornerShape(50))
            .background(tc.bg)
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (icon != null) Icon(icon, null, tint = tc.fg, modifier = Modifier.size(16.dp))
        Text(text, style = if (mono) Eu.t.mono else Eu.t.small, color = tc.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/**
 * 提示条：icon + 标题（加粗）+ 说明 + 按钮行。按钮用浅底（提示条里的浅底按钮是半透明 surface）。
 * Neutral 的字是 fg，Accent 的字是 fg、图标是 accentText。
 */
@Composable
fun Notice(
    tone: Tone,
    title: String,
    modifier: Modifier = Modifier,
    body: String? = null,
    icon: ImageVector? = when (tone) {
        Tone.Ok -> EuIcons.Check
        Tone.Neutral, Tone.Accent -> EuIcons.Info
        else -> EuIcons.Alert
    },
    actions: (@Composable RowScope.() -> Unit)? = null,
) {
    val c = Eu.c
    val (bg, fg) = when (tone) {
        Tone.Neutral -> c.fgSoft to c.fg
        Tone.Accent -> c.accentQuiet to c.fg
        Tone.Ok -> c.okQuiet to c.okText
        Tone.Warn -> c.warnQuiet to c.warnText
        Tone.Danger -> c.dangerQuiet to c.dangerText
    }
    val iconTint = if (tone == Tone.Accent) c.accentText else fg
    Row(
        modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .background(bg)
            .padding(horizontal = 14.dp, vertical = 12.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (icon != null) Icon(icon, null, tint = iconTint, modifier = Modifier.padding(top = 1.dp).size(22.dp))
        Column(Modifier.weight(1f)) {
            Text(title, style = Eu.t.body.copy(fontWeight = FontWeight.SemiBold), color = fg)
            if (body != null) Text(body, style = Eu.t.body, color = fg)
            if (actions != null) {
                Row(Modifier.padding(top = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp), content = actions)
            }
        }
    }
}

/** 提示条里的浅底按钮：72% surface 底、fg 字，48 高。 */
@Composable
fun NoticeButton(text: String, onClick: () -> Unit, primary: Boolean = false) {
    if (primary) {
        EuButton(text, onClick, style = BtnStyle.Primary, height = EuDimens.button)
        return
    }
    val c = Eu.c
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    Box(
        Modifier
            .height(EuDimens.touch)
            .pressScale(interaction)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .background(if (pressed) c.surface else c.surface.copy(alpha = 0.72f))
            .clickable(interaction, indication = null, role = Role.Button, onClick = onClick)
            .padding(horizontal = 18.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(text, style = Eu.t.name, color = c.fg, maxLines = 1)
    }
}

/** 空状态：一个图标、一句标题、一句说明、最多一个动作。 */
@Composable
fun EmptyState(icon: ImageVector, title: String, body: String, modifier: Modifier = Modifier, action: (@Composable () -> Unit)? = null) {
    val c = Eu.c
    Column(
        modifier.fillMaxWidth().padding(start = 28.dp, end = 28.dp, top = 48.dp, bottom = 32.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Icon(icon, null, tint = c.accentText, modifier = Modifier.size(48.dp))
        Spacer(Modifier.height(14.dp))
        Text(title, style = Eu.t.sub, color = c.fg, textAlign = TextAlign.Center)
        Spacer(Modifier.height(6.dp))
        Text(body, style = Eu.t.body, color = c.muted, textAlign = TextAlign.Center)
        if (action != null) {
            Spacer(Modifier.height(18.dp))
            action()
        }
    }
}

/**
 * 输入框：48 高、16sp、12 圆角；出错时红描边，错误写在下方（不弹窗）。
 * [label] 写在框上方（small 600 muted），[hint] 写在框下方（small muted）。
 */
@Composable
fun EuTextField(
    value: String,
    onChange: (String) -> Unit,
    modifier: Modifier = Modifier,
    label: String? = null,
    /** 跟在标签后面的灰字说明（"短值，token 或密码"）。 */
    labelNote: String? = null,
    placeholder: String = "",
    hint: String? = null,
    error: String? = null,
    mono: Boolean = false,
    secret: Boolean = false,
    multiline: Boolean = false,
    keyboardType: KeyboardType = if (secret) KeyboardType.Password else KeyboardType.Text,
    /** 多行框的最小高：备注 96，单行用途 48 随内容长高。 */
    minHeight: Dp = 96.dp,
    trailing: (@Composable () -> Unit)? = null,
) {
    val c = Eu.c
    val interaction = remember { MutableInteractionSource() }
    val focused by interaction.collectIsFocusedAsState()
    val shape = RoundedCornerShape(EuDimens.rCtrl)
    val hasError = !error.isNullOrBlank()
    val border = when {
        hasError -> c.danger
        focused -> c.accent
        else -> c.hairStrong
    }
    val textStyle = (if (mono) Eu.t.monoLarge else Eu.t.name.copy(fontWeight = FontWeight.Normal)).copy(color = c.fg)
    Column(modifier.fillMaxWidth()) {
        if (label != null) {
            Row(Modifier.padding(bottom = 6.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(label, style = Eu.t.small.copy(fontWeight = FontWeight.Medium), color = c.fg)
                if (labelNote != null) Text(labelNote, style = Eu.t.small, color = c.muted)
            }
        }
        Row(
            Modifier
                .fillMaxWidth()
                .heightIn(min = EuDimens.field)
                .clip(shape)
                .background(c.surface)
                .border(if (focused || hasError) 2.dp else 1.dp, border, shape),
            verticalAlignment = if (multiline) Alignment.Top else Alignment.CenterVertically,
        ) {
            BasicTextField(
                value = value,
                onValueChange = onChange,
                singleLine = !multiline,
                textStyle = textStyle,
                cursorBrush = SolidColor(c.accent),
                visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
                keyboardOptions = KeyboardOptions(keyboardType = keyboardType),
                interactionSource = interaction,
                modifier = Modifier
                    .weight(1f)
                    .then(if (multiline) Modifier.heightIn(min = minHeight, max = 240.dp) else Modifier)
                    .padding(horizontal = 14.dp, vertical = if (multiline) 12.dp else 13.dp)
                    .semantics { if (hasError) error(error.orEmpty()) },
                decorationBox = { inner ->
                    Box {
                        if (value.isEmpty() && placeholder.isNotEmpty()) {
                            Text(placeholder, style = textStyle, color = c.muted, maxLines = if (multiline) 3 else 1, overflow = TextOverflow.Ellipsis)
                        }
                        inner()
                    }
                },
            )
            trailing?.invoke()
        }
        when {
            hasError -> Text(error.orEmpty(), style = Eu.t.small, color = c.dangerText, modifier = Modifier.padding(top = 6.dp))
            hint != null -> Text(hint, style = Eu.t.small, color = c.muted, modifier = Modifier.padding(top = 6.dp))
        }
    }
}

/** M3 Switch 换成我们的颜色（开 = accent，关 = hairStrong 轨道）。 */
@Composable
fun EuSwitch(checked: Boolean, modifier: Modifier = Modifier) {
    val c = Eu.c
    Switch(
        checked = checked,
        onCheckedChange = null,
        modifier = modifier,
        colors = SwitchDefaults.colors(
            checkedThumbColor = c.surface,
            checkedTrackColor = c.accent,
            checkedBorderColor = c.accent,
            uncheckedThumbColor = c.surface,
            uncheckedTrackColor = c.hairStrong,
            uncheckedBorderColor = Color.Transparent,
        ),
    )
}

/** 单选圈 22dp。 */
@Composable
fun RadioMark(selected: Boolean) {
    val c = Eu.c
    Box(
        Modifier.size(22.dp).clip(CircleShape).border(2.dp, if (selected) c.accent else c.hairStrong, CircleShape),
        contentAlignment = Alignment.Center,
    ) {
        if (selected) Box(Modifier.size(10.dp).clip(CircleShape).background(c.accent))
    }
}

/** 复选框 22dp。 */
@Composable
fun CheckMark(checked: Boolean) {
    val c = Eu.c
    val shape = RoundedCornerShape(6.dp)
    Box(
        Modifier
            .size(22.dp)
            .clip(shape)
            .background(if (checked) c.accent else Color.Transparent)
            .border(2.dp, if (checked) c.accent else c.hairStrong, shape),
        contentAlignment = Alignment.Center,
    ) {
        if (checked) Icon(EuIcons.Check, null, tint = c.onAccent, modifier = Modifier.size(16.dp))
    }
}

/** 52 高单选行（自动上锁、批准后自动关闭这类原地展开的选项）。放进 selectableGroup 里用。 */
@Composable
fun RadioRow(label: String, selected: Boolean, onClick: () -> Unit, modifier: Modifier = Modifier, note: String? = null) {
    val c = Eu.c
    Row(
        modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.optionRow)
            .selectable(selected = selected, role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = EuDimens.page),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        RadioMark(selected)
        Text(label, style = Eu.t.name.copy(fontWeight = FontWeight.Normal), color = c.fg, modifier = Modifier.weight(1f))
        if (note != null) Text(note, style = Eu.t.small, color = c.muted)
    }
}

/** 复选行：整行 48 起可点。[labelWeight] 给建库页的 15/500 复选行留口，不再复制一份。 */
@Composable
fun CheckRow(
    label: String,
    checked: Boolean,
    onToggle: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    labelWeight: FontWeight = FontWeight.Normal,
) {
    Row(
        modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.touch)
            .toggleable(value = checked, role = Role.Checkbox, onValueChange = onToggle),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        CheckMark(checked)
        Text(label, style = Eu.t.body.copy(fontWeight = labelWeight), color = Eu.c.fg, modifier = Modifier.weight(1f))
    }
}

fun EuColors.cat(cat: CredCategory): CatColors = when (cat) {
    CredCategory.LOGIN -> login
    CredCategory.TOTP -> totp
    CredCategory.API -> api
    CredCategory.TOKEN -> token
    CredCategory.DB -> db
    CredCategory.KEY -> key
}

fun CredCategory.icon(): ImageVector = when (this) {
    CredCategory.LOGIN -> EuIcons.CatLogin
    CredCategory.TOTP -> EuIcons.CatTotp
    CredCategory.API -> EuIcons.CatApi
    CredCategory.TOKEN -> EuIcons.CatToken
    CredCategory.DB -> EuIcons.CatDb
    CredCategory.KEY -> EuIcons.CatKey
}

/** 类别方块：40dp（详情页 48dp），类别色底，里面是名字的第一个字形。 */
@Composable
fun CategoryTile(glyph: String, cat: CredCategory, large: Boolean = false) {
    val cc = Eu.c.cat(cat)
    val size = if (large) EuDimens.tileLarge else EuDimens.tile
    Box(
        Modifier
            .size(size)
            .clip(RoundedCornerShape(if (large) EuDimens.rInner else EuDimens.rCtrl))
            .background(cc.tileBg)
            .clearAndSetSemantics { },
        contentAlignment = Alignment.Center,
    ) {
        Text(glyph, style = (if (large) Eu.t.sub else Eu.t.name).copy(fontWeight = FontWeight.SemiBold), color = cc.tileFg, maxLines = 1)
    }
}

/** 类别小色块：带类别图标（筛选胶囊 20dp、详情页 22dp）。 */
@Composable
fun CategoryDot(cat: CredCategory, size: Dp = 22.dp) {
    val cc = Eu.c.cat(cat)
    Box(
        Modifier.size(size).clip(RoundedCornerShape(6.dp)).background(cc.tileBg),
        contentAlignment = Alignment.Center,
    ) {
        Icon(cat.icon(), null, tint = cc.tileFg, modifier = Modifier.size(size * 0.64f))
    }
}

/**
 * 分段控件：整段 48 高可点，选中胶囊 40 高（surface 底，镜片滑过去并在中途横向拉伸到 1.06）。
 */
@Composable
fun EuSegmented(options: List<String>, selected: Int, onSelect: (Int) -> Unit, modifier: Modifier = Modifier, label: String? = null) {
    val c = Eu.c
    val reduce = LocalReduceMotion.current
    BoxWithConstraints(
        modifier
            .fillMaxWidth()
            .height(48.dp)
            .clip(RoundedCornerShape(EuDimens.rInner))
            .background(c.fgSoft)
            .padding(horizontal = 4.dp)
            .selectableGroup()
            .semantics { if (label != null) contentDescription = label },
    ) {
        val n = options.size.coerceAtLeast(1)
        val segW = (maxWidth - 2.dp * (n - 1)) / n
        val x = remember { Animatable(0f) }
        val stretch = remember { Animatable(1f) }
        var first by remember { mutableStateOf(true) }
        val target = ((segW + 2.dp) * selected.coerceIn(0, n - 1)).value
        LaunchedEffect(target) {
            if (first || reduce) {
                x.snapTo(target); first = false
            } else {
                launch { x.animateTo(target, EuMotion.spec(EuMotion.STD, false)) }
                launch {
                    stretch.animateTo(1f, keyframes { durationMillis = EuMotion.STD; 1.06f at EuMotion.STD / 2 with EuMotion.Ease })
                }
            }
        }
        val lensShape = RoundedCornerShape(10.dp)
        if (selected in options.indices) {
            Box(
                Modifier
                    .offset(x = x.value.dp)
                    .padding(vertical = 4.dp)
                    .width(segW)
                    .fillMaxHeight()
                    .graphicsLayer { scaleX = stretch.value }
                    .clip(lensShape)
                    .background(c.surface)
                    .border(1.dp, c.hair, lensShape),
            )
        }
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            options.forEachIndexed { i, text ->
                val on = i == selected
                Box(
                    Modifier
                        .weight(1f)
                        .fillMaxHeight()
                        .selectable(selected = on, role = Role.RadioButton, onClick = { onSelect(i) }),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text,
                        style = Eu.t.small.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal),
                        color = if (on) c.fg else c.muted,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(horizontal = 6.dp),
                    )
                }
            }
        }
    }
}

/** 等宽块（命令、恢复码、公钥）：raised 底 + 右侧复制图标。 */
@Composable
fun MonoBlock(text: String, modifier: Modifier = Modifier, onCopy: (() -> Unit)? = null, copyLabel: String = "复制") {
    val c = Eu.c
    Row(
        modifier.fillMaxWidth().clip(RoundedCornerShape(EuDimens.rCtrl)).background(c.raised).padding(start = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, style = Eu.t.mono, color = c.fg, modifier = Modifier.weight(1f).padding(vertical = 12.dp))
        if (onCopy != null) EuIconButton(EuIcons.Copy, copyLabel, onCopy, tint = c.muted) else Spacer(Modifier.width(14.dp))
    }
}

/** 两列信息表：72dp 标签 | 值；行间 1dp hair。 */
@Composable
fun InfoList(rows: List<Pair<String, @Composable () -> Unit>>, modifier: Modifier = Modifier) {
    val c = Eu.c
    Column(modifier.fillMaxWidth()) {
        rows.forEachIndexed { i, (label, value) ->
            if (i > 0) Box(Modifier.fillMaxWidth().height(1.dp).background(c.hair))
            Row(Modifier.fillMaxWidth().padding(vertical = 10.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Text(label, style = Eu.t.small, color = c.muted, modifier = Modifier.width(72.dp))
                Box(Modifier.weight(1f)) { value() }
            }
        }
    }
}

/** 页面里的小节标题：small 600 muted。 */
@Composable
fun SectionLabel(text: String, modifier: Modifier = Modifier) {
    Text(
        text,
        style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold),
        color = Eu.c.muted,
        modifier = modifier.padding(start = 4.dp, top = 20.dp, bottom = 8.dp),
    )
}

/** 骨架条：skeleton 色，不闪（倒计时以外没有自己动的东西）。 */
@Composable
fun SkeletonBar(widthFraction: Float, height: Dp = 12.dp, modifier: Modifier = Modifier) {
    Box(modifier.fillMaxWidth(widthFraction).height(height).clip(RoundedCornerShape(6.dp)).background(Eu.c.skeleton))
}

/** 复制按钮的「已复制」状态：点一下 1.5 秒后自己复原。 */
@Composable
fun rememberCopiedFlag(): Pair<Boolean, () -> Unit> {
    var tick by remember { mutableIntStateOf(0) }
    var done by remember { mutableStateOf(false) }
    LaunchedEffect(tick) {
        if (tick > 0) {
            done = true
            delay(1500)
            done = false
        }
    }
    return done to { tick++ }
}
