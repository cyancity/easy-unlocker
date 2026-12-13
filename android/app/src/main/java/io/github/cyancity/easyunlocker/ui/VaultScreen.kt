package io.github.cyancity.easyunlocker.ui

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.keyframes
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.layout
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.CredCategory
import io.github.cyancity.easyunlocker.data.IcuRomanizer
import io.github.cyancity.easyunlocker.data.IndexBarModel
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.LetterEntry
import io.github.cyancity.easyunlocker.data.LetterGroup
import io.github.cyancity.easyunlocker.data.LetterGrouping
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.Romanizer
import io.github.cyancity.easyunlocker.data.SortLetters
import io.github.cyancity.easyunlocker.data.VaultItem
import java.time.LocalDate
import java.time.temporal.ChronoUnit
import java.util.Locale
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch

/** 列表里的一行：条目 + 解析好的元数据 + 排序首字母。搜索字段和过期日期建行时算好，过期天数渲染时现算。 */
data class VaultRow(
    val item: VaultItem,
    val meta: ItemMeta,
    val display: String,
    val glyph: String,
) {
    private val hay: List<String> =
        (listOf(item.name, meta.title, meta.varName, meta.purpose, meta.purposeShort, meta.category.label, meta.category.short) + item.aliases)
            .map { it.lowercase(Locale.ROOT) }

    private val expiryDate: LocalDate? = meta.expiryDate()

    /** 离过期几天；日期只在建行时解析一次，差值按渲染当天现算，App 跨过午夜复用行也不会旧一天。 */
    fun daysToExpiry(today: LocalDate = LocalDate.now()): Long? = expiryDate?.let { ChronoUnit.DAYS.between(today, it) }

    /** 搜索：名字、title、变量名、用途、类别名、别名，不区分大小写。[q] 已经是小写。 */
    fun matches(q: String): Boolean = q.isEmpty() || hay.any { it.contains(q) }
}

/** 待批准请求点到的名字（单条 item 和批量 items），小写。列表和详情页共用。 */
fun pendingItemNames(pending: List<PendingRequest>): Set<String> =
    pending.flatMap { r -> listOf(r.item) + r.items.map { it.item } }
        .filter { it.isNotBlank() }
        .map { it.lowercase(Locale.ROOT) }
        .toSet()

/** 这条凭据会不会被 [names] 里的某个请求点到：名字、变量名、别名都算。 */
fun isRequested(item: VaultItem, meta: ItemMeta, names: Set<String>): Boolean =
    names.isNotEmpty() && (listOf(item.name, meta.varName) + item.aliases).any { it.isNotBlank() && it.lowercase(Locale.ROOT) in names }

fun buildVaultEntry(item: VaultItem, romanizer: Romanizer): LetterEntry<VaultRow> {
    val meta = ItemMeta.of(item)
    val display = ItemMeta.displayName(item)
    val key = SortLetters.key(display, meta.sortLetter, romanizer)
    return LetterEntry(VaultRow(item, meta, display, SortLetters.tileGlyph(display)), display, key.letter, key.sortKey)
}

fun buildVaultRows(items: List<VaultItem>, romanizer: Romanizer): List<LetterEntry<VaultRow>> = items.map { buildVaultEntry(it, romanizer) }

/**
 * 按条目内容缓存建好的行（审查 P1-6）：同步回来只有几条变了时，只给变了的那几条重新解析元数据、转拼音。
 * 只在主线程用。
 */
class VaultRowCache(private val romanizer: Romanizer) {
    private var cache: Map<VaultItem, LetterEntry<VaultRow>> = emptyMap()

    /** 测试用：上一次 [build] 新算了几条。 */
    var lastBuilt: Int = 0
        private set

    fun build(items: List<VaultItem>): List<LetterEntry<VaultRow>> {
        val next = HashMap<VaultItem, LetterEntry<VaultRow>>(items.size * 2)
        var built = 0
        val out = items.map { item ->
            (cache[item] ?: buildVaultEntry(item, romanizer).also { built++ }).also { next[item] = it }
        }
        cache = next
        lastBuilt = built
        return out
    }
}

/** 列表行右侧的有效期标签：30 天内才挂。和详情页同一套措辞：今天到期写「今天过期」，过了用 danger。 */
internal fun expiryChip(days: Long?): Pair<String, Tone>? = when {
    days == null -> null
    days < 0 -> "已过期" to Tone.Danger
    days == 0L -> "今天过期" to Tone.Warn
    days <= 30 -> "$days 天过期" to Tone.Warn
    else -> null
}

