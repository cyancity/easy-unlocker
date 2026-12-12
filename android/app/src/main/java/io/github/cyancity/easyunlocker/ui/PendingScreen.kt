package io.github.cyancity.easyunlocker.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.crypto.SshCert
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.BundleRowState
import io.github.cyancity.easyunlocker.data.BundleWire
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.JoinRequest
import io.github.cyancity.easyunlocker.data.PendingQueue
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.ReservedItem
import io.github.cyancity.easyunlocker.data.SortLetters
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.VaultItem
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * 待批准（v2）：顶上提示条（离线、别的网关有请求），中间展开的那张请求卡（全页唯一的实心主按钮），
 * 下面「还在排队」的一行行，点一行把它换上来。
 *
 * [nowOverride] 给截图测试用：钉住时钟，不跑每秒一次的倒计时。[openDetails] 让「核对细节」一开始就展开。
 */
@Composable
fun PendingScreen(
    state: UiState,
    onFocus: (String) -> Unit,
    onPick: (PendingRequest) -> Unit,
    onAddNew: (PendingRequest) -> Unit,
    onToggleBundleRow: (String, Int) -> Unit,
    onPickBundleRow: (PendingRequest, Int, BundleRowState) -> Unit,
    onAddBundleRowNew: (PendingRequest, Int, BundleRowState) -> Unit,
    onSelectBundleRowField: (String, Int, String) -> Unit,
    onSelectLease: (String, Int) -> Unit,
    onApproveJoin: (JoinRequest) -> Unit,
    onDenyJoin: (JoinRequest) -> Unit,
    onSelectField: (String) -> Unit,
    onRemember: (Boolean) -> Unit,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
    onRetry: () -> Unit,
    onRefresh: () -> Unit,
    onExpire: (List<String>) -> Unit,
    onArrived: () -> Unit,
    onOpenGateway: (String) -> Unit,
    nowOverride: Long? = null,
    openDetails: Boolean = false,
) {
    var now by remember { mutableLongStateOf(nowOverride ?: System.currentTimeMillis()) }
    if (nowOverride == null) {
        LaunchedEffect(Unit) {
            while (true) {
                delay(1000)
                now = System.currentTimeMillis()
            }
        }
    }
    val live = state.pending.filter { it.remainingSeconds(now) > 0 }
    val expired = state.pending.filter { it.remainingSeconds(now) <= 0 }.map { it.request_id }
    LaunchedEffect(expired.joinToString()) {
        if (expired.isNotEmpty()) onExpire(expired)
    }
    val joins = state.joinRequests.filter { it.remainingSeconds(now) > 0 }
    val focus = PendingQueue.focus(joins, live, state.selectedPending?.request_id, state.queueFocusKey)
    val rest = PendingQueue.entries(joins, live).filter { it.key != focus?.key }
    // 到达提示：卡片淡入一下就算播过（震动和提示音在外面照旧）。
    LaunchedEffect(state.incoming) {
        if (state.incoming) {
            delay(600)
            onArrived()
        }
    }

    var barH by remember { mutableStateOf(0.dp) }
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val scroll = rememberScrollState()
    val scope = rememberCoroutineScope()
    EuPage {
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(scroll)
                .padding(top = barH + 12.dp, bottom = EuDimens.contentBottom + navBottom)
                .padding(horizontal = EuDimens.page),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (state.offline) {
                Notice(Tone.Warn, "连接中断", body = "上次同步 ${state.lastSync.ifBlank { "--" }}，正在自动重试", icon = EuIcons.Offline) {
                    NoticeButton("现在重试", onRetry)
                }
            }
            state.otherPending.forEach { other ->
                val pairing = state.pairings.firstOrNull { it.id == other.pairingId } ?: return@forEach
                Notice(
                    Tone.Neutral,
                    "${pairing.name} 上还有 ${other.count} 条待批准",
                    body = "请求从哪台网关进来，就要在哪台上批。",
                    icon = EuIcons.Server,
                ) { NoticeButton("切过去", onClick = { onOpenGateway(other.pairingId) }) }
            }
            when {
                state.loading -> SkeletonRequestCard()
                focus == null -> EmptyPendingCard(state.timedOut, onRefresh)
                else -> {
                    EnterOnArrival(focus.key, state.incoming) {
                        when (focus) {
                            is PendingQueue.Join -> JoinCard(
                                req = focus.req,
                                now = now,
                                duplicate = BundleWire.hasDuplicateJoinAlert(focus.req, joins),
                                onApprove = { onApproveJoin(focus.req) },
                                onDeny = { onDenyJoin(focus.req) },
                            )
                            is PendingQueue.Req -> {
                                val req = focus.req
                                val cardProps = CardProps(state, req, now, openDetails)
                                when {
                                    ApprovalPolicy.isPutRequest(req) -> PutCard(cardProps, onApprove, onApprovePassword, onDeny)
                                    ReservedItem.isListRequest(req.item) -> ListCard(cardProps, onApprove, onApprovePassword, onDeny)
                                    ReservedItem.isBundleRequest(req.item) -> BundleCard(
                                        cardProps, onToggleBundleRow, onPickBundleRow, onAddBundleRowNew, onSelectBundleRowField,
                                        onSelectLease, onApprove, onApprovePassword, onDeny,
                                    )
                                    req.mode == "sign" -> SignCard(cardProps, onPick, onAddNew, onApprove, onApprovePassword, onDeny)
                                    else -> SingleCard(
                                        cardProps, onPick, onAddNew, onSelectField, onRemember, onSelectLease,
                                        onApprove, onApprovePassword, onDeny,
                                    )
                                }
                            }
                        }
                    }
                    if (rest.isNotEmpty()) {
                        SectionLabel("还在排队 ${rest.size} 条，点一条先处理它", Modifier.semantics { heading() })
                        rest.forEach { entry ->
                            QueueRow(entry, now) {
                                onFocus(entry.key)
                                scope.launch { scroll.animateScrollTo(0) }
                            }
                        }
                    }
                }
            }
        }
        EuTopBar(
            title = "待批准",
            sub = if (state.paired) "网关 ${state.deviceName}" else null,
            onHeight = { barH = it },
        )
    }
}

