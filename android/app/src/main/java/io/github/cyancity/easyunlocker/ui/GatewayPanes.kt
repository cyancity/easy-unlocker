package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.VaultSession
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.deviceDate
import kotlinx.coroutines.delay

/** 显示用：去掉协议头，空值给个占位。 */
fun gatewayHost(url: String): String =
    url.removePrefix("https://").removePrefix("http://").trimEnd('/').ifBlank { "未设置" }

// ---------- 网关列表 ----------

/** 网关列表：一台网关一条，能加、能切、能删。切网关不动本地条目。 */
@Composable
fun PairingsPane(
    state: UiState,
    onAdd: () -> Unit,
    onSwitch: (String) -> Unit,
    onOpenPending: (String) -> Unit,
    onMenu: (String) -> Unit,
    onBack: () -> Unit,
) {
    SubPage("设置", "网关", onBack, actions = { EuIconButton(EuIcons.Plus, "添加网关", onAdd) }) {
        Intro("请求从哪台网关进来，就在那台上批准。切换网关只换「往哪儿发」，本地条目不受影响。")
        if (state.pairings.isEmpty()) {
            CardBox {
                EmptyState(EuIcons.Server, "还没有网关", "贴一台 Broker 的地址和 pairing token，手机才能收到批准请求。") {
                    EuButton("添加网关", onAdd, style = BtnStyle.Primary, icon = EuIcons.Plus)
                }
            }
        } else {
            CardBox {
                state.pairings.forEachIndexed { i, pairing ->
                    if (i > 0) Hair()
                    GatewayRow(
                        pairing = pairing,
                        active = pairing.id == state.activePairingId,
                        // 其它网关攒着的待批准：批准必须在收到请求的那台上做，所以这里直接切过去
                        pending = state.otherPending.firstOrNull { it.pairingId == pairing.id }?.count ?: 0,
                        onSwitch = { onSwitch(pairing.id) },
                        onOpenPending = { onOpenPending(pairing.id) },
                        onMenu = { onMenu(pairing.id) },
                    )
                }
            }
        }
    }
}

@Composable
private fun GatewayRow(
    pairing: Pairing,
    active: Boolean,
    pending: Int,
    onSwitch: () -> Unit,
    onOpenPending: () -> Unit,
    onMenu: () -> Unit,
) {
    val c = Eu.c
    // 上下排：名字和「当前」一行，地址整段折行不截，待批准/切换放第三行（M12）。
    Column(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp, top = 12.dp, bottom = 12.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(
                    pairing.name,
                    style = Eu.t.name,
                    color = c.fg,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (active) StatusChip("当前", Tone.Ok, icon = EuIcons.Check)
            }
            EuIconButton(EuIcons.More, "网关操作", onMenu, tint = c.muted)
        }
        Text(
            gatewayHost(pairing.url),
            style = Eu.t.mono,
            color = c.muted,
            modifier = Modifier.padding(top = 2.dp),
        )
        when {
            active -> {}
            pending > 0 -> Box(Modifier.padding(top = 8.dp).semantics { contentDescription = "切到这台网关，看 $pending 条待批准" }) {
                EuButton("$pending 条待批准", onOpenPending, style = BtnStyle.Soft)
            }
            else -> Box(Modifier.padding(top = 8.dp).semantics { contentDescription = "切到这台网关" }) { EuButton("切换", onSwitch) }
        }
    }
}

// ---------- 添加网关 ----------

@Composable
fun PairPane(onBack: () -> Unit, onPair: (String, String, String) -> Unit, error: String, busy: Boolean = false) {
    var url by remember { mutableStateOf("") }
    var token by remember { mutableStateOf("") }
    var name by remember { mutableStateOf("") }
    SubPage("取消", "添加网关", onBack, backIcon = EuIcons.X) {
        Intro("一台 Broker 就是一个网关。可以同时加多台，随时切换，互不影响。")
        CardBox {
            Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(16.dp)) {
                EuTextField(name, { name = it }, label = "网关名", placeholder = "my-vps / cf-worker", hint = "不填就用地址里的主机名。")
                EuTextField(url, { url = it }, label = "Broker 地址", placeholder = "https://broker.example.com", mono = true)
                EuTextField(token, { token = it }, label = "pairing token", mono = true, secret = true, error = error.ifBlank { null })
            }
        }
        // 提交中按钮转圈并禁用，免得连点配出两条（7.6 顺手修）。
        EuButton(
            if (busy) "正在配对" else "配对并添加",
            { onPair(url, token, name) },
            style = BtnStyle.Primary,
            wide = true,
            busy = busy,
        )
    }
}

