package io.github.cyancity.easyunlocker.ui

import android.view.accessibility.AccessibilityManager
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.CredCategory
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.Totp
import io.github.cyancity.easyunlocker.data.SortLetters
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.VaultItem
import java.time.LocalDate
import kotlinx.coroutines.delay

/** 详情页底部那句：跟着自动上锁设置走；调试包没设 FLAG_SECURE，就不说「已屏蔽截屏」。 */
fun lockFooterText(autoLock: AutoLockTimeout, secureScreen: Boolean): String {
    val lock = when (autoLock) {
        AutoLockTimeout.IMMEDIATE -> "离开 App 立即上锁"
        AutoLockTimeout.NEVER -> "关掉 App 才会上锁"
        else -> "离开 App ${autoLock.label}后上锁"
    }
    return if (secureScreen) "$lock，已屏蔽截屏" else lock
}

/** 遮挡写法：8 个圆点；API、令牌、数据库露末 4 位（实现说明 7.4 的表）。 */
fun maskedSecret(secret: String, cat: CredCategory): String {
    val showTail = cat == CredCategory.API || cat == CredCategory.TOKEN || cat == CredCategory.DB
    val tail = secret.trim()
    return if (showTail && tail.length >= 12) "•••••••• ${tail.takeLast(4)}" else "••••••••"
}

/** 取用命令：CLI 的 --for 是必填，env 还要写到哪（--write-to 或 --exec），照能直接跑的写。 */
fun fetchCommand(item: VaultItem, meta: ItemMeta, isCa: Boolean): String? = when {
    isCa -> "easyGet ssh ${item.name} --for \"这次登录干嘛\""
    meta.category == CredCategory.API || meta.category == CredCategory.TOKEN || meta.category == CredCategory.DB ->
        "easyGet env ${meta.varName.ifBlank { item.name }} --write-to .env --for \"这次干嘛\""
    else -> null
}

/**
 * 条目详情（实现说明 7.4）：玻璃顶栏「‹ 凭据库」+ ⋮；头部、按类别出的字段卡、SSH CA、用途、谁在用它、怎么取用、
 * 租约入口、上锁说明。秘密默认遮挡，按住显示；复制敏感值走 [onCopy]（30 秒清剪贴板），公钥、命令、变量名走普通剪贴板。
 */
@Composable
fun ItemScreen(
    state: UiState,
    item: VaultItem?,
    secureScreen: Boolean,
    onBack: () -> Unit,
    onMenu: () -> Unit,
    onCopy: (String) -> Unit,
    onGoPending: () -> Unit,
    onGoLeases: () -> Unit,
    purposeSlot: @Composable (ItemMeta) -> Unit,
) {
    val c = Eu.c
    val density = LocalDensity.current
    var barH by remember { mutableStateOf(0.dp) }
    val navBottom = with(density) { WindowInsets.navigationBars.getBottom(this).toDp() }
    Box(Modifier.fillMaxSize()) {
        AmbientBackdrop()
        if (item == null) {
            Column(Modifier.fillMaxSize().padding(top = barH)) {
                EmptyState(
                    EuIcons.Trash,
                    "这条凭据已经删了",
                    "可能是在电脑上删的，刚同步过来。删掉的凭据要靠密文备份加恢复码才能找回。",
                ) { EuButton("回凭据库", onBack, style = BtnStyle.Primary) }
            }
        } else {
            val meta = remember(item) { ItemMeta.of(item) }
            val ca = remember(item.note, item.secret) { OpenSshKey.parseOrNull(item.note) ?: OpenSshKey.parseOrNull(item.secret) }
            Column(
                Modifier
                    .fillMaxSize()
                    // 原地改用途时软键盘弹起，滚动区缩到键盘上面，输入框和「保存用途」不被挡（审查 P1-3）。
                    .imePadding()
                    .verticalScroll(rememberScrollState())
                    .padding(start = EuDimens.page, end = EuDimens.page, top = barH + 12.dp, bottom = navBottom + 28.dp),
            ) {
                DetailHead(item, meta)
                if (state.vaultSyncFailed && state.paired) {
                    Notice(Tone.Warn, "没连上同步网关", Modifier.padding(bottom = 12.dp), body = "这是这台手机上的副本，可以照常复制。", icon = EuIcons.Offline)
                }
                val waiting = remember(state.pending, item, meta) { pendingFor(state, item, meta) }
                if (waiting != null) {
                    Notice(
                        Tone.Warn,
                        "${waiting.requester.ifBlank { "有台机器" }}正在等这条",
                        Modifier.padding(bottom = 12.dp),
                        body = waiting.purpose.ifBlank { null },
                        icon = EuIcons.Clock,
                    ) { NoticeButton("去批准", onGoPending) }
                }
                val linkedTotp = remember(item, state.items) {
                    if (meta.category != CredCategory.LOGIN) null else {
                        state.items.firstOrNull { other ->
                            other.id != item.id && run {
                                val m = ItemMeta.of(other)
                                m.category == CredCategory.TOTP && (
                                    (meta.site.isNotBlank() && m.site.equals(meta.site, ignoreCase = true)) ||
                                        (meta.vendor.isNotBlank() && m.vendor.equals(meta.vendor, ignoreCase = true))
                                    )
                            }
                        }?.let { ItemMeta.displayName(it) }
                    }
                }
                FieldsCard(item, meta, ca, linkedTotp, onCopy)
                if (ca != null) CaSection(ca)
                purposeSlot(meta)
                if (meta.usages.isNotEmpty()) UsageSection(meta)
                HowToSection(item, meta, ca != null)
                val leaseCount = state.leases.count { it.vaultItemId == item.id }
                if (leaseCount > 0) {
                    Box(Modifier.padding(top = 12.dp).euCard(RoundedCornerShape(EuDimens.rCard), c)) {
                        LinkRow(EuIcons.Link, "有 $leaseCount 台机器拿着这条的免批租约", onGoLeases)
                    }
                }
                LockFooter(lockFooterText(state.autoLock, secureScreen))
            }
        }
        EuAppBar(
            backLabel = "凭据库",
            onBack = onBack,
            onHeight = { barH = it },
            actions = if (item != null) {
                { EuIconButton(EuIcons.More, "更多操作", onMenu) }
            } else {
                null
            },
        )
    }
}