/** 新请求到达时卡片从下面淡入一下；系统关了动画就直接出现。 */
@Composable
private fun EnterOnArrival(key: String, incoming: Boolean, content: @Composable () -> Unit) {
    val reduce = LocalReduceMotion.current
    val enter = remember(key) { Animatable(if (incoming && !reduce) 0f else 1f) }
    LaunchedEffect(key, incoming) {
        if (incoming && !reduce) enter.animateTo(1f, EuMotion.spec(EuMotion.DONE, false)) else enter.snapTo(1f)
    }
    Box(Modifier.graphicsLayer { alpha = enter.value; translationY = (1f - enter.value) * 28f }) { content() }
}

private class CardProps(val state: UiState, val req: PendingRequest, val now: Long, val openDetails: Boolean)

// ---------- 卡片骨架 ----------

@Composable
private fun RequestCardFrame(content: @Composable ColumnScope.() -> Unit) {
    val c = Eu.c
    Column(
        Modifier
            .fillMaxWidth()
            .euCard(RoundedCornerShape(EuDimens.rCard), c, stroke = c.accent)
            .padding(horizontal = 18.dp, vertical = 18.dp),
        content = content,
    )
}

/** 卡头：请求方一行 + 倒计时；标题（等宽 18 可折行）；剩余时间进度条。 */
@Composable
private fun CardHead(who: String, title: String, remain: Int, total: Int, monoTitle: Boolean = true) {
    val c = Eu.c
    val warn = remain <= 30
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Text(who, style = Eu.t.small, color = c.muted, modifier = Modifier.weight(1f), maxLines = 2, overflow = TextOverflow.Ellipsis)
        Countdown(remain, warn)
    }
    Text(
        title,
        style = if (monoTitle) Eu.t.monoLarge.copy(fontSize = 18.sp, lineHeight = 24.sp, fontWeight = FontWeight.SemiBold) else Eu.t.sub,
        color = c.fg,
        modifier = Modifier.padding(top = 6.dp).semantics { heading() },
    )
    val frac = (remain.toFloat() / total.coerceAtLeast(1)).coerceIn(0.06f, 1f)
    val shown by animateFloatAsState(frac, EuMotion.spec(EuMotion.STD, LocalReduceMotion.current), label = "remain")
    Box(
        Modifier
            .padding(top = 14.dp, bottom = 4.dp)
            .fillMaxWidth()
            .height(4.dp)
            .clip(RoundedCornerShape(2.dp))
            .background(c.fgSoft),
    ) {
        Box(Modifier.fillMaxWidth(shown).height(4.dp).clip(RoundedCornerShape(2.dp)).background(if (warn) c.warn else c.accent))
    }
}

@Composable
private fun Countdown(remain: Int, warn: Boolean) {
    val c = Eu.c
    val tint = if (warn) c.warnText else c.muted
    Row(
        Modifier.semantics(mergeDescendants = true) { contentDescription = "还剩 ${remain / 60} 分 ${remain % 60} 秒" },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Icon(EuIcons.Clock, null, tint = tint, modifier = Modifier.size(18.dp))
        Text(mmss(remain), style = Eu.t.mono.copy(fontSize = 15.sp), color = tint)
    }
}