/**
 * 凭据库（实现说明 7.3）：玻璃顶栏（标题、同步、加号、搜索、类别胶囊）+ 字母分组的白底列表 + 右侧 A 到 Z 索引条。
 * 每行第二行显示「用途」，不显示备注：备注可能存的是秘密。
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun VaultPane(
    state: UiState,
    listState: LazyListState,
    onOpen: (String) -> Unit,
    onSync: () -> Unit,
    onLock: () -> Unit,
    onAdd: () -> Unit,
    showBiometricBanner: Boolean = false,
    onEnableBiometricSeal: () -> Unit = {},
    onOpenLegacyRecovery: () -> Unit = {},
    romanizer: Romanizer = IcuRomanizer,
    indexPreview: Char? = null,
) {
    val c = Eu.c
    var query by rememberSaveable { mutableStateOf("") }
    var catKey by rememberSaveable { mutableStateOf<String?>(null) }
    val category = CredCategory.fromKey(catKey)
    var barH by remember { mutableStateOf(0.dp) }
    // 整库的行只跟着条目变；待批准每几秒轮询一次，只重算「在等批准」那一小块（审查 P1-6）。
    val rowCache = remember(romanizer) { VaultRowCache(romanizer) }
    val rows = remember(state.items, rowCache) { rowCache.build(state.items) }
    val waitingIds = remember(rows, state.pending) {
        val names = pendingItemNames(state.pending)
        if (names.isEmpty()) emptySet() else rows.filter { isRequested(it.value.item, it.value.meta, names) }.map { it.value.item.id }.toSet()
    }
    val byCat = remember(rows) { rows.groupingBy { it.value.meta.category }.eachCount() }
    val q = query.trim().lowercase(Locale.ROOT)
    val filtered = remember(rows, category, q) {
        rows.filter { (category == null || it.value.meta.category == category) && it.value.matches(q) }
    }
    val groups = remember(filtered) { LetterGrouping.group(filtered) }
    val model = remember(groups, q.isEmpty()) {
        IndexBarModel(if (q.isEmpty()) SortLetters.ALL else groups.map { it.letter }, groups.associate { it.letter to it.entries.size })
    }
    val empty = state.items.isEmpty()
    val loading = state.loading && empty

    // 切换类别后列表回到顶部（第一次进来不动，保住从详情返回时的位置）。
    var lastCat by rememberSaveable { mutableStateOf(catKey) }
    LaunchedEffect(catKey) {
        if (catKey != lastCat) {
            lastCat = catKey
            listState.scrollToItem(0)
        }
    }

    val notices = buildList<@Composable () -> Unit> {
        if (state.legacyRecoveryFiles.isNotEmpty() || state.legacyRecoveryDeleteFailedPaths.isNotEmpty()) {
            add { LegacyRecoveryNotice(state.legacyRecoveryFiles, state.legacyRecoveryDeleteFailedPaths, onOpenLegacyRecovery) }
        }
        if (showBiometricBanner) add { BiometricSealNotice(state.biometricSealError, onEnableBiometricSeal) }
        if (state.vaultSyncFailed) {
            add {
                Notice(Tone.Warn, "没连上同步网关", body = "${state.vaultSync}。下面是这台手机上的副本，照常能用。") {
                    NoticeButton("重新同步", onSync)
                }
            }
        }
    }
    // LazyColumn 里每个组头的位置：notices、组头、行、页脚依次排。
    val headerIndex = remember(groups, notices.size) {
        var i = notices.size
        groups.associate { g -> (g.letter to i).also { i += 1 + g.entries.size } }
    }
    val showIndex = !empty && !loading && groups.isNotEmpty()
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val scope = rememberCoroutineScope()

    EuPage {
        Box(Modifier.fillMaxSize().padding(top = barH)) {
            when {
                loading -> SkeletonList(notices)
                empty -> Column(Modifier.fillMaxSize().padding(horizontal = EuDimens.page)) {
                    notices.forEach { Box(Modifier.padding(top = 12.dp)) { it() } }
                    EmptyState(EuIcons.Vault, "库里还没有凭据", "添加第一条，或者在桌面端导入后同步过来。") {
                        EuButton("添加一条凭据", onAdd, style = BtnStyle.Primary)
                    }
                }
                else -> VaultList(
                    listState = listState,
                    notices = notices,
                    groups = groups,
                    waitingIds = waitingIds,
                    total = filtered.size,
                    query = query,
                    rowEndPad = if (showIndex) 44.dp else EuDimens.page,
                    bottomPad = EuDimens.contentBottom + navBottom,
                    onOpen = onOpen,
                    onClearQuery = { query = "" },
                )
            }
        }
        if (showIndex) {
            // 截图用：按住某字母时列表已经跳到那一组，和真按下去一样。
            LaunchedEffect(indexPreview, headerIndex) {
                indexPreview?.let { headerIndex[it] }?.let { listState.scrollToItem(it) }
            }
            AlphabetIndexOverlay(
                model = model,
                top = barH + 8.dp,
                bottom = EuDimens.contentBottom - 4.dp + navBottom,
                onJump = { letter -> headerIndex[letter]?.let { idx -> scope.launch { listState.scrollToItem(idx) } } },
                pressedPreview = indexPreview,
            )
        }
        EuTopBar(
            title = "凭据库",
            sub = vaultSub(state, rows.size),
            onHeight = { barH = it },
            actions = {
                EuIconButton(EuIcons.Lock, "锁上", onLock)
                if (state.paired) EuIconButton(EuIcons.Refresh, "同步", onSync)
                if (!empty) AccentIconButton(EuIcons.Plus, "添加一条凭据", onAdd)
            },
            below = if (empty) null else {
                {
                    SearchField(query, { query = it })
                    CategoryChips(byCat, rows.size, category, onSelect = { catKey = it?.key })
                }
            },
        )
    }
}

private fun vaultSub(state: UiState, n: Int): String {
    if (state.items.isEmpty() && state.loading) return "正在解开库"
    val sync = if (!state.paired || state.vaultSyncFailed) "" else state.vaultSync
    return if (sync.isBlank()) "$n 条" else "$n 条，$sync"
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun VaultList(
    listState: LazyListState,
    notices: List<@Composable () -> Unit>,
    groups: List<LetterGroup<VaultRow>>,
    waitingIds: Set<String>,
    total: Int,
    query: String,
    rowEndPad: Dp,
    bottomPad: Dp,
    onOpen: (String) -> Unit,
    onClearQuery: () -> Unit,
) {
    val c = Eu.c
    val density = LocalDensity.current
    val surfaceKey = "surface-start"
    LazyColumn(
        state = listState,
        modifier = Modifier
            .fillMaxSize()
            // 白底从第一个组头画到屏幕底，上沿 20dp 圆角；滚走后整屏白。
            .drawBehind {
                val info = listState.layoutInfo.visibleItemsInfo
                val start = info.firstOrNull { it.key == surfaceKey }
                val top = when {
                    start != null -> start.offset.toFloat()
                    (info.firstOrNull()?.index ?: 0) >= notices.size -> -100f
                    else -> size.height
                }
                val r = with(density) { EuDimens.rSurface.toPx() }
                drawRoundRect(c.surface, Offset(0f, top), Size(size.width, size.height - top + r), CornerRadius(r, r))
            },
    ) {
        // 最后一条提示下面留 12dp 再接白底；这段空隙放在提示里，不放进会吸顶的组头（审查 P2-6.1）。
        notices.forEachIndexed { i, n ->
            item(key = "notice-$i") {
                Box(Modifier.padding(start = EuDimens.page, end = rowEndPad, top = 12.dp, bottom = if (i == notices.lastIndex) 12.dp else 0.dp)) { n() }
            }
        }
        if (groups.isEmpty()) {
            item(key = surfaceKey) {
                EmptyState(EuIcons.Search, "没找到“${query.trim()}”", "换个词试试：名字、变量名或用途里的字都能搜。") {
                    EuButton("清空搜索", onClearQuery)
                }
            }
            return@LazyColumn
        }
        groups.forEachIndexed { gi, g ->
            stickyHeader(key = if (gi == 0) surfaceKey else "h-${g.letter}") {
                Box(
                    Modifier
                        .fillMaxWidth()
                        .height(32.dp)
                        .background(c.surface, if (gi == 0) RoundedCornerShape(topStart = EuDimens.rSurface, topEnd = EuDimens.rSurface) else RoundedCornerShape(0.dp))
                        .padding(horizontal = EuDimens.page)
                        .clearAndSetSemantics { },
                    contentAlignment = Alignment.CenterStart,
                ) {
                    Text(g.letter.toString(), style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = c.muted)
                }
            }
            g.entries.forEachIndexed { i, e ->
                item(key = e.value.item.id) {
                    EntryRow(e.value, waiting = e.value.item.id in waitingIds, divider = i > 0, endPad = rowEndPad, onClick = { onOpen(e.value.item.id) })
                }
            }
        }
        item(key = "foot") {
            Text(
                "共 $total 条",
                style = Eu.t.small,
                color = c.muted,
                textAlign = TextAlign.Center,
                modifier = Modifier.fillMaxWidth().background(c.surface).padding(top = 18.dp, bottom = bottomPad),
            )
        }
    }
}

/** 列表行：类别方块 | 名字 + 用途 | 可选状态小标签。分隔线从文字起点开始。 */
@Composable
fun EntryRow(row: VaultRow, waiting: Boolean, divider: Boolean, endPad: Dp, onClick: () -> Unit) {
    val c = Eu.c
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val purpose = row.meta.listPurpose
    val expiry = expiryChip(row.daysToExpiry())
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.listRow)
            .background(if (pressed) c.fgSoft else c.surface)
            .drawBehind {
                if (divider) {
                    val x = 68.dp.toPx()
                    drawRect(c.hair, Offset(x, 0f), Size(size.width - x - endPad.toPx(), 1.dp.toPx()))
                }
            }
            .clickable(interaction, indication = null, role = Role.Button, onClick = onClick)
            .padding(start = EuDimens.page, end = endPad, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        CategoryTile(row.glyph, row.meta.category)
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(row.display, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(
                purpose.ifBlank { "+ 写一句用途" },
                style = Eu.t.small,
                color = c.muted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        when {
            waiting -> StatusChip("在等批准", Tone.Warn, EuIcons.Clock)
            expiry != null -> StatusChip(expiry.first, expiry.second, EuIcons.Alert)
        }
    }
}

/** 搜索框：全圆、field 底、16sp，右侧 48dp 清空。 */
@Composable
private fun SearchField(value: String, onChange: (String) -> Unit) {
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
            modifier = Modifier.weight(1f).semantics { contentDescription = "搜索凭据" },
            decorationBox = { inner ->
                Box {
                    if (value.isEmpty()) Text("搜名字、变量名或用途", style = Eu.t.name.copy(fontWeight = FontWeight.Normal), color = c.muted, maxLines = 1)
                    inner()
                }
            },
        )
        if (value.isNotEmpty()) EuIconButton(EuIcons.X, "清空搜索", { onChange("") }, tint = c.muted) else Spacer(Modifier.width(14.dp))
    }
}