/** 和列表的「在等批准」同一套匹配：单条和批量请求、名字、变量名、别名都算（审查 P2-1）。 */
private fun pendingFor(state: UiState, item: VaultItem, meta: ItemMeta) =
    state.pending.firstOrNull { req -> isRequested(item, meta, pendingItemNames(listOf(req))) }

@Composable
private fun DetailHead(item: VaultItem, meta: ItemMeta) {
    val c = Eu.c
    val display = ItemMeta.displayName(item)
    Row(Modifier.fillMaxWidth().padding(top = 4.dp, bottom = 16.dp), verticalAlignment = Alignment.CenterVertically) {
        CategoryTile(SortLetters.tileGlyph(display), meta.category, large = true)
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f)) {
            Text(display, style = Eu.t.detail, color = c.fg)
            Row(Modifier.padding(top = 4.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                CategoryDot(meta.category, 22.dp)
                Text(
                    if (meta.vendor.isBlank()) meta.category.label else "${meta.category.label}，${meta.vendor}",
                    style = Eu.t.small,
                    color = c.muted,
                )
            }
        }
    }
}

/** 字段卡：一张白卡，行间 1dp 线。CA 条目的私钥在备注里，只出「私钥」说明行，不再当备注露出（M01）。 */
@Composable
private fun FieldsCard(item: VaultItem, meta: ItemMeta, ca: OpenSshKey.Private?, linkedTotp: String?, onCopy: (String) -> Unit) {
    val c = Eu.c
    val clipboard = LocalClipboardManager.current
    val plainCopy: (String) -> Unit = { clipboard.setText(AnnotatedString(it)) }
    val rows = mutableListOf<@Composable () -> Unit>()
    val cat = meta.category
    // 私钥被写进了备注：不管类别是什么，私钥都不当备注露出；复制走专门的本机字段。
    val keyInNote = OpenSshKey.looksLikePrivateKey(item.note)
    // 两步验证的 secret 只有能解成合法种子才特别显示；否则退回普通遮罩行，绝不算一个假码。
    val totpSeed = if (cat == CredCategory.TOTP) Totp.parse(item.secret, requireDigit = !meta.categoryExplicit) else null
    if (item.secret.isNotEmpty()) {
        rows += {
            when {
                cat == CredCategory.KEY ->
                    SecretRow(cat.secretLabel, "私钥不在屏幕上显示", item.secret, reveal = false, hint = "复制后 30 秒自动清空剪贴板") { onCopy(VaultField.PASSWORD) }
                totpSeed != null ->
                    SecretRow("种子", "••••••••", item.secret, reveal = true, hint = "复制后 30 秒自动清空剪贴板") { onCopy(VaultField.PASSWORD) }
                else -> SecretRow(
                    cat.secretLabel,
                    maskedSecret(item.secret, cat),
                    item.secret,
                    reveal = true,
                    // 两栏并排时「复制验证码」会被截，退成「复制」；行标题已经说明复制什么。
                    copyLabel = if (cat == CredCategory.TOTP) "复制" else "复制${cat.secretLabel}",
                ) { onCopy(VaultField.PASSWORD) }
            }
        }
    }
    if (keyInNote) {
        rows += {
            SecretRow("私钥", "私钥不在屏幕上显示", item.note, reveal = false, hint = "复制后 30 秒自动清空剪贴板") { onCopy(VaultField.KEY) }
        }
    }
    fun text(label: String, value: String, mono: Boolean = false, copy: Boolean = false) {
        if (value.isNotBlank()) rows += { TextRow(label, value, mono, if (copy) ({ plainCopy(value) }) else null) }
    }
    when (cat) {
        CredCategory.LOGIN -> {
            text("用户名", meta.username, copy = true)
            text("网站", meta.site)
            rows += { TextRow("两步验证", linkedTotp?.let { "已关联“$it”" } ?: "没开，建议在网站上打开", mono = false, onCopy = null) }
        }
        CredCategory.TOTP -> {
            if (totpSeed != null) rows += { TotpCodeRow(totpSeed) { onCopy(VaultField.CODE) } }
            text("账号", meta.username, copy = true)
            text("网站", meta.site)
            if (meta.recoveryCodes.isNotEmpty()) rows += { RecoveryCodesRow(meta.recoveryCodes) }
        }
        CredCategory.API -> text("变量名", meta.varName, mono = true, copy = true)
        CredCategory.TOKEN -> {
            text("变量名", meta.varName, mono = true, copy = true)
            text("能做什么", meta.scope)
            if (meta.expiresAt.isNotBlank()) rows += { ExpiryRow(meta) }
        }
        CredCategory.DB -> {
            text("主机", meta.host, mono = true, copy = true)
            text("端口", meta.port, mono = true)
            text("用户名", meta.username, mono = true, copy = true)
            text("库名", meta.database, mono = true)
        }
        CredCategory.KEY -> {
            val fp = meta.fingerprint.ifBlank { ca?.fingerprint().orEmpty() }
            text("公钥指纹", fp, mono = true, copy = true)
            text("类型", meta.keyType)
            text("文件位置", meta.keyPath, mono = true)
        }
    }
    if (item.aliases.isNotEmpty()) rows += { AliasRow(item.aliases) }
    if (item.note.isNotEmpty() && !keyInNote) rows += { NoteRow(item.note) { onCopy(VaultField.NOTE) } }
    if (rows.isEmpty()) return
    Column(Modifier.fillMaxWidth().euCard(RoundedCornerShape(EuDimens.rCard), c)) {
        rows.forEachIndexed { i, row ->
            if (i > 0) Box(Modifier.fillMaxWidth().height(1.dp).background(c.hair))
            row()
        }
    }
}