/** 「核对细节」：默认收起，点开看命令、值的开头、别名开关。 */
@Composable
private fun Details(label: String, initiallyOpen: Boolean, key: String, content: @Composable ColumnScope.() -> Unit) {
    val c = Eu.c
    var open by remember(key) { mutableStateOf(initiallyOpen) }
    Row(
        Modifier
            .padding(top = 6.dp)
            .heightIn(min = EuDimens.touch)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .clickable(role = Role.Button) { open = !open }
            .semantics { stateDescription = if (open) "已展开" else "已收起" }
            .padding(horizontal = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Text(label, style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = c.accentText)
        Icon(
            EuIcons.Down,
            null,
            tint = c.accentText,
            modifier = Modifier.size(18.dp).graphicsLayer { rotationZ = if (open) 180f else 0f },
        )
    }
    AnimatedVisibility(open) {
        Column(Modifier.fillMaxWidth().padding(top = 4.dp), verticalArrangement = Arrangement.spacedBy(10.dp), content = content)
    }
}

/** 主按钮 / 拒绝 / 用解锁密码批准（或一句「这次只能按指纹」）。 */
@Composable
private fun CardActions(
    key: String,
    primary: String,
    enabled: Boolean,
    onApprove: () -> Unit,
    onDeny: () -> Unit,
    password: PasswordMode,
    hasPassword: Boolean,
    onApprovePassword: (String) -> Unit,
    below: String? = null,
) {
    val c = Eu.c
    Column(Modifier.fillMaxWidth().padding(top = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        EuButton(primary, onApprove, style = BtnStyle.Primary, icon = EuIcons.Finger, enabled = enabled, wide = true)
        if (below != null) Text(below, style = Eu.t.small, color = c.warnText, modifier = Modifier.fillMaxWidth(), textAlign = TextAlign.Center)
        EuButton("拒绝", onDeny, style = BtnStyle.GhostDanger, wide = true)
        when (password) {
            PasswordMode.Allowed -> if (hasPassword) PasswordApprove(key, onApprovePassword)
            is PasswordMode.FingerOnly -> if (password.show) {
                Text(password.why, style = Eu.t.small, color = c.muted, modifier = Modifier.fillMaxWidth(), textAlign = TextAlign.Center)
            }
        }
    }
}

private sealed interface PasswordMode {
    data object Allowed : PasswordMode
    data class FingerOnly(val why: String, val show: Boolean) : PasswordMode
}

/** 指纹的兜底：设了解锁密码才有。密码本身就是认证，这条路不再弹指纹。 */
@Composable
private fun PasswordApprove(key: String, onApprove: (String) -> Unit) {
    var show by remember(key) { mutableStateOf(false) }
    var password by remember(key) { mutableStateOf("") }
    if (show) {
        EuTextField(password, { password = it }, label = "解锁密码", placeholder = "输入解锁密码", secret = true)
        EuButton("确认批准", { onApprove(password) }, style = BtnStyle.Soft, wide = true)
    } else {
        EuButton("用解锁密码批准", { show = true }, style = BtnStyle.Text, wide = true)
    }
}

// ---------- 五种请求 ----------

@Composable
private fun SingleCard(
    p: CardProps,
    onPick: (PendingRequest) -> Unit,
    onAddNew: (PendingRequest) -> Unit,
    onSelectField: (String) -> Unit,
    onRemember: (Boolean) -> Unit,
    onSelectLease: (String, Int) -> Unit,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
) {
    val c = Eu.c
    val (state, req) = p.state to p.req
    val chosen = state.items.firstOrNull { it.id == req.selectedItemId }
    val exact = chosen != null && namesOf(chosen).contains(req.item.lowercase())
    val diskWrite = ApprovalPolicy.isDiskWrite(req)
    val field = chosen?.let { req.selectedField ?: VaultField.requestedOrDefault(req.field, it.secret, it.note) }
    val ready = chosen != null && if (field == VaultField.NOTE) chosen.note.isNotBlank() else chosen.secret.isNotBlank()
    RequestCardFrame {
        CardHead("${who(req)} 想取走", req.item, req.remainingSeconds(p.now), req.ttl)
        if (req.commandDisplay.isNotBlank()) {
            Notice(
                Tone.Warn,
                "批准即允许下面这条命令读取凭据值（无沙箱，脱敏只防意外回显）：${req.commandDisplay}",
                Modifier.padding(top = 4.dp),
            )
        }
        InfoList(
            buildList {
                if (req.purpose.isNotBlank()) add("用途" to { Text(req.purpose, style = Eu.t.body, color = c.fg) })
                add(
                    "交付" to {
                        if (diskWrite) {
                            Text("会写到磁盘", style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = c.warnText)
                        } else {
                            Text("不落盘，用完即焚", style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = c.okText)
                        }
                    },
                )
                if (diskWrite) {
                    add("目标" to { Text(ApprovalPolicy.diskTargetLabel(req.target), style = Eu.t.mono, color = c.fg) })
                } else if (req.target.isNotBlank()) {
                    add("目标" to { Text(req.target, style = Eu.t.mono, color = c.fg) })
                }
            },
        )
        if (diskWrite) {
            Notice(Tone.Warn, "每次写磁盘都要按指纹，不能用租约免批，也不能批量批准。", Modifier.padding(top = 4.dp))
        }
        PickHeader(
            "放出这一条",
            when {
                chosen == null -> Triple("需要你指定", Tone.Warn, null)
                exact -> Triple("完全匹配", Tone.Ok, EuIcons.Check)
                else -> Triple("已手选", Tone.Neutral, null)
            },
        )
        PickRow(
            item = chosen,
            emptyText = "没有完全匹配的条目",
            sub = chosen?.let { ItemMeta.of(it).listPurpose },
            subMono = false,
            action = if (chosen != null) "换一条" else if (state.items.isEmpty()) "新建" else "选择",
            warn = chosen == null,
            onClick = { if (chosen == null && state.items.isEmpty()) onAddNew(req) else onPick(req) },
        )
        if (state.items.isEmpty()) Hint("库里还没有条目，点上面的「新建」就地加一条。")
        if (chosen != null && (chosen.note.isNotBlank() || field == VaultField.NOTE)) {
            Text("放出哪一栏", style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = c.muted, modifier = Modifier.padding(top = 14.dp, bottom = 8.dp))
            EuSegmented(
                listOf("密码", "备注"),
                if (field == VaultField.NOTE) 1 else 0,
                { i -> onSelectField(if (i == 1) VaultField.NOTE else VaultField.PASSWORD) },
                label = "放出哪一栏",
            )
        }
        LeaseBox(req, onSelectLease)
        Details("核对细节：命令、值的开头", p.openDetails, req.request_id) {
            MonoBlock(req.commandLine)
            if (chosen != null) ValuePeek(if (field == VaultField.NOTE) chosen.note else chosen.secret)
            if (chosen != null && chosen.name.lowercase() != req.item.lowercase()) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(min = EuDimens.touch)
                        .clickable(role = Role.Switch) { onRemember(!state.rememberAlias) },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Text("把 ${req.item} 记成这一条的别名", style = Eu.t.body, color = c.fg, modifier = Modifier.weight(1f))
                    EuSwitch(state.rememberAlias)
                }
            }
        }
        val leaseSuffix = if (!diskWrite && req.selectedLeaseTtl > 0) "，${BundleWire.formatLeaseDuration(req.selectedLeaseTtl)}内免批" else ""
        CardActions(
            key = req.request_id,
            primary = if (diskWrite) "用指纹确认写入磁盘" else "批准并放出$leaseSuffix",
            enabled = ready,
            onApprove = { onApprove(req.request_id) },
            onDeny = { onDeny(req.request_id) },
            password = if (ApprovalPolicy.requiresBiometricConfirmation(req)) {
                PasswordMode.FingerOnly(
                    if (diskWrite) "写磁盘每次都要按指纹，不能用解锁密码，也不能靠租约跳过。" else "签出租约每次都要按指纹，不能用解锁密码。",
                    show = state.hasPassword,
                )
            } else {
                PasswordMode.Allowed
            },
            hasPassword = state.hasPassword,
            onApprovePassword = { pw -> onApprovePassword(req.request_id, pw) },
        )
    }
}

