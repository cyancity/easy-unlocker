package io.github.cyancity.easyunlocker.ui

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.keyframes
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.exclude
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.Screen
import kotlinx.coroutines.launch

/**
 * 主页面的玻璃顶栏：从屏幕顶（状态栏后面）开始，下沿 20dp 圆角。
 * 标题 22 + 副标题 14 + 右侧动作；[below] 放搜索框、筛选胶囊。[onHeight] 报实测高度，给内容区做顶部留白。
 */
@Composable
fun EuTopBar(
    title: String,
    modifier: Modifier = Modifier,
    sub: String? = null,
    onHeight: (Dp) -> Unit = {},
    actions: (@Composable RowScope.() -> Unit)? = null,
    below: (@Composable ColumnScope.() -> Unit)? = null,
) {
    val c = Eu.c
    val density = LocalDensity.current
    val shape = RoundedCornerShape(bottomStart = EuDimens.rSurface, bottomEnd = EuDimens.rSurface)
    Column(
        modifier
            .fillMaxWidth()
            .onSizeChanged { onHeight(with(density) { it.height.toDp() }) }
            .euGlass(shape)
            .statusBarsPadding(),
    ) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = EuDimens.topBarRow).padding(start = EuDimens.page, end = 8.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Text(title, style = Eu.t.title, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.semantics { heading() })
                if (!sub.isNullOrBlank()) Text(sub, style = Eu.t.small, color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            actions?.invoke(this)
        }
        if (below != null) {
            Column(Modifier.fillMaxWidth().padding(start = EuDimens.page, end = EuDimens.page, bottom = 4.dp), content = below)
        } else {
            Spacer(Modifier.height(4.dp))
        }
    }
}

/** 子页面顶栏：玻璃、返回按钮带上一页名字、标题 18、右侧图标按钮。 */
@Composable
fun EuAppBar(
    backLabel: String,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
    title: String? = null,
    onHeight: (Dp) -> Unit = {},
    backIcon: ImageVector = EuIcons.Left,
    actions: (@Composable RowScope.() -> Unit)? = null,
) {
    val c = Eu.c
    val density = LocalDensity.current
    val shape = RoundedCornerShape(bottomStart = EuDimens.rSurface, bottomEnd = EuDimens.rSurface)
    Column(
        modifier
            .fillMaxWidth()
            .onSizeChanged { onHeight(with(density) { it.height.toDp() }) }
            .euGlass(shape)
            .statusBarsPadding(),
    ) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = EuDimens.topBarRow).padding(start = 4.dp, end = 8.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            val interaction = remember { MutableInteractionSource() }
            val pressed by interaction.collectIsPressedAsState()
            Row(
                Modifier
                    .height(EuDimens.touch)
                    .clip(RoundedCornerShape(50))
                    .background(if (pressed) c.fgSoftPressed else Color.Transparent)
                    .clickable(interaction, indication = null, role = Role.Button, onClick = onBack)
                    .semantics { contentDescription = "返回$backLabel" }
                    .padding(start = 6.dp, end = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Icon(backIcon, null, tint = c.fg, modifier = Modifier.size(24.dp))
                Text(backLabel, style = Eu.t.name.copy(fontWeight = FontWeight.Normal), color = c.fg, maxLines = 1)
            }
            Box(Modifier.weight(1f)) {
                if (title != null) {
                    Text(title, style = Eu.t.sub, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.semantics { heading() })
                }
            }
            actions?.invoke(this)
        }
    }
}

/** 底部三个入口，顺序和桌面一致：待批准、凭据库、设置。 */
enum class EuTab(val screen: Screen, val label: String) {
    Pending(Screen.Pending, "待批准"),
    Vault(Screen.Vault, "凭据库"),
    Settings(Screen.Settings, "设置"),
}

private fun EuTab.icon(): ImageVector = when (this) {
    EuTab.Pending -> EuIcons.Inbox
    EuTab.Vault -> EuIcons.Vault
    EuTab.Settings -> EuIcons.Settings
}

/**
 * 浮动玻璃胶囊标签栏：左右离边 16、离手势条 8、高 64、内边距 6。选中项是镜片（26 圆角），
 * 切换时滑过去并中途横向拉伸到 1.06。待批准有数时挂 22dp 主色徽标。
 */
@Composable
fun EuPillTabBar(selected: EuTab, pendingCount: Int, onTab: (EuTab) -> Unit, modifier: Modifier = Modifier) {
    val c = Eu.c
    val reduce = LocalReduceMotion.current
    val shape = RoundedCornerShape(EuDimens.rTabBar)
    BoxWithConstraints(
        modifier
            .navigationBarsPadding()
            .padding(start = EuDimens.tabBarSide, end = EuDimens.tabBarSide, bottom = EuDimens.tabBarBottom)
            .fillMaxWidth()
            .height(EuDimens.tabBar)
            .euGlass(shape, float = true)
            .padding(6.dp)
            .selectableGroup(),
    ) {
        val tabs = EuTab.entries
        val tabW = maxWidth / tabs.size
        val x = remember { Animatable(0f) }
        val stretch = remember { Animatable(1f) }
        var first by remember { mutableStateOf(true) }
        val target = (tabW * selected.ordinal).value
        LaunchedEffect(target) {
            if (first || reduce) {
                x.snapTo(target); first = false
            } else {
                launch { x.animateTo(target, EuMotion.spec(EuMotion.STD, false)) }
                launch { stretch.animateTo(1f, keyframes { durationMillis = EuMotion.STD; 1.06f at EuMotion.STD / 2 with EuMotion.Ease }) }
            }
        }
        Box(
            Modifier
                .offset(x = x.value.dp)
                .width(tabW)
                .fillMaxHeight()
                .graphicsLayer { scaleX = stretch.value }
                .lens(RoundedCornerShape(EuDimens.rLens), c),
        )
        Row(Modifier.fillMaxSize()) {
            tabs.forEach { tab ->
                val on = tab == selected
                val tint = if (on) c.accentText else c.muted
                val count = if (tab == EuTab.Pending) pendingCount else 0
                Box(
                    Modifier
                        .weight(1f)
                        .fillMaxHeight()
                        .clip(RoundedCornerShape(EuDimens.rLens))
                        .selectable(selected = on, role = Role.Tab, onClick = { onTab(tab) })
                        .semantics { contentDescription = if (count > 0) "${tab.label}，$count 条" else tab.label },
                    contentAlignment = Alignment.Center,
                ) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Icon(tab.icon(), null, tint = tint, modifier = Modifier.size(22.dp))
                        Text(
                            tab.label,
                            style = Eu.t.small.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal),
                            color = tint,
                            maxLines = 1,
                            modifier = Modifier.clearAndSetSemantics { },
                        )
                    }
                    if (count > 0) {
                        Badge(count, Modifier.align(Alignment.TopCenter).offset(x = 17.dp, y = 2.dp))
                    }
                }
            }
        }
    }
}