private val rowPad = Modifier.padding(horizontal = 18.dp, vertical = 14.dp)

/** 读屏开着时，按住显示改成点一下显示 5 秒。 */
@Composable
private fun rememberTouchExploration(): Boolean {
    val context = LocalContext.current
    return remember { context.getSystemService(AccessibilityManager::class.java)?.isTouchExplorationEnabled == true }
}

/** 按住显示：按下真值从下面翻上来，松手立刻翻回；读屏下点一下显示 5 秒。 */
@Composable
internal fun rememberHoldReveal(): Pair<Boolean, Modifier> {
    var shown by remember { mutableStateOf(false) }
    var tapTick by remember { mutableIntStateOf(0) }
    val talkback = rememberTouchExploration()
    LaunchedEffect(tapTick) {
        if (tapTick > 0) {
            shown = true
            delay(5000)
            shown = false
        }
    }
    val mod = Modifier
        .pointerInput(talkback) {
            detectTapGestures(
                onPress = {
                    if (talkback) return@detectTapGestures
                    shown = true
                    try {
                        tryAwaitRelease()
                    } finally {
                        shown = false
                    }
                },
            )
        }
        .semantics { onClick(label = "显示 5 秒") { tapTick++; true } }
    return shown to mod
}

@Composable
internal fun Flip(shown: Boolean, masked: @Composable () -> Unit, real: @Composable () -> Unit) {
    val reduce = LocalReduceMotion.current
    AnimatedContent(
        targetState = shown,
        transitionSpec = {
            if (reduce) {
                fadeIn(EuMotion.spec(0, true)) togetherWith fadeOut(EuMotion.spec(0, true))
            } else if (targetState) {
                (slideInVertically(EuMotion.spec(EuMotion.STD, false)) { it } + fadeIn()) togetherWith
                    (slideOutVertically(EuMotion.spec(EuMotion.STD, false)) { -it } + fadeOut())
            } else {
                (slideInVertically(EuMotion.spec(EuMotion.PRESS, false)) { -it } + fadeIn()) togetherWith
                    (slideOutVertically(EuMotion.spec(EuMotion.PRESS, false)) { it } + fadeOut())
            }
        },
        label = "reveal",
    ) { s -> if (s) real() else masked() }
}