// ---------- 设备 ----------

private fun deviceMeta(device: PairedDevice): String {
    val used = if (device.lastUsedAt.isBlank()) "从没用过" else "最后用于 ${deviceDate(device.lastUsedAt)}"
    return "$used，${deviceDate(device.expiresAt)} 到期"
}

@Composable
fun DevicesPane(
    state: UiState,
    onBack: () -> Unit,
    onAdd: (String) -> Unit,
    onScan: () -> Unit,
    onRenew: () -> Unit,
    onRename: (String, PairedDevice) -> Unit,
    onRevoke: (String, PairedDevice) -> Unit,
    onDismissCode: () -> Unit,
    onGenerateJoinLink: (Boolean) -> Unit,
    onDeleteJoinLink: () -> Unit,
    onOpenLeases: () -> Unit,
    onToast: (String) -> Unit,
    nowOverride: Long? = null,
) {
    val c = Eu.c
    var now by remember { mutableLongStateOf(nowOverride ?: System.currentTimeMillis()) }
    // 配对码倒计时每秒走一次（原来只在进页面时算一次，7.6 顺手修）。
    LaunchedEffect(state.pairCode, state.pairCodeExpiresAt, nowOverride) {
        if (nowOverride != null) return@LaunchedEffect
        while (state.pairCode.isNotBlank()) {
            now = System.currentTimeMillis()
            if (now >= state.pairCodeExpiresAt) break
            delay(1000)
        }
    }
    val codeLeft = ((state.pairCodeExpiresAt - now) / 1000).coerceAtLeast(0)
    val activeId = state.activePairingId

    SubPage("设置", "设备", onBack) {
        Intro("外部设备是发起取凭据请求的一方；设备令牌 180 天有效，随时可以撤销。")
        if (state.pairCode.isNotBlank()) {
            PairCodeCard(state, codeLeft, onToast)
            if (codeLeft <= 0) {
                EuButton("重新生成配对码", { onAdd(state.pairCodeRole.ifBlank { "requester" }) }, style = BtnStyle.Primary, wide = true, icon = EuIcons.Refresh)
            } else {
                EuButton("收起配对码", onDismissCode, wide = true)
            }
        } else {
            Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                EuButton("扫码配对桌面", onScan, style = BtnStyle.Primary, wide = true, icon = EuIcons.Laptop)
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    EuButton("添加设备", { onAdd("requester") }, Modifier.weight(1f), icon = EuIcons.Plus)
                    EuButton("配对桌面批准端", { onAdd("approver") }, Modifier.weight(1f))
                }
                Text("「添加设备」生成一次性配对码，给命令行用；「配对桌面批准端」给桌面 GUI 用。", style = Eu.t.small, color = c.muted, modifier = Modifier.padding(horizontal = 4.dp))
            }
        }
        JoinLinkCard(state.joinLinkUrl, onGenerateJoinLink, onDeleteJoinLink, onToast)
        CardBox {
            Row(
                Modifier
                    .fillMaxWidth()
                    .clickable(role = Role.Button, onClick = onOpenLeases)
                    .padding(start = 16.dp, end = 12.dp, top = 14.dp, bottom = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Icon(EuIcons.Link, null, tint = c.muted, modifier = Modifier.size(22.dp))
                Column(Modifier.weight(1f)) {
                    Text("已授权租约", style = Eu.t.name, color = c.fg)
                    Text(
                        if (state.leases.isEmpty()) "按机器查看，或一键吊销免批租约" else "现在 ${state.leases.size} 条免批租约，点进去管理和吊销",
                        style = Eu.t.small,
                        color = c.muted,
                    )
                }
                Icon(EuIcons.Right, null, tint = c.muted, modifier = Modifier.size(20.dp))
            }
        }
        // 设备属于各自的网关：一台一组，看全再决定撤销哪条。本机那台只在当前网关单独标出
        // （续期 / 登出这台只对当前网关有意义），别的网关一律按普通行列出。
        // 网关、设备都按 id 包 key：刷新后列表挪位，确认态不会落到别的设备上（审查 P1-1）。
        state.pairings.forEach { pairing -> key(pairing.id) {
            val devices = state.devicesByPairing[pairing.id].orEmpty()
            val error = state.devicesErrorByPairing[pairing.id]
            val isActive = pairing.id == activeId
            DeviceGroupHeader(pairing, isActive)
            when {
                error != null -> Notice(Tone.Danger, "读不到这台网关的设备", body = error)
                devices.isEmpty() && state.devicesLoading -> SkeletonCards()
                devices.isEmpty() -> CardBox {
                    Text("这台网关上还没有设备", style = Eu.t.body, color = c.muted, modifier = Modifier.padding(16.dp))
                }
                else -> CardBox {
                    val self = if (isActive) devices.firstOrNull { it.current } else null
                    if (self != null) {
                        key(self.id) { SelfDeviceRow(self, onRenew, { onRename(pairing.id, self) }, { onRevoke(pairing.id, self) }) }
                    }
                    devices.filterNot { it.id == self?.id }.forEachIndexed { i, device ->
                        key(device.id) {
                            if (self != null || i > 0) Hair()
                            ExternalDeviceRow(device, { onRename(pairing.id, device) }, { onRevoke(pairing.id, device) })
                        }
                    }
                }
            }
        } }
    }
}