/**
 * 类别筛选：一排横滑胶囊（全部 + 有条目的类别），单选；选中项是镜片，滑过去时中途拉伸；右侧 24dp 渐隐。
 */
@Composable
private fun CategoryChips(byCat: Map<CredCategory, Int>, total: Int, selected: CredCategory?, onSelect: (CredCategory?) -> Unit) {
    val c = Eu.c
    val reduce = LocalReduceMotion.current
    val density = LocalDensity.current
    val cats = CredCategory.entries.filter { (byCat[it] ?: 0) > 0 }
    val bounds = remember { mutableStateMapOf<String, Pair<Float, Float>>() }
    val selKey = selected?.key ?: "all"
    val x = remember { Animatable(0f) }
    val w = remember { Animatable(0f) }
    val stretch = remember { Animatable(1f) }
    var placed by remember { mutableStateOf(false) }
    val target = bounds[selKey]
    LaunchedEffect(target) {
        val (tx, tw) = target ?: return@LaunchedEffect
        if (!placed || reduce) {
            x.snapTo(tx); w.snapTo(tw); placed = true
        } else {
            coroutineScope {
                launch { x.animateTo(tx, EuMotion.spec(EuMotion.STD, false)) }
                launch { w.animateTo(tw, EuMotion.spec(EuMotion.STD, false)) }
                launch { stretch.animateTo(1f, keyframes { durationMillis = EuMotion.STD; 1.06f at EuMotion.STD / 2 with EuMotion.Ease }) }
            }
        }
    }
    Box(
        Modifier
            .padding(top = 4.dp)
            // 胶囊行要真铺满全屏：父层左右各 16dp 内边距，只做 offset 会把渐隐落在屏幕里 24dp 处，
            // 右边留一块硬边透明块。按屏宽量、把内容整体左移一个内边距（M05）。
            .layout { measurable, constraints ->
                val pad = EuDimens.page.roundToPx()
                val full = constraints.maxWidth + pad * 2
                val p = measurable.measure(constraints.copy(minWidth = full, maxWidth = full))
                layout(full, p.height) { p.place(-pad, 0) }
            }
            .graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }
            .drawWithContent {
                drawContent()
                val fade = 24.dp.toPx()
                drawRect(
                    Brush.horizontalGradient(listOf(Color.Transparent, Color.Black), startX = size.width - fade, endX = size.width),
                    topLeft = Offset(size.width - fade, 0f),
                    size = Size(fade, size.height),
                    blendMode = BlendMode.DstOut,
                )
            },
    ) {
        Box(
            Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = EuDimens.page),
        ) {
            if (placed) {
                Box(
                    Modifier
                        .offset(x = with(density) { x.value.toDp() }, y = 5.dp)
                        .width(with(density) { w.value.toDp() })
                        .height(38.dp)
                        .graphicsLayer { scaleX = stretch.value }
                        .lens(RoundedCornerShape(50), c),
                )
            }
            Row(Modifier.selectableGroup(), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                Chip(null, "全部", total, selKey == "all", { onSelect(null) }) { bounds["all"] = it }
                cats.forEach { cat ->
                    Chip(cat, cat.short, byCat[cat] ?: 0, cat == selected, { onSelect(cat) }) { bounds[cat.key] = it }
                }
            }
        }
    }
}