@Composable
private fun SecretRow(
    label: String,
    masked: String,
    real: String,
    reveal: Boolean,
    hint: String? = null,
    copyLabel: String = "复制$label",
    onCopy: () -> Unit,
) {
    val c = Eu.c
    val (shown, holdMod) = rememberHoldReveal()
    val (copied, markCopied) = rememberCopiedFlag()
    Column(rowPad) {
        Text(label, style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = c.fg)
        Box(Modifier.padding(top = 6.dp)) {
            Flip(
                shown && reveal,
                { Text(masked, style = if (reveal) Eu.t.monoLarge else Eu.t.body, color = if (reveal) c.fg else c.muted) },
                { Text(real, style = Eu.t.monoLarge, color = c.fg) },
            )
        }
        if (hint != null) Text(hint, style = Eu.t.small, color = c.muted, modifier = Modifier.padding(top = 4.dp))
        Row(Modifier.padding(top = 14.dp), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            if (reveal) {
                HoldButton("按住显示$label", holdMod, Modifier.weight(1f))
            }
            EuButton(
                copyLabel,
                { onCopy(); markCopied() },
                Modifier.weight(1f),
                style = BtnStyle.Primary,
                icon = EuIcons.Copy,
                done = copied,
                height = EuDimens.mainButton,
            )
        }
    }
}

@Composable
private fun TextRow(label: String, value: String, mono: Boolean, onCopy: (() -> Unit)?) {
    val c = Eu.c
    Row(
        Modifier.fillMaxWidth().padding(start = 18.dp, end = if (onCopy != null) 6.dp else 18.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(label, style = Eu.t.small, color = c.muted)
            Text(value, style = if (mono) Eu.t.mono else Eu.t.body, color = c.fg, modifier = Modifier.padding(top = 2.dp))
        }
        if (onCopy != null) CopyIcon("复制$label", onCopy)
    }
}

@Composable
private fun CopyIcon(label: String, onCopy: () -> Unit) {
    val (copied, mark) = rememberCopiedFlag()
    EuIconButton(if (copied) EuIcons.Check else EuIcons.Copy, if (copied) "已复制" else label, { onCopy(); mark() }, tint = if (copied) Eu.c.okText else Eu.c.muted)
}

/** 恢复码用过的划线，没用过的正常字；抽出来让单测能盯住。 */
internal fun recoveryCodeDecoration(used: Boolean): TextDecoration? = if (used) TextDecoration.LineThrough else null

/** 两步验证：当前验证码 + 还剩几秒（每秒重算）。种子在单独的「种子」行，按住显示、可复制。 */
@Composable
private fun TotpCodeRow(config: Totp.Config, onCopyCode: () -> Unit) {
    val c = Eu.c
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(Unit) {
        while (true) {
            delay(1000)
            now = System.currentTimeMillis()
        }
    }
    val code = remember(now, config) { Totp.code(config, now) }
    val left = Totp.secondsLeft(config, now)
    Column(rowPad) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("验证码", style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = c.fg, modifier = Modifier.weight(1f))
            Text("还剩 $left 秒", style = Eu.t.small, color = c.muted)
        }
        Text(
            code.orEmpty().chunked(3).joinToString(" "),
            style = Eu.t.title.copy(fontFamily = FontFamily.Monospace, letterSpacing = 3.sp),
            color = c.fg,
            modifier = Modifier.padding(top = 6.dp).semantics {
                contentDescription = "验证码 " + code.orEmpty().toList().joinToString(" ")
            },
        )
        Row(Modifier.padding(top = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            Text("每 ${config.period} 秒换一次，只在屏幕上短暂显示", style = Eu.t.small, color = c.muted, modifier = Modifier.weight(1f))
            CopyIcon("复制验证码", onCopyCode)
        }
    }
}