@Composable
private fun PairCodeCard(state: UiState, codeLeft: Long, onToast: (String) -> Unit) {
    val c = Eu.c
    val context = LocalContext.current
    var copied by remember { mutableStateOf(false) }
    LaunchedEffect(copied) {
        if (copied) {
            delay(2500)
            copied = false
        }
    }
    CardBox {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text(
                if (state.pairCodeRole == "approver") "一次性配对码，给桌面批准端" else "一次性配对码",
                style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold),
                color = c.muted,
            )
            Text(
                state.pairCode,
                style = Eu.t.mono.copy(fontSize = 28.sp, lineHeight = 36.sp, letterSpacing = 2.sp, fontWeight = FontWeight.SemiBold),
                color = if (codeLeft > 0) c.accentText else c.muted,
                textAlign = TextAlign.Center,
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(EuDimens.rCtrl))
                    .background(c.accentQuiet)
                    .padding(vertical = 16.dp)
                    .semantics { contentDescription = "配对码 " + state.pairCode.toList().joinToString(" ") },
            )
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (codeLeft > 0) {
                    StatusChip("还剩 ${codeLeft / 60}:${(codeLeft % 60).toString().padStart(2, '0')}，只能用一次", Tone.Ok, icon = EuIcons.Clock)
                } else {
                    StatusChip("已过期，重新生成一个", Tone.Warn, icon = EuIcons.Alert)
                }
                Box(Modifier.weight(1f))
                // 复制走敏感剪贴板，30 秒后自动清空。
                EuButton(
                    "复制",
                    {
                        VaultSession.copySensitive(context, "easy-unlocker-pair", state.pairCode)
                        copied = true
                        onToast("配对码已复制，30 秒后清空")
                    },
                    style = BtnStyle.Text,
                    icon = EuIcons.Copy,
                    done = copied,
                    enabled = codeLeft > 0,
                )
            }
            if (state.pairCodeRole == "approver") {
                Text("在桌面端 easy-unlocker 的「配对」里输入这个码，桌面就能直接批准请求、同步本库。", style = Eu.t.body, color = c.muted)
            } else {
                Text("在新机器上运行：", style = Eu.t.body, color = c.muted)
                MonoBlock("easyGet pair --broker ${state.brokerUrl} --code ${state.pairCode}")
            }
            Text("换来的设备令牌 180 天有效，随时可以在这里撤销。", style = Eu.t.small, color = c.muted)
        }
    }
}