@Composable
private fun PutCard(
    p: CardProps,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
) {
    val c = Eu.c
    val (state, req) = p.state to p.req
    val preview = req.putPreview
    val itemName = preview?.item ?: req.item
    val existing = state.items.firstOrNull { item ->
        item.name.equals(itemName, ignoreCase = true) || item.aliases.any { it.equals(itemName, ignoreCase = true) }
    }
    val willOverwrite = existing != null
    RequestCardFrame {
        CardHead(
            "${who(req)} 想写入",
            if (willOverwrite) "覆盖 $itemName" else "存入 $itemName",
            req.remainingSeconds(p.now),
            req.ttl,
        )
        if (willOverwrite) {
            Notice(
                Tone.Warn,
                "会覆盖手机里的现有值",
                Modifier.padding(bottom = 12.dp),
                body = "覆盖后旧值不可从这里恢复；这条目已签出的免批租约会先全部吊销。新值不会显示在卡片上。",
            )
        }
        InfoList(
            buildList {
                if (req.purpose.isNotBlank()) add("用途" to { Text(req.purpose, style = Eu.t.body, color = c.fg) })
                add("写入栏" to { Text(if (preview?.field == VaultField.NOTE) "备注" else "密码", style = Eu.t.body, color = c.fg) })
                if (preview != null) {
                    add("类型" to { Text(preview.category, style = Eu.t.mono, color = c.fg) })
                    add("新值大小" to { Text(formatPutBytes(preview.valueBytes), style = Eu.t.body, color = c.fg) })
                    if (preview.aliases.isNotEmpty()) add("别名" to { Text(preview.aliases.joinToString("，"), style = Eu.t.mono, color = c.fg) })
                    if (preview.filename.isNotBlank()) add("文件名" to { Text(preview.filename, style = Eu.t.mono, color = c.fg) })
                    if (preview.contentType.isNotBlank()) add("内容类型" to { Text(preview.contentType, style = Eu.t.mono, color = c.fg) })
                    if (preview.origin.isNotBlank()) add("来源" to { Text(preview.origin, style = Eu.t.mono, color = c.fg) })
                }
            },
        )
        if (!willOverwrite) {
            Hint("新增条目通常会在后台自动入库；这张卡还在，说明自动写入尚未完成。确认前请核对来源与条目名。")
        }
        Details("核对细节：命令与写入方式", p.openDetails, req.request_id) {
            MonoBlock(req.commandLine)
            Text(
                "冲突策略：${preview?.onConflict ?: "--"} · 卡片只显示元数据，不显示新值",
                style = Eu.t.small,
                color = c.muted,
            )
        }
        CardActions(
            key = req.request_id,
            primary = if (willOverwrite) "指纹确认覆盖" else "指纹确认存入",
            enabled = preview != null,
            onApprove = { onApprove(req.request_id) },
            onDeny = { onDeny(req.request_id) },
            password = PasswordMode.FingerOnly("写入已有/新凭据每次都要按指纹，不能用解锁密码。", show = state.hasPassword),
            hasPassword = state.hasPassword,
            onApprovePassword = { pw -> onApprovePassword(req.request_id, pw) },
            below = if (preview == null) "正在解密封存的写入内容；解不开时会自动拒绝" else null,
        )
    }
}

private fun formatPutBytes(n: Int): String = when {
    n < 1024 -> "$n B"
    n < 1024 * 1024 -> "%.1f KiB".format(n / 1024.0)
    else -> "%.1f MiB".format(n / 1024.0 / 1024.0)
}

@Composable
private fun ListCard(
    p: CardProps,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
) {
    val c = Eu.c
    val (state, req) = p.state to p.req
    val n = state.items.size
    RequestCardFrame {
        CardHead("${who(req)} 想看看", "条目名名单", req.remainingSeconds(p.now), req.ttl)
        InfoList(
            buildList {
                if (req.purpose.isNotBlank()) add("用途" to { Text(req.purpose, style = Eu.t.body, color = c.fg) })
                add("会告诉它" to { Text("$n 个名字，不含任何值", style = Eu.t.body, color = c.fg) })
            },
        )
        Hint("这台机器会知道有哪几条，但每条取用仍然要你单独批准一次。")
        Details("核对细节：命令、名字", p.openDetails, req.request_id) {
            MonoBlock(req.commandLine)
            NamePreview(state.items)
        }
        CardActions(
            key = req.request_id,
            primary = "允许列出 $n 个名字",
            enabled = state.items.isNotEmpty(),
            onApprove = { onApprove(req.request_id) },
            onDeny = { onDeny(req.request_id) },
            password = PasswordMode.Allowed,
            hasPassword = state.hasPassword,
            onApprovePassword = { pw -> onApprovePassword(req.request_id, pw) },
        )
    }
}

/** 名单预览最多列几条；再多只报个数。 */
private const val NAME_PREVIEW_CAP = 8

@Composable
private fun NamePreview(items: List<VaultItem>) {
    val c = Eu.c
    Column(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(EuDimens.rCtrl)).background(c.raised).padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        // 锁着的时候 UiState 里也是空的，所以这句话得同时说清两种可能。
        if (items.isEmpty()) Text("读不到条目：库可能是空的，也可能还没解锁。", style = Eu.t.small, color = c.muted)
        items.take(NAME_PREVIEW_CAP).forEach { item ->
            Text(item.name, style = Eu.t.mono, color = c.fg)
            if (item.aliases.isNotEmpty()) Text("别名 ${item.aliases.joinToString("，")}", style = Eu.t.mono.copy(fontSize = 12.sp), color = c.muted)
        }
        if (items.size > NAME_PREVIEW_CAP) Text("还有 ${items.size - NAME_PREVIEW_CAP} 个", style = Eu.t.small, color = c.muted)
    }
}