/** 恢复码：默认不露，按住显示；两列，用过的划线。 */
@Composable
private fun RecoveryCodesRow(codes: List<io.github.cyancity.easyunlocker.data.RecoveryCode>) {
    val c = Eu.c
    val (shown, holdMod) = rememberHoldReveal()
    Column(rowPad) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("恢复码", style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = c.fg, modifier = Modifier.weight(1f))
            Text("每个只能用一次", style = Eu.t.small, color = c.muted)
        }
        Box(Modifier.padding(top = 8.dp)) {
            Flip(
                shown,
                { Text("已存 ${codes.size} 个，按住显示", style = Eu.t.body, color = c.fg) },
                {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        codes.chunked(2).forEach { line ->
                            Row(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
                                line.forEach { rc ->
                                    Text(
                                        rc.code,
                                        style = Eu.t.mono,
                                        color = if (rc.used) c.muted else c.fg,
                                        textDecoration = recoveryCodeDecoration(rc.used),
                                        modifier = Modifier.weight(1f).semantics {
                                            if (rc.used) contentDescription = "已用 ${rc.code}"
                                        },
                                    )
                                }
                                if (line.size == 1) Box(Modifier.weight(1f))
                            }
                        }
                    }
                },
            )
        }
        Row(Modifier.padding(top = 10.dp)) {
            Row(
                Modifier
                    .height(EuDimens.button)
                    .clip(RoundedCornerShape(EuDimens.rCtrl))
                    .background(c.fgSoft)
                    .then(holdMod)
                    .padding(horizontal = 16.dp)
                    .semantics(mergeDescendants = true) { contentDescription = "按住显示恢复码"; role = Role.Button },
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(EuIcons.Eye, null, tint = c.fg, modifier = Modifier.size(20.dp))
                Spacer(Modifier.width(8.dp))
                Text("按住显示", style = Eu.t.name.copy(fontWeight = FontWeight.SemiBold), color = c.fg)
            }
        }
    }
}