/** 22dp 主色徽标，白字。 */
@Composable
fun Badge(count: Int, modifier: Modifier = Modifier) {
    val c = Eu.c
    Box(
        modifier
            .heightIn(min = 22.dp)
            .widthIn(min = 22.dp)
            .clip(RoundedCornerShape(50))
            .background(c.accent)
            .padding(horizontal = 6.dp)
            .clearAndSetSemantics { },
        contentAlignment = Alignment.Center,
    ) {
        Text(if (count > 99) "99+" else count.toString(), style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = c.onAccent)
    }
}

/** 厚玻璃提示：对勾 + 一句话，1.8 秒（时长由外面控制）。 */
@Composable
fun EuToast(text: String, modifier: Modifier = Modifier, icon: ImageVector? = EuIcons.Check) {
    val c = Eu.c
    Row(
        modifier
            .padding(horizontal = EuDimens.page)
            .euGlass(RoundedCornerShape(EuDimens.rCtrl), GlassKind.Thick, float = true)
            .padding(horizontal = 18.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (icon != null) Icon(icon, null, tint = c.okText, modifier = Modifier.size(22.dp))
        Text(text, style = Eu.t.name, color = c.fg)
    }
}

/**
 * 底部弹层：遮罩（scrim）+ 厚玻璃面板，上沿 28dp 圆角，最高 86% 屏高。
 * 面板整体垫在软键盘上面（键盘高度里扣掉导航栏，导航栏已经算在面板底边距里），
 * 面板自己吃掉空白处的点按，只有点遮罩才关弹层。
 */
@Composable
fun EuSheetHost(onDismiss: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    val c = Eu.c
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    Box(Modifier.fillMaxSize().semantics { contentDescription = "弹层" }) {
        Box(
            Modifier
                .matchParentSize()
                .background(c.scrim)
                .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, role = Role.Button, onClick = onDismiss)
                .semantics { contentDescription = "关闭弹层" },
        )
        Column(
            Modifier
                .align(Alignment.BottomCenter)
                .windowInsetsPadding(WindowInsets.ime.exclude(WindowInsets.navigationBars))
                .fillMaxWidth()
                .heightIn(max = LocalConfiguration.current.screenHeightDp.dp * 0.86f)
                .pointerInput(Unit) { detectTapGestures { } }
                .euGlass(RoundedCornerShape(topStart = EuDimens.rSheet, topEnd = EuDimens.rSheet), GlassKind.Thick, float = true)
                .verticalScroll(rememberScrollState())
                .padding(start = 20.dp, end = 20.dp, top = 10.dp, bottom = navBottom + 20.dp),
        ) {
            Box(
                Modifier
                    .align(Alignment.CenterHorizontally)
                    .size(width = 36.dp, height = 4.dp)
                    .clip(CircleShape)
                    .background(c.hairStrong),
            )
            Spacer(Modifier.height(14.dp))
            content()
        }
    }
}

/** 弹层标题和引导语。 */
@Composable
fun SheetTitle(title: String, lead: String? = null) {
    Text(title, style = Eu.t.sub, color = Eu.c.fg, modifier = Modifier.padding(bottom = 6.dp).semantics { heading() })
    if (lead != null) Text(lead, style = Eu.t.body, color = Eu.c.muted, modifier = Modifier.padding(bottom = 16.dp))
}

/** 弹层里的菜单项：56 高，图标 + 名字 + 可选副标题；danger 用 dangerText。 */
@Composable
fun MenuItem(icon: ImageVector, label: String, onClick: () -> Unit, sub: String? = null, danger: Boolean = false) {
    val c = Eu.c
    val tint = if (danger) c.dangerText else c.muted
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 56.dp)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .background(if (pressed) c.fgSoftPressed else Color.Transparent)
            .clickable(interaction, indication = null, role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Icon(icon, null, tint = tint, modifier = Modifier.size(22.dp))
        Column(Modifier.weight(1f)) {
            Text(label, style = Eu.t.name.copy(fontWeight = FontWeight.Normal), color = if (danger) c.dangerText else c.fg)
            if (sub != null) Text(sub, style = Eu.t.small, color = c.muted)
        }
    }
}

/** 页面底：paper + 环境光，内容叠在上面。 */
@Composable
fun EuPage(modifier: Modifier = Modifier, content: @Composable BoxScope.() -> Unit) {
    Box(modifier.fillMaxSize()) {
        AmbientBackdrop()
        content()
    }
}