/** 这条目能不能当 CA：密码或备注栏里要有一把 OpenSSH ed25519 私钥。 */
private fun caKeyOf(item: VaultItem): OpenSshKey.Private? =
    OpenSshKey.parseOrNull(item.note) ?: OpenSshKey.parseOrNull(item.secret)

/** 证书有效期显示成「5 分钟 / 1 小时 / 45 秒」。 */
internal fun fmtTtl(seconds: Int): String {
    val ttl = if (seconds > 0) seconds else SshCert.DEFAULT_TTL
    return when {
        ttl < 60 -> "$ttl 秒"
        ttl < 3600 -> "${ttl / 60} 分钟"
        ttl < 86400 -> "${ttl / 3600} 小时"
        else -> "${ttl / 86400} 天"
    }
}

@Composable
private fun SignCard(
    p: CardProps,
    onPick: (PendingRequest) -> Unit,
    onAddNew: (PendingRequest) -> Unit,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
) {
    val c = Eu.c
    val (state, req) = p.state to p.req
    val chosen = state.items.firstOrNull { it.id == req.selectedItemId }
    val key = chosen?.let { caKeyOf(it) }
    RequestCardFrame {
        CardHead("${who(req)} 想签发", "SSH 证书", req.remainingSeconds(p.now), req.ttl)
        InfoList(
            buildList {
                if (req.purpose.isNotBlank()) add("用途" to { Text(req.purpose, style = Eu.t.body, color = c.fg) })
                add("登录用户" to { Text(req.ssh_user.ifBlank { "--" }, style = Eu.t.mono, color = c.fg) })
                add("证书有效" to { Text("${fmtTtl(req.cert_ttl)}，只在登录握手时校验", style = Eu.t.body, color = c.fg) })
                add(
                    "身份公钥" to {
                        Text(runCatching { OpenSshKey.fingerprintOf(req.public_key) }.getOrNull() ?: "解析失败", style = Eu.t.mono, color = c.fg)
                    },
                )
            },
        )
        PickHeader(
            "用这条 CA 签",
            when {
                chosen == null -> Triple("需要你指定", Tone.Warn, null)
                key == null -> Triple("不是 CA", Tone.Warn, null)
                else -> Triple("完全匹配", Tone.Ok, EuIcons.Check)
            },
        )
        PickRow(
            item = chosen,
            emptyText = "选一条当 CA 的条目",
            sub = key?.fingerprint(),
            subMono = true,
            action = if (chosen != null) "换一条" else if (state.items.isEmpty()) "新建" else "选择",
            warn = key == null,
            onClick = { if (chosen == null && state.items.isEmpty()) onAddNew(req) else onPick(req) },
        )
        if (chosen != null && key == null) {
            Text("这条的密码和备注里都没有 OpenSSH ed25519 私钥，当不了 CA。", style = Eu.t.small, color = c.warnText, modifier = Modifier.padding(top = 8.dp))
        }
        if (state.items.isEmpty()) Hint("库里还没有条目，点上面的「新建」就地加一条 CA。")
        Notice(
            Tone.Ok,
            "CA 私钥不出手机",
            Modifier.padding(top = 12.dp),
            body = "对方拿到的只是一张 ${fmtTtl(req.cert_ttl)}内能登录 ${req.ssh_user} 的证书。证书只在登录那一刻校验，已经连上的会话不受影响。",
        )
        Details("核对细节：命令", p.openDetails, req.request_id) { MonoBlock(req.commandLine) }
        CardActions(
            key = req.request_id,
            primary = "签发证书（${fmtTtl(req.cert_ttl)}）",
            enabled = key != null,
            onApprove = { onApprove(req.request_id) },
            onDeny = { onDeny(req.request_id) },
            password = PasswordMode.Allowed,
            hasPassword = state.hasPassword,
            onApprovePassword = { pw -> onApprovePassword(req.request_id, pw) },
        )
    }
}