@Composable
private fun ExpiryRow(meta: ItemMeta) {
    val c = Eu.c
    val days = meta.daysToExpiry(LocalDate.now())
    Column(rowPad) {
        Text("有效期", style = Eu.t.small, color = c.muted)
        Box(Modifier.padding(top = 6.dp)) {
            when {
                days == null -> Text(meta.expiresAt, style = Eu.t.body, color = c.fg)
                days < 0 -> StatusChip("已过期", Tone.Danger, EuIcons.Alert)
                days <= 30 -> StatusChip(if (days == 0L) "今天过期" else "$days 天后过期", Tone.Warn, EuIcons.Alert)
                else -> Text("$days 天后过期", style = Eu.t.body, color = c.fg)
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun AliasRow(aliases: List<String>) {
    val c = Eu.c
    Column(rowPad) {
        Text("别名，请求用这些名字也能匹配到", style = Eu.t.small, color = c.muted)
        FlowRow(Modifier.padding(top = 8.dp), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            aliases.forEach { StatusChip(it, mono = true) }
        }
    }
}

@Composable
private fun NoteRow(note: String, onCopy: () -> Unit) {
    val c = Eu.c
    val (shown, holdMod) = rememberHoldReveal()
    val lines = note.trimEnd().lines().size
    Row(Modifier.fillMaxWidth().padding(start = 18.dp, end = 6.dp, top = 12.dp, bottom = 12.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text("备注", style = Eu.t.small, color = c.muted)
            Box(Modifier.padding(top = 2.dp)) {
                Flip(
                    shown,
                    { Text("已存 $lines 行，按住显示", style = Eu.t.body, color = c.fg) },
                    { Text(note, style = Eu.t.mono, color = c.fg) },
                )
            }
        }
        Box(
            Modifier.size(EuDimens.touch).clip(RoundedCornerShape(50)).then(holdMod).semantics { contentDescription = "按住显示备注"; role = Role.Button },
            contentAlignment = Alignment.Center,
        ) { Icon(EuIcons.Eye, null, tint = c.muted, modifier = Modifier.size(22.dp)) }
        CopyIcon("复制备注", onCopy)
    }
}

/** 页面里的小节：标题 + 白卡。 */
@Composable
fun DetailSection(title: String, content: @Composable () -> Unit) {
    SectionLabel(title, Modifier.padding(top = 4.dp))
    Column(Modifier.fillMaxWidth().euCard(RoundedCornerShape(EuDimens.rCard), Eu.c)) { content() }
}

@Composable
private fun CaSection(ca: OpenSshKey.Private) {
    val c = Eu.c
    val clipboard = LocalClipboardManager.current
    val (copied, mark) = rememberCopiedFlag()
    DetailSection("SSH CA 公钥") {
        Column(Modifier.padding(18.dp)) {
            Text(ca.authorizedLine(), style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize), color = c.fg)
            Text(ca.fingerprint(), style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize), color = c.muted, modifier = Modifier.padding(top = 6.dp))
            Text(
                "把这行放进目标机的 TrustedUserCAKeys 文件，这条就能给 easyGet ssh 签证书。公钥不是秘密，复制后不清空剪贴板。",
                style = Eu.t.small,
                color = c.muted,
                modifier = Modifier.padding(top = 8.dp),
            )
            EuButton(
                "复制 CA 公钥",
                { clipboard.setText(AnnotatedString(ca.authorizedLine())); mark() },
                Modifier.padding(top = 12.dp),
                style = BtnStyle.Ghost,
                icon = EuIcons.Copy,
                wide = true,
                done = copied,
            )
        }
    }
}

@Composable
private fun UsageSection(meta: ItemMeta) {
    val c = Eu.c
    DetailSection("谁在用它") {
        meta.usages.forEachIndexed { i, u ->
            if (i > 0) Box(Modifier.fillMaxWidth().height(1.dp).background(c.hair))
            Column(rowPad) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(u.project, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                    if (u.machine.isNotBlank()) StatusChip(u.machine, modifier = Modifier.padding(start = 8.dp))
                }
                val path = if (u.line > 0) "${u.path}:${u.line}" else u.path
                if (path.isNotBlank()) {
                    // 目录从末尾省、文件名和行号保住：先丢的不能是「哪一行」（J18）。
                    val dir = path.substringBeforeLast('/', "")
                    val file = if (dir.isEmpty()) path else path.removePrefix("$dir/")
                    Row(Modifier.padding(top = 4.dp)) {
                        if (dir.isNotEmpty()) {
                            Text(
                                "$dir/",
                                style = Eu.t.mono,
                                color = c.muted,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                        }
                        Text(file, style = Eu.t.mono, color = c.muted, maxLines = 1)
                    }
                }
            }
        }
    }
}

@Composable
private fun HowToSection(item: VaultItem, meta: ItemMeta, isCa: Boolean) {
    val c = Eu.c
    val clipboard = LocalClipboardManager.current
    val cmd = fetchCommand(item, meta, isCa)
    DetailSection("怎么取用") {
        Column(Modifier.padding(18.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            if (cmd != null) {
                HowLine(EuIcons.Terminal) {
                    Text(
                        if (isCa) "登录目标机时这样签一张临时证书，每次都要你在手机上批准：" else "脚本这样取，每次都要你在手机上批准：",
                        style = Eu.t.small,
                        color = c.fg,
                    )
                    val (copied, mark) = rememberCopiedFlag()
                    MonoBlock(cmd, Modifier.padding(top = 8.dp), onCopy = { clipboard.setText(AnnotatedString(cmd)); mark() }, copyLabel = if (copied) "已复制" else "复制取用命令")
                }
            } else {
                HowLine(EuIcons.Copy) { Text("在这里复制，30 秒后自动清空剪贴板。", style = Eu.t.small, color = c.fg) }
            }
            val last = listOf(meta.lastUsedNote, meta.lastUsedAt).firstOrNull { it.isNotBlank() }
            if (last != null) HowLine(EuIcons.Clock) { Text("最近：$last", style = Eu.t.small, color = c.fg) }
        }
    }
}

@Composable
private fun HowLine(icon: ImageVector, content: @Composable () -> Unit) {
    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Icon(icon, null, tint = Eu.c.muted, modifier = Modifier.padding(top = 1.dp).size(20.dp))
        Column(Modifier.weight(1f)) { content() }
    }
}

@Composable
fun LinkRow(icon: ImageVector, label: String, onClick: () -> Unit) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .height(EuDimens.optionRow)
            .clip(RoundedCornerShape(EuDimens.rCard))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 18.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Icon(icon, null, tint = c.accentText, modifier = Modifier.size(20.dp))
        Text(label, style = Eu.t.body, color = c.fg, modifier = Modifier.weight(1f))
        Icon(EuIcons.Right, null, tint = c.muted, modifier = Modifier.size(18.dp))
    }
}