@Composable
private fun Chip(cat: CredCategory?, label: String, count: Int, on: Boolean, onClick: () -> Unit, onBounds: (Pair<Float, Float>) -> Unit) {
    val c = Eu.c
    val shape = RoundedCornerShape(50)
    Box(
        Modifier
            .height(EuDimens.touch)
            .onGloballyPositioned { onBounds(it.positionInParent().x to it.size.width.toFloat()) }
            .selectable(selected = on, role = Role.RadioButton, onClick = onClick)
            .semantics(mergeDescendants = true) { contentDescription = "${cat?.label ?: label}，$count 条" },
        contentAlignment = Alignment.Center,
    ) {
        Row(
            Modifier
                .height(38.dp)
                .then(if (on) Modifier else Modifier.border(1.dp, c.hair, shape))
                .padding(horizontal = 14.dp)
                .clearAndSetSemantics { },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (cat != null) CategoryDot(cat, 20.dp)
            Text(label, style = Eu.t.small.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal), color = c.fg, maxLines = 1)
            Text(count.toString(), style = Eu.t.small.copy(fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal), color = c.muted)
        }
    }
}

/** 加载：9 行骨架（方块 + 两条灰条），不显示索引条。 */
@Composable
private fun SkeletonList(notices: List<@Composable () -> Unit>) {
    val c = Eu.c
    Column(Modifier.fillMaxSize()) {
        notices.forEach { Box(Modifier.padding(start = EuDimens.page, end = EuDimens.page, top = 12.dp)) { it() } }
        Column(
            Modifier
                .padding(top = if (notices.isEmpty()) 0.dp else 12.dp)
                .fillMaxSize()
                .clip(RoundedCornerShape(topStart = EuDimens.rSurface, topEnd = EuDimens.rSurface))
                .background(c.surface)
                .padding(top = 12.dp)
                .semantics { contentDescription = "正在加载凭据" },
        ) {
            repeat(9) {
                Row(
                    Modifier.fillMaxWidth().height(EuDimens.listRow).padding(horizontal = EuDimens.page),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Box(Modifier.size(EuDimens.tile).clip(RoundedCornerShape(EuDimens.rCtrl)).background(c.skeleton))
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        SkeletonBar(0.55f, 14.dp)
                        SkeletonBar(0.8f, 12.dp)
                    }
                }
            }
        }
    }
}

/** 旧版明文恢复码文件：危险提示条，按钮「查看并清理」。 */
@Composable
fun LegacyRecoveryNotice(paths: List<String>, failedPaths: List<String>, onManage: () -> Unit) {
    val failed = failedPaths.isNotEmpty()
    val shown = if (failed) failedPaths else paths
    Notice(
        Tone.Danger,
        if (failed) "旧版明文恢复码文件没删掉" else "发现旧版明文恢复码文件",
        body = if (failed) {
            "下面的文件没能自动删除，请在文件管理器里手动删：\n${shown.joinToString("\n")}"
        } else {
            "已经不再自动读取，也不会没确认就删。先查看、复制或导出留存，再删：\n${shown.joinToString("\n")}"
        },
    ) { NoticeButton(if (failed) "查看" else "查看并清理", onManage) }
}

/** 还没开指纹封存：警告提示条，按钮「开启指纹封存」。 */
@Composable
fun BiometricSealNotice(error: String, onEnable: () -> Unit) {
    Notice(
        Tone.Warn,
        "还没开指纹封存",
        body = error.ifBlank { "下次解锁不能直接按指纹。按一次指纹确认就能开启。" },
    ) { NoticeButton("开启指纹封存", onEnable) }
}