@Composable
private fun DeviceGroupHeader(pairing: Pairing, active: Boolean) {
    Row(
        Modifier.fillMaxWidth().padding(start = 4.dp, end = 4.dp, top = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(pairing.name, style = Eu.t.small.copy(fontWeight = FontWeight.SemiBold), color = Eu.c.fg, maxLines = 2, overflow = TextOverflow.Ellipsis)
        if (active) StatusChip("当前", Tone.Ok, icon = EuIcons.Check)
        Text(
            gatewayHost(pairing.url),
            style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize),
            color = Eu.c.muted,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun SelfDeviceRow(device: PairedDevice, onRenew: () -> Unit, onRename: () -> Unit, onLogout: () -> Unit) {
    val c = Eu.c
    // 360 宽下「确认登出」和续期、改名挤不下：进确认态时先把另两个收起来（M11）。
    var armed by remember(device.id) { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().padding(start = 16.dp, end = 12.dp, top = 14.dp, bottom = 10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Icon(EuIcons.Phone, null, tint = c.muted, modifier = Modifier.size(22.dp))
            Text(device.name.ifBlank { "这台手机" }, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            StatusChip("这台手机，审批端", Tone.Accent)
        }
        Text(deviceMeta(device), style = Eu.t.small, color = c.muted, modifier = Modifier.padding(start = 30.dp, top = 4.dp))
        Row(Modifier.padding(start = 18.dp, top = 6.dp), verticalAlignment = Alignment.CenterVertically) {
            if (!armed) {
                EuButton("续期 180 天", onRenew, style = BtnStyle.Text)
                EuButton("改名", onRename, style = BtnStyle.Text)
                Box(Modifier.weight(1f))
            }
            // 登出这台：原地确认，照旧要第二下。
            InlineConfirm(
                "登出这台",
                "确认登出",
                onLogout,
                resetKey = device.id,
                armedState = armed,
                onArmedChange = { armed = it },
            )
        }
    }
}

@Composable
private fun ExternalDeviceRow(device: PairedDevice, onRename: () -> Unit, onRevoke: () -> Unit) {
    val c = Eu.c
    var armed by remember(device.id) { mutableStateOf(false) }
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 8.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Icon(if (device.role == "requester") EuIcons.Terminal else EuIcons.Laptop, null, tint = c.muted, modifier = Modifier.size(22.dp))
        Column(Modifier.weight(1f)) {
            Text(device.name.ifBlank { "没起名的设备" }, style = Eu.t.name, color = c.fg, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(deviceMeta(device), style = Eu.t.small, color = c.muted)
        }
        if (!armed) EuButton("改名", onRename, style = BtnStyle.Text)
        InlineConfirm("撤销", "确认撤销", onRevoke, resetKey = device.id, armedState = armed, onArmedChange = { armed = it })
    }
}

// ---------- 推送式加入链接 ----------

@Composable
fun JoinLinkCard(
    joinLinkUrl: String,
    onGenerate: (Boolean) -> Unit,
    onDelete: () -> Unit,
    onToast: (String) -> Unit,
) {
    val c = Eu.c
    val context = LocalContext.current
    var copied by remember { mutableStateOf(false) }
    LaunchedEffect(copied) {
        if (copied) {
            delay(2500)
            copied = false
        }
    }
    CardBox {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Icon(EuIcons.Userplus, null, tint = c.muted, modifier = Modifier.size(22.dp))
                Text("推送式加入链接", style = Eu.t.name.copy(fontWeight = FontWeight.SemiBold), color = c.fg)
            }
            Text("新机器运行 easyGet join <链接>，就会推到这台手机上等你批准，不用抄配对码。", style = Eu.t.body, color = c.muted)
            if (joinLinkUrl.isNotBlank()) {
                MonoBlock(joinLinkUrl, onCopy = {
                    VaultSession.copySensitive(context, "easy-unlocker-join", joinLinkUrl)
                    copied = true
                    onToast("加入链接已复制，30 秒后清空")
                }, copyLabel = if (copied) "已复制" else "复制")
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    EuButton("轮换链接", { onGenerate(true) }, style = BtnStyle.Text)
                    InlineConfirm("作废链接", "确认作废", onDelete, resetKey = joinLinkUrl)
                }
            } else {
                EuButton("生成加入链接", { onGenerate(false) }, style = BtnStyle.Soft, icon = EuIcons.Link, wide = true)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    EuButton("轮换链接", { onGenerate(true) }, style = BtnStyle.Text)
                    // 重开 App 后链接不在内存里，这里是常态：作废同样要点两次（审查 P1-2）。
                    InlineConfirm("作废现有链接", "确认作废", onDelete, resetKey = joinLinkUrl)
                }
            }
        }
    }
}