@Composable
private fun LockFooter(text: String) {
    val c = Eu.c
    Row(
        Modifier.fillMaxWidth().padding(top = 24.dp),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(EuIcons.Lock, null, tint = c.muted, modifier = Modifier.size(16.dp))
        Spacer(Modifier.width(6.dp))
        Text(text, style = Eu.t.small, color = c.muted)
    }
}

/** 「按住显示」按钮：浅灰底，和复制按钮一样高；不走 clickable，按下松开由 [holdMod] 管。 */
@Composable
private fun HoldButton(description: String, holdMod: Modifier, modifier: Modifier) {
    val c = Eu.c
    Row(
        modifier
            .height(EuDimens.mainButton)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .background(c.fgSoft)
            .then(holdMod)
            .semantics(mergeDescendants = true) { contentDescription = description; role = Role.Button },
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(EuIcons.Eye, null, tint = c.fg, modifier = Modifier.size(20.dp))
        Spacer(Modifier.width(8.dp))
        Text("按住显示", style = Eu.t.name.copy(fontWeight = FontWeight.SemiBold), color = c.fg)
    }
}

/**
 * 详情页「用途」小节：全文 + 来源小标签 + 「改用途」；点了原地变输入框。
 * 保存走 [onSave]（外面要先过强指纹，改已有条目每次都要）。等条目里的用途真变成刚写的那句才收起输入框：
 * 指纹取消或写失败时还停在编辑态，草稿不丢（审查 P2-2）。
 */
@Composable
fun PurposeSection(meta: ItemMeta, onSave: (String) -> Unit) {
    val c = Eu.c
    var editing by rememberSaveable { mutableStateOf(false) }
    var draft by rememberSaveable { mutableStateOf(meta.purpose) }
    var saving by rememberSaveable { mutableStateOf<String?>(null) }
    LaunchedEffect(meta.purpose) {
        if (saving != null && meta.purpose == saving) {
            saving = null
            editing = false
        }
    }
    DetailSection("用途") {
        Column(Modifier.padding(18.dp)) {
            if (editing) {
                EuTextField(draft, { draft = it }, placeholder = "一句话写清这条是干嘛的，会显示在列表里", multiline = true)
                Row(Modifier.fillMaxWidth().padding(top = 12.dp), horizontalArrangement = Arrangement.spacedBy(10.dp, Alignment.End)) {
                    EuButton("取消", { draft = meta.purpose; saving = null; editing = false })
                    EuButton(
                        "保存用途",
                        {
                            val text = draft.trim()
                            if (text == meta.purpose) {
                                editing = false
                            } else {
                                saving = text
                                onSave(draft)
                            }
                        },
                        icon = EuIcons.Check,
                    )
                }
            } else {
                val text = meta.purpose
                Text(
                    text.ifBlank { "还没写用途。写一句，列表里每一行都会显示它。" },
                    style = Eu.t.body,
                    color = if (text.isBlank()) c.muted else c.fg,
                )
                if (text.isNotBlank()) {
                    Row(Modifier.fillMaxWidth().padding(top = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                        if (meta.purposeSource == "user") {
                            StatusChip("你写的", icon = EuIcons.Pencil)
                        } else {
                            StatusChip("自动写的", icon = EuIcons.CatApi)
                            Text("依据是代码里的用法", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(start = 10.dp))
                        }
                    }
                }
                Row(Modifier.fillMaxWidth().padding(top = 6.dp), horizontalArrangement = Arrangement.End) {
                    EuButton(if (text.isBlank()) "写用途" else "改用途", { draft = text; editing = true }, style = BtnStyle.Text, icon = EuIcons.Pencil)
                }
            }
        }
    }
}