@Composable
private fun BundleCard(
    p: CardProps,
    onToggleRow: (String, Int) -> Unit,
    onPickRow: (PendingRequest, Int, BundleRowState) -> Unit,
    onAddRowNew: (PendingRequest, Int, BundleRowState) -> Unit,
    onSelectRowField: (String, Int, String) -> Unit,
    onSelectLease: (String, Int) -> Unit,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
) {
    val c = Eu.c
    val (state, req) = p.state to p.req
    val batchAllowed = ApprovalPolicy.isBatchAllowed(req)
    val checked = req.bundleRows.filter { it.checked }
    val missing = checked.filterNot { row ->
        val item = state.items.firstOrNull { it.id == row.selectedItemId }
        item != null && if (row.selectedField == VaultField.NOTE) item.note.isNotBlank() else item.secret.isNotBlank()
    }
    val ready = batchAllowed && checked.isNotEmpty() && missing.isEmpty()
    RequestCardFrame {
        if (!batchAllowed) {
            Notice(
                Tone.Warn,
                "会写到磁盘，禁止批量批准",
                Modifier.padding(bottom = 14.dp),
                body = "目标路径：${ApprovalPolicy.diskTargetLabel(req.target)}。请拒绝后改用单条指纹确认。",
            )
        }
        CardHead("${who(req)} 想一起要", "${req.bundleRows.size} 个条目一起要", req.remainingSeconds(p.now), req.ttl, monoTitle = false)
        if (req.commandDisplay.isNotBlank()) {
            Notice(
                Tone.Warn,
                "批准即允许下面这条命令读取凭据值（无沙箱，脱敏只防意外回显）：${req.commandDisplay}",
                Modifier.padding(top = 4.dp),
            )
        }
        InfoList(
            buildList {
                if (req.purpose.isNotBlank()) add("用途" to { Text(req.purpose, style = Eu.t.body, color = c.fg) })
                if (batchAllowed) add("交付" to { Text("不落盘，用完即焚", style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = c.okText) })
            },
        )
        Column(Modifier.fillMaxWidth().padding(top = 6.dp)) {
            req.bundleRows.forEachIndexed { index, row ->
                if (index > 0) Box(Modifier.fillMaxWidth().height(1.dp).background(c.hair))
                BundleRow(
                    row = row,
                    matched = state.items.firstOrNull { it.id == row.selectedItemId },
                    onToggle = { onToggleRow(req.request_id, index) },
                    onPick = { onPickRow(req, index, row) },
                    onAddNew = { onAddRowNew(req, index, row) },
                    onField = { f -> onSelectRowField(req.request_id, index, f) },
                )
            }
        }
        LeaseBox(req, onSelectLease)
        Details("核对细节：命令", p.openDetails, req.request_id) { MonoBlock(req.commandLine) }
        val leaseSuffix = if (req.selectedLeaseTtl > 0) "，${BundleWire.formatLeaseDuration(req.selectedLeaseTtl)}内免批" else ""
        CardActions(
            key = req.request_id,
            primary = if (batchAllowed) "放行 ${checked.size} 项$leaseSuffix" else "落盘请求禁止批量放行",
            enabled = ready,
            onApprove = { onApprove(req.request_id) },
            onDeny = { onDeny(req.request_id) },
            password = when {
                !batchAllowed -> PasswordMode.FingerOnly("", show = false)
                ApprovalPolicy.requiresBiometricConfirmation(req) -> PasswordMode.FingerOnly("签出租约每次都要按指纹，不能用解锁密码。", show = true)
                else -> PasswordMode.Allowed
            },
            hasPassword = state.hasPassword,
            onApprovePassword = { pw -> onApprovePassword(req.request_id, pw) },
            below = if (batchAllowed && missing.isNotEmpty()) "还没选好条目：${missing.joinToString("、") { it.env }}" else null,
        )
    }
}

@Composable
private fun BundleRow(
    row: BundleRowState,
    matched: VaultItem?,
    onToggle: () -> Unit,
    onPick: () -> Unit,
    onAddNew: () -> Unit,
    onField: (String) -> Unit,
) {
    val c = Eu.c
    Column(Modifier.fillMaxWidth().padding(vertical = 6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(
                Modifier
                    .size(EuDimens.touch)
                    .clip(RoundedCornerShape(EuDimens.rCtrl))
                    .clickable(role = Role.Checkbox, onClick = onToggle)
                    .semantics { contentDescription = "放出 ${row.env}"; stateDescription = if (row.checked) "已勾选" else "没勾选" },
                contentAlignment = Alignment.Center,
            ) { CheckMark(row.checked) }
            Column(Modifier.weight(1f).padding(start = 4.dp)) {
                Text(row.env, style = Eu.t.mono.copy(fontWeight = FontWeight.SemiBold), color = c.fg)
                Text(
                    if (matched != null) "放出 ${matched.name}" else "没匹配上，要你选一条",
                    style = Eu.t.small,
                    color = if (matched != null) c.okText else c.warnText,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            SmallTextButton(if (matched != null) "换一条" else "选条目", onPick)
            if (matched == null) SmallTextButton("新建", onAddNew)
        }
        if (matched != null && row.checked && (matched.note.isNotBlank() || row.selectedField == VaultField.NOTE)) {
            EuSegmented(
                listOf("密码", "备注"),
                if (row.selectedField == VaultField.NOTE) 1 else 0,
                { i -> onField(if (i == 1) VaultField.NOTE else VaultField.PASSWORD) },
                modifier = Modifier.padding(start = EuDimens.touch + 4.dp, top = 6.dp).width(200.dp),
                label = "${row.env} 放出哪一栏",
            )
        }
    }
}

@Composable
private fun SmallTextButton(text: String, onClick: () -> Unit) {
    Box(
        Modifier
            .heightIn(min = EuDimens.touch)
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 8.dp),
        contentAlignment = Alignment.Center,
    ) { Text(text, style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = Eu.c.accentText) }
}

@Composable
private fun JoinCard(req: JoinRequest, now: Long, duplicate: Boolean, onApprove: () -> Unit, onDeny: () -> Unit) {
    val c = Eu.c
    val total = joinTotalSeconds(req)
    RequestCardFrame {
        CardHead("新设备申请加入", req.name, req.remainingSeconds(now), total, monoTitle = false)
        InfoList(listOf("来源 IP" to { Text(req.remoteIp.ifBlank { "--" }, style = Eu.t.mono, color = c.fg) }))
        Text("核对新设备终端上显示的 6 位校验码", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(top = 10.dp))
        val sas = req.sasCode()
        Text(
            // 分组照 CLI 终端上的写法（4 位 + 2 位），两边一眼对得上。
            sas,
            style = Eu.t.mono.copy(fontSize = 28.sp, lineHeight = 36.sp, fontWeight = FontWeight.Bold, letterSpacing = 3.sp),
            color = c.fg,
            textAlign = TextAlign.Center,
            modifier = Modifier.fillMaxWidth().padding(vertical = 14.dp).semantics { contentDescription = "校验码 ${sas.filter { it.isDigit() }.toList().joinToString(" ")}" },
        )
        if (duplicate) Notice(Tone.Warn, "还有一个设备名或校验码相同的申请在等。请先核对终端画面再决定。")
        Column(Modifier.fillMaxWidth().padding(top = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            EuButton("批准加入", onApprove, style = BtnStyle.Primary, icon = EuIcons.Finger, wide = true)
            EuButton("拒绝", onDeny, style = BtnStyle.GhostDanger, wide = true)
        }
    }
}

private fun joinTotalSeconds(req: JoinRequest): Int {
    val from = runCatching { java.time.Instant.parse(req.receivedAt) }.getOrNull()
    val to = runCatching { java.time.Instant.parse(req.expiresAt) }.getOrNull()
    if (from == null || to == null) return 300
    return ((to.toEpochMilli() - from.toEpochMilli()) / 1000L).toInt().coerceAtLeast(1)
}

// ---------- 卡片里的零件 ----------

@Composable
private fun PickHeader(label: String, tag: Triple<String, Tone, ImageVector?>) {
    Row(Modifier.fillMaxWidth().padding(top = 14.dp, bottom = 10.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Text(label, style = Eu.t.small, color = Eu.c.muted)
        StatusChip(tag.first, tag.second, icon = tag.third)
    }
}

/** 「放出这一条」：方块 + 名字 + 用途（或指纹），右边「换一条」；没选到时整行描 warn 边。 */
@Composable
private fun PickRow(item: VaultItem?, emptyText: String, sub: String?, subMono: Boolean, action: String, warn: Boolean, onClick: () -> Unit) {
    val c = Eu.c
    val shape = RoundedCornerShape(EuDimens.rInner)
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.listRow)
            .clip(shape)
            .border(1.dp, if (warn) c.warn else c.hairStrong, shape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (item != null) {
            val meta = ItemMeta.of(item)
            CategoryTile(SortLetters.tileGlyph(ItemMeta.displayName(item)), meta.category)
        }
        Column(Modifier.weight(1f)) {
            Text(
                item?.let { ItemMeta.displayName(it) } ?: emptyText,
                style = Eu.t.name,
                color = if (item == null) c.warnText else c.fg,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            if (!sub.isNullOrBlank()) {
                Text(sub, style = if (subMono) Eu.t.mono.copy(fontSize = 12.sp) else Eu.t.small, color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Text(action, style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = if (warn && item == null) c.warnText else c.accentText)
        Icon(EuIcons.Right, null, tint = if (warn && item == null) c.warnText else c.accentText, modifier = Modifier.size(18.dp))
    }
}

/** 租约框：这台机器多久内不用再问你。选项和默认值照 [ApprovalPolicy.leaseOptionsFor]。 */
@Composable
private fun LeaseBox(req: PendingRequest, onSelectLease: (String, Int) -> Unit) {
    val choices = ApprovalPolicy.leaseOptionsFor(req)
    if (choices.isEmpty()) return
    val c = Eu.c
    val revocable = ApprovalPolicy.isRevocableLease(req)
    Column(
        Modifier
            .padding(top = 14.dp)
            .fillMaxWidth()
            .clip(RoundedCornerShape(EuDimens.rInner))
            .background(c.accentQuiet)
            .padding(14.dp),
    ) {
        Text("这台机器多久内不用再问你", style = Eu.t.body.copy(fontWeight = FontWeight.SemiBold), color = c.fg, modifier = Modifier.padding(bottom = 10.dp))
        EuSegmented(
            choices.map { it.second.substringBefore("（") },
            choices.indexOfFirst { it.first == req.selectedLeaseTtl }.coerceAtLeast(0),
            { i -> onSelectLease(req.request_id, choices[i].first) },
            label = "免批时长",
        )
        Text(
            if (revocable) "只给不落盘的请求，随时能在“已授权租约”里吊销。" else "只记在那台机器的内存里，只能比它要的短。",
            style = Eu.t.small,
            color = c.accentText,
            modifier = Modifier.padding(top = 10.dp),
        )
    }
}

/** 值的开头：遮着，按住看一眼（读屏点一下看 5 秒）；只显示前 240 个字符。 */
@Composable
private fun ValuePeek(value: String) {
    val c = Eu.c
    val (shown, holdMod) = rememberHoldReveal()
    Column(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .background(c.raised)
            .then(holdMod)
            .semantics(mergeDescendants = true) { contentDescription = "值的开头，按住看一眼"; role = Role.Button }
            .padding(horizontal = 14.dp, vertical = 12.dp),
    ) {
        Flip(
            shown && value.isNotBlank(),
            {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(if (value.isBlank()) "这一栏是空的" else "••••••••", style = Eu.t.mono, color = c.muted, modifier = Modifier.weight(1f))
                    if (value.isNotBlank()) {
                        Icon(EuIcons.Eye, null, tint = c.muted, modifier = Modifier.size(18.dp))
                        Text("按住看一眼", style = Eu.t.small, color = c.muted)
                    }
                }
            },
            { Text(value.take(PREVIEW_CAP), style = Eu.t.mono, color = c.fg, maxLines = 4, overflow = TextOverflow.Ellipsis) },
        )
    }
    if (value.isNotBlank()) {
        Text(
            buildString {
                append("共 ${value.length} 个字符")
                val lines = value.count { it == '\n' } + 1
                if (lines > 1) append("，$lines 行")
                if (value.length > PREVIEW_CAP) append("，只显示开头")
            },
            style = Eu.t.small,
            color = c.muted,
        )
    }
}

/** 批准页上最多预览多少个字符；再长就截断，只报总长度。 */
private const val PREVIEW_CAP = 240

@Composable
private fun Hint(text: String) {
    Text(text, style = Eu.t.small, color = Eu.c.muted, modifier = Modifier.padding(top = 10.dp))
}

// ---------- 队列行、空、加载 ----------

@Composable
private fun QueueRow(entry: PendingQueue.Entry, now: Long, onClick: () -> Unit) {
    val c = Eu.c
    val (icon, title, sub, remain) = when (entry) {
        is PendingQueue.Join -> QueueText(EuIcons.Userplus, entry.req.name, "新设备申请加入", entry.req.remainingSeconds(now))
        is PendingQueue.Req -> {
            val r = entry.req
            when {
                ApprovalPolicy.isPutRequest(r) -> QueueText(EuIcons.Upload, r.item, "${who(r)}，要写入保险库", r.remainingSeconds(now))
                ReservedItem.isListRequest(r.item) -> QueueText(EuIcons.List, "列出条目名", who(r), r.remainingSeconds(now))
                ReservedItem.isBundleRequest(r.item) -> QueueText(EuIcons.Layers, "${r.bundleRows.size} 个条目一起要", who(r), r.remainingSeconds(now))
                r.mode == "sign" -> QueueText(EuIcons.Terminal, "SSH 证书", who(r), r.remainingSeconds(now))
                ApprovalPolicy.isDiskWrite(r) -> QueueText(EuIcons.Disk, r.item, "${who(r)}，会写到磁盘", r.remainingSeconds(now))
                else -> QueueText(EuIcons.CatKey, r.item, who(r), r.remainingSeconds(now))
            }
        }
    }
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.listRow)
            .euCard(RoundedCornerShape(EuDimens.rCard), c)
            .clip(RoundedCornerShape(EuDimens.rCard))
            .clickable(role = Role.Button, onClickLabel = "先处理它", onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(Modifier.size(EuDimens.tile).clip(RoundedCornerShape(EuDimens.rCtrl)).background(c.fgSoft), contentAlignment = Alignment.Center) {
            Icon(icon, null, tint = c.muted, modifier = Modifier.size(22.dp))
        }
        Column(Modifier.weight(1f)) {
            Text(title, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(sub, style = Eu.t.small, color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        Countdown(remain, remain <= 30)
    }
}

private data class QueueText(val icon: ImageVector, val title: String, val sub: String, val remain: Int)

@Composable
private fun EmptyPendingCard(timedOut: Boolean, onRefresh: () -> Unit) {
    val c = Eu.c
    Column(
        Modifier.fillMaxWidth().euCard(RoundedCornerShape(EuDimens.rCard), c),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (timedOut) StatusChip("刚才有请求超时了", Tone.Warn, icon = EuIcons.Clock, modifier = Modifier.padding(top = 20.dp))
        EmptyState(
            EuIcons.Inbox,
            "现在没有要你批准的请求",
            "App 开着时，新的请求会自己出现在这里；关着时会发通知。",
        ) { EuButton("刷新一下", onRefresh, style = BtnStyle.Soft, icon = EuIcons.Refresh) }
    }
}

@Composable
private fun SkeletonRequestCard() {
    val c = Eu.c
    Column(
        Modifier
            .fillMaxWidth()
            .euCard(RoundedCornerShape(EuDimens.rCard), c)
            .padding(18.dp)
            .semantics { contentDescription = "正在取待批准的请求" },
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        SkeletonBar(0.45f)
        SkeletonBar(0.7f, height = 18.dp)
        SkeletonBar(1f, height = 4.dp)
        Spacer(Modifier.height(4.dp))
        SkeletonBar(0.9f)
        SkeletonBar(0.6f)
        Spacer(Modifier.height(8.dp))
        SkeletonBar(1f, height = 52.dp)
    }
}

// ---------- 已放行 ----------

/**
 * 队列清空后的「已放行」：对勾、条目 → 请求方、值是怎么封的；设了自动关闭就说几秒后关。
 */
@Composable
fun ApprovedScreen(item: String, requester: String, autoCloseSeconds: Int, onBack: () -> Unit) {
    val c = Eu.c
    val list = ReservedItem.isListRequest(item)
    val reduce = LocalReduceMotion.current
    val pop = remember { Animatable(if (reduce) 1f else 0.6f) }
    LaunchedEffect(Unit) { if (!reduce) pop.animateTo(1f, EuMotion.spec(EuMotion.DONE, false)) }
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    EuPage {
        Column(
            Modifier.fillMaxSize().padding(horizontal = EuDimens.page).padding(bottom = navBottom + 24.dp),
            verticalArrangement = Arrangement.Center,
        ) {
            Column(
                Modifier.fillMaxWidth().euCard(RoundedCornerShape(EuDimens.rCard), c).padding(horizontal = 20.dp, vertical = 28.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Box(
                    Modifier.size(88.dp).graphicsLayer { scaleX = pop.value; scaleY = pop.value }.clip(CircleShape).background(c.okQuiet),
                    contentAlignment = Alignment.Center,
                ) { Icon(EuIcons.Check, null, tint = c.okText, modifier = Modifier.size(44.dp)) }
                Text("已放行", style = Eu.t.display, color = c.fg, modifier = Modifier.padding(top = 18.dp).semantics { heading() })
                Text(
                    "${if (list) "名单" else item} → $requester",
                    style = Eu.t.mono,
                    color = c.muted,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 8.dp),
                )
                Text(
                    if (list) "只有条目名，没有任何值离开手机。" else "值已用这次请求的临时公钥封好，网关只转发、解不开。",
                    style = Eu.t.body,
                    color = c.fg,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 14.dp),
                )
                if (autoCloseSeconds > 0) {
                    Text("$autoCloseSeconds 秒后自动关闭 App", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(top = 8.dp))
                }
                EuButton("回凭据库", onBack, style = BtnStyle.Soft, wide = true, modifier = Modifier.padding(top = 22.dp))
            }
        }
    }
}

// ---------- 小工具 ----------

private fun who(req: PendingRequest): String = req.requester.ifBlank { "请求方" }

private fun namesOf(item: VaultItem): List<String> =
    listOf(item.name.lowercase()) + item.aliases.map { it.lowercase() }

private fun mmss(seconds: Int): String {
    val s = seconds.coerceAtLeast(0)
    return "${s / 60}:${(s % 60).toString().padStart(2, '0')}"
}
