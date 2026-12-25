package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.ui.platform.LocalContext
import io.github.cyancity.easyunlocker.VaultSession
import androidx.compose.ui.text.AnnotatedString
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
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.HistoryEntry
import io.github.cyancity.easyunlocker.data.ImportOption
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.VaultAuthFlow
import io.github.cyancity.easyunlocker.data.deviceDate
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

@Composable
fun SettingsPane(
    state: UiState,
    onGateways: () -> Unit,
    onDevices: () -> Unit,
    onLeases: () -> Unit,
    onDiskWrites: () -> Unit,
    onHistory: () -> Unit,
    onExport: () -> Unit,
    onImport: () -> Unit,
    onImportVault: () -> Unit,
    onHaptics: (Boolean) -> Unit,
    onSound: (Boolean) -> Unit,
    onAutoClose: () -> Unit,
    onAutoLock: () -> Unit,
    onEnableBiometricSeal: () -> Unit,
    onPassword: () -> Unit,
) {
    Column(Modifier.fillMaxSize()) {
        PageTitle("设置")
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState()),
        ) {
            HairList {
                SettingRow(
                    label = "网关",
                    value = when {
                        state.pairings.isEmpty() -> "未配对"
                        state.pairings.size > 1 -> "${state.deviceName} · 共 ${state.pairings.size} 个"
                        else -> state.deviceName.ifBlank { gatewayHost(state.brokerUrl) }
                    },
                    onClick = onGateways,
                )
                SettingRow(
                    label = "设备",
                    value = when {
                        state.devices.isEmpty() -> "配对码与设备管理"
                        else -> "${state.devices.size} 台已配对"
                    },
                    onClick = onDevices,
                )
                SettingRow(
                    label = "已授权租约",
                    value = if (state.leases.isEmpty()) "查看与一键吊销" else "${state.leases.size} 条活跃",
                    onClick = onLeases,
                )
                SettingRow(
                    label = "落盘记录",
                    value = if (state.diskWriteEvents.isEmpty()) "近 7 天审计" else "${state.diskWriteEvents.size} 条",
                    onClick = onDiskWrites,
                )
                SettingRow(
                    label = "指纹封存",
                    value = if (state.canFingerprint) "已启用" else "未启用 · 立即启用",
                    onClick = onEnableBiometricSeal,
                )
                SettingRow(
                    label = "解锁密码",
                    value = if (state.hasPassword) "已设置" else "未设置",
                    onClick = onPassword,
                )
                SettingRow(
                    label = "自动上锁",
                    value = state.autoLock.summary,
                    onClick = onAutoLock,
                )
                SettingRow(
                    label = "批准记录",
                    value = if (state.history.isEmpty()) "" else "${state.history.size} 条",
                    onClick = onHistory,
                )
                SettingRow(
                    label = "批准后自动关闭",
                    value = if (state.autoCloseSeconds <= 0) "不关闭" else "${state.autoCloseSeconds} 秒",
                    onClick = onAutoClose,
                )
                SettingRow(
                    label = "导出密文备份",
                    value = if (state.lastExportAt.isBlank()) "" else "上次 ${state.lastExportAt}",
                    onClick = onExport,
                )
                SettingRow(
                    label = "导入密文备份",
                    value = "覆盖当前库 · 需要恢复码",
                    onClick = onImportVault,
                )
                SettingRow(
                    label = "导入 Bitwarden 备份",
                    value = "仅支持 JSON" + (if (state.lastImportAt.isBlank()) "" else " · 上次 ${state.lastImportAt}"),
                    onClick = onImport,
                )
                SettingRow(
                    label = "放行时震动",
                    onClick = { onHaptics(!state.haptics) },
                    trailing = { SwitchTrack(state.haptics) },
                )
                SettingRow(
                    label = "放行时提示音",
                    onClick = { onSound(!state.sound) },
                    trailing = { SwitchTrack(state.sound) },
                )
                SettingRow(label = "推送", value = "FCM", last = true)
            }
            Text(
                "恢复码只在创建时展示一次，不以明文保存在设备上。",
                color = Tokens.muted,
                fontFamily = FontFamily.Monospace,
                fontSize = 11.sp,
                modifier = Modifier.padding(bottom = 22.dp, top = 24.dp),
            )
        }
    }
}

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
    Column(Modifier.fillMaxSize()) {
        AppBar("网关", onBack, trailing = { AddBtn(onAdd) })
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState()),
        ) {
            Text(
                "请求从哪台网关进来，就在那台上批准。切换网关只换「往哪儿发」，本地条目不受影响。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(bottom = 16.dp),
            )
            if (state.pairings.isEmpty()) {
                Column(
                    Modifier.fillMaxWidth().padding(top = 36.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    Icon(UnlockerIcons.Phone, contentDescription = null, tint = Tokens.dim, modifier = Modifier.size(30.dp))
                    Text("还没有网关", color = Tokens.fg, fontSize = 20.sp, fontWeight = W650, lineHeight = 28.sp)
                    Text(
                        "贴一台 Broker 的地址和 pairing token，手机才能收到批准请求。",
                        color = Tokens.muted,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.padding(horizontal = 16.dp),
                    )
                    QuietButton("添加网关", modifier = Modifier.padding(top = 4.dp).fillMaxWidth(0.55f), onClick = onAdd)
                }
            } else {
                HairList {
                    state.pairings.forEachIndexed { i, pairing ->
                        GatewayRow(
                            pairing = pairing,
                            active = pairing.id == state.activePairingId,
                            // 其它网关攒着的待批准：批准必须在收到请求的那台上做，所以这里直接切过去
                            pending = state.otherPending.firstOrNull { it.pairingId == pairing.id }?.count ?: 0,
                            last = i == state.pairings.lastIndex,
                            onSwitch = { onSwitch(pairing.id) },
                            onOpenPending = { onOpenPending(pairing.id) },
                            onMenu = { onMenu(pairing.id) },
                        )
                    }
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
    last: Boolean,
    onSwitch: () -> Unit,
    onOpenPending: () -> Unit,
    onMenu: () -> Unit,
) {
    Row(
        Modifier.fillMaxWidth().height(Dimens.listRow).padding(vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f).padding(end = 8.dp)) {
            Text(
                pairing.name,
                color = Tokens.fg,
                fontFamily = FontFamily.Monospace,
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                gatewayHost(pairing.url),
                color = Tokens.muted,
                fontFamily = FontFamily.Monospace,
                fontSize = 12.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(top = 3.dp),
            )
        }
        if (active) {
            Chip("当前", ok = true)
        } else if (pending > 0) {
            Box(
                Modifier
                    .height(36.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(Tokens.warn.copy(alpha = 0.14f))
                    .border(1.dp, Tokens.warn, RoundedCornerShape(999.dp))
                    .clickable(role = Role.Button, onClick = onOpenPending)
                    .semantics { contentDescription = "切到此网关并查看待批准" }
                    .padding(horizontal = 12.dp)
                    .focusRing(18.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text("$pending 条待批准", color = Tokens.warnText, fontSize = 13.sp, fontWeight = W650)
            }
        } else {
            Box(
                Modifier
                    .height(36.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .border(1.dp, Tokens.borderStrong, RoundedCornerShape(999.dp))
                    .clickable(role = Role.Button, onClick = onSwitch)
                    .semantics { contentDescription = "切到此网关" }
                    .padding(horizontal = 13.dp)
                    .focusRing(18.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text("切换", color = Tokens.fg, fontSize = 13.sp, fontWeight = W650)
            }
        }
        Box(Modifier.size(6.dp))
        IconBtn(UnlockerIcons.More, "网关操作", onMenu)
    }
    if (!last) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
}

@Composable
fun GatewayMenuSheet(onRename: () -> Unit, onDelete: () -> Unit) {
    Text("网关操作", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 12.dp))
    HairList {
        Box(
            Modifier
                .fillMaxWidth()
                .height(60.dp)
                .clickable(role = Role.Button, onClick = onRename)
                .padding(vertical = 12.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            Text("改个名字", color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650)
        }
        Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
        Box(
            Modifier
                .fillMaxWidth()
                .height(60.dp)
                .clickable(role = Role.Button, onClick = onDelete)
                .padding(vertical = 12.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            Text("移除这台网关", color = Tokens.dangerText, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650)
        }
    }
}

@Composable
fun RenameGatewaySheet(current: String, onConfirm: (String) -> Unit, onCancel: () -> Unit) {
    var name by remember(current) { mutableStateOf(current) }
    Text("改个名字", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(horizontal = 6.dp))
    Text(
        "只改这台手机上的显示名；请求从哪台来、往哪台批都不受影响。",
        color = Tokens.muted,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 16.dp),
    )
    Field(name, { name = it }, "网关名", mono = false, placeholder = "my-vps / cf-worker")
    PrimaryButton("保存") { onConfirm(name) }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

@Composable
fun RenameDeviceSheet(current: String, onConfirm: (String) -> Unit, onCancel: () -> Unit) {
    var name by remember(current) { mutableStateOf(current) }
    Text("改个名字", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(horizontal = 6.dp))
    Text(
        "改的是 Broker 上的设备名，设备列表里所有人都看到新名字。",
        color = Tokens.muted,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 16.dp),
    )
    Field(name, { name = it }, "设备名", mono = false, placeholder = "my-laptop")
    PrimaryButton("保存") { onConfirm(name) }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

@Composable
fun ConfirmRemoveGatewaySheet(name: String, onConfirm: () -> Unit, onCancel: () -> Unit) {
    Text("移除 $name？", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(horizontal = 6.dp))
    Text(
        "只是不再往这台网关收/批请求；本地条目和另一台网关都不受影响。以后要用可以重新添加。",
        color = Tokens.muted,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 18.dp),
    )
    Box(
        Modifier
            .fillMaxWidth()
            .height(Dimens.mainButton)
            .clip(RoundedCornerShape(Dimens.rButton))
            .background(Tokens.danger)
            .clickable(role = Role.Button, onClick = onConfirm)
            .focusRing(Dimens.rButton),
        contentAlignment = Alignment.Center,
    ) {
        Text("移除", color = Tokens.onDanger, fontSize = 16.sp, fontWeight = W650)
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

private enum class PasswordVerifyMode {
    OLD_PASSWORD,
    BIOMETRIC,
    DEVICE_CREDENTIAL,
    RECOVERY_CODE,
}

/**
 * 解锁密码的设置/更换/清除。
 *
 * - 已有密码：更换或清除前必须验证当前旧密码或强指纹；恢复码不能直接换/清已有密码，
 *   忘了旧密码：先导出密文备份，再导入它并填恢复码，即可重设（有可用强指纹也可验证后直接清除重设）。
 * - 尚未设密码：首次设置前必须验证强指纹、系统锁屏或恢复码（无指纹无锁屏直接走恢复码）。
 * - 所有密码与恢复码明文只活在本弹层的 remember 里（不进 state、不进 rememberSaveable），提交后立刻清空。
 */
@Composable
fun PasswordSheet(
    hasPassword: Boolean,
    canBiometric: Boolean,
    canDeviceCredential: Boolean,
    error: String,
    busy: Boolean,
    onTyping: () -> Unit,
    onChangeWithOldPassword: (oldPassword: String, newPassword: String, confirm: String) -> Unit,
    onClearWithOldPassword: (oldPassword: String) -> Unit,
    onChangeWithBiometric: (newPassword: String, confirm: String) -> Unit,
    onClearWithBiometric: () -> Unit,
    onSetFirstWithDeviceCredential: (newPassword: String, confirm: String) -> Unit,
    onChangeWithRecoveryCode: (recoveryCode: String, newPassword: String, confirm: String) -> Unit,
    onCancel: () -> Unit,
) {
    val defaultMode = remember(hasPassword, canBiometric, canDeviceCredential) {
        when {
            hasPassword -> PasswordVerifyMode.OLD_PASSWORD
            canBiometric -> PasswordVerifyMode.BIOMETRIC
            canDeviceCredential -> PasswordVerifyMode.DEVICE_CREDENTIAL
            else -> PasswordVerifyMode.RECOVERY_CODE
        }
    }
    var mode by remember(hasPassword, canBiometric, canDeviceCredential) { mutableStateOf(defaultMode) }
    var oldPw by remember { mutableStateOf("") }
    var recovery by remember { mutableStateOf("") }
    var pw by remember { mutableStateOf("") }
    var confirm by remember { mutableStateOf("") }

    val availableModes = remember(hasPassword, canBiometric, canDeviceCredential) {
        buildList {
            if (hasPassword) {
                // 已有密码：换/清只认旧密码或强指纹，恢复码不能绕过旧密码。
                add(PasswordVerifyMode.OLD_PASSWORD to "旧密码")
                if (canBiometric) add(PasswordVerifyMode.BIOMETRIC to "指纹")
            } else {
                if (canBiometric) {
                    add(PasswordVerifyMode.BIOMETRIC to "指纹")
                } else if (canDeviceCredential) {
                    add(PasswordVerifyMode.DEVICE_CREDENTIAL to "系统锁屏")
                }
                add(PasswordVerifyMode.RECOVERY_CODE to "恢复码")
            }
        }
    }

    Text(
        if (hasPassword) "更换或清除解锁密码" else "设置解锁密码",
        color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    val subtitle = when {
        hasPassword && canBiometric ->
            "换/清密码前需先验证旧密码或强指纹；恢复码不能直接换或清除已有密码。忘了旧密码：先导出密文备份，再导入它并填恢复码，即可重设。"
        hasPassword ->
            "换/清密码前需先输入当前旧密码；没有可用强指纹时不能用恢复码绕过旧密码。忘了旧密码：先导出密文备份，再导入它并填恢复码，即可重设。"
        canBiometric ->
            "设置解锁密码前需先通过指纹验证（也可改用恢复码）。密码至少 6 位，新建或重导入库后要重设。"
        canDeviceCredential ->
            "设置解锁密码前需先通过系统锁屏验证（也可改用恢复码）。密码至少 6 位，新建或重导入库后要重设。"
        else ->
            "当前设备未开启指纹或系统锁屏，请先输入恢复码验证后再设置解锁密码（至少 6 位）。"
    }
    Text(
        subtitle,
        color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 12.dp),
    )

    if (availableModes.size > 1) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 6.dp, vertical = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            availableModes.forEach { (itemMode, label) ->
                val selected = mode == itemMode
                val shape = RoundedCornerShape(10.dp)
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .clip(shape)
                        .background(if (selected) Tokens.fg else Tokens.surface)
                        .border(1.dp, if (selected) Tokens.fg else Tokens.border, shape)
                        .clickable(enabled = !busy, role = Role.Button) {
                            if (mode != itemMode) {
                                if (error.isNotEmpty()) onTyping()
                                oldPw = ""
                                recovery = ""
                                mode = itemMode
                            }
                        }
                        .padding(vertical = 8.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        label,
                        color = if (selected) Tokens.bg else Tokens.fg,
                        fontSize = 12.sp,
                        fontWeight = if (selected) W650 else FontWeight.Normal,
                    )
                }
            }
        }
        Spacer(Modifier.height(10.dp))
    }

    when (mode) {
        PasswordVerifyMode.OLD_PASSWORD -> {
            Field(
                oldPw,
                {
                    if (error.isNotEmpty()) onTyping()
                    oldPw = it
                },
                "当前旧密码",
                secret = true,
                error = error.isNotEmpty(),
            )
        }
        PasswordVerifyMode.RECOVERY_CODE -> {
            Field(
                recovery,
                {
                    if (error.isNotEmpty()) onTyping()
                    recovery = it
                },
                "保险库恢复码",
                secret = true,
                error = error.isNotEmpty(),
            )
        }
        PasswordVerifyMode.BIOMETRIC, PasswordVerifyMode.DEVICE_CREDENTIAL -> Unit
    }

    Field(
        pw,
        {
            if (error.isNotEmpty()) onTyping()
            pw = it
        },
        if (hasPassword) "新解锁密码" else "解锁密码",
        secret = true,
    )
    Field(
        confirm,
        {
            if (error.isNotEmpty()) onTyping()
            confirm = it
        },
        "再输一次",
        secret = true,
    )
    if (confirm.isNotEmpty() && pw != confirm) {
        Text(
            "两次输入不一样",
            color = Tokens.warnText, fontSize = 12.sp, lineHeight = 18.sp,
            modifier = Modifier.padding(start = 6.dp, bottom = 8.dp),
        )
    }
    if (error.isNotEmpty()) {
        Text(
            error,
            color = Tokens.warnText, fontSize = 12.sp, lineHeight = 18.sp,
            modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 10.dp),
        )
    }

    val newPasswordValid = VaultAuthFlow.validatePassword(pw, confirm) == null
    val canSubmitSet = !busy && newPasswordValid && when (mode) {
        PasswordVerifyMode.OLD_PASSWORD -> oldPw.isNotEmpty()
        PasswordVerifyMode.RECOVERY_CODE -> recovery.isNotBlank()
        PasswordVerifyMode.BIOMETRIC, PasswordVerifyMode.DEVICE_CREDENTIAL -> true
    }
    val primaryLabel = when {
        busy -> "验证中…"
        hasPassword && mode == PasswordVerifyMode.BIOMETRIC -> "指纹验证并更新密码"
        hasPassword -> "验证并更新密码"
        mode == PasswordVerifyMode.BIOMETRIC -> "指纹验证并设置密码"
        mode == PasswordVerifyMode.DEVICE_CREDENTIAL -> "锁屏验证并设置密码"
        else -> "恢复码验证并设置密码"
    }
    PrimaryButton(primaryLabel, enabled = canSubmitSet) {
        val nextOld = oldPw
        val nextRecovery = recovery
        val nextPw = pw
        val nextConfirm = confirm
        oldPw = ""
        recovery = ""
        pw = ""
        confirm = ""
        when (mode) {
            PasswordVerifyMode.OLD_PASSWORD -> onChangeWithOldPassword(nextOld, nextPw, nextConfirm)
            PasswordVerifyMode.BIOMETRIC -> onChangeWithBiometric(nextPw, nextConfirm)
            PasswordVerifyMode.DEVICE_CREDENTIAL -> onSetFirstWithDeviceCredential(nextPw, nextConfirm)
            PasswordVerifyMode.RECOVERY_CODE -> onChangeWithRecoveryCode(nextRecovery, nextPw, nextConfirm)
        }
    }
    if (hasPassword) {
        Spacer(Modifier.height(10.dp))
        // 已有密码时可选模式只有旧密码与（有强指纹时）强指纹；恢复码与系统锁屏走不到这里。
        val clearByBiometric = mode == PasswordVerifyMode.BIOMETRIC
        DeclineButton(if (clearByBiometric) "指纹验证并清除密码" else "验证旧密码并清除密码") {
            if (busy) return@DeclineButton
            val nextOld = oldPw
            oldPw = ""
            recovery = ""
            pw = ""
            confirm = ""
            if (clearByBiometric) onClearWithBiometric() else onClearWithOldPassword(nextOld)
        }
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

/**
 * 没有可用指纹时放宽自动上锁：用解锁密码验一次。
 * 密码只活在这个输入框里（不进 state、不进 rememberSaveable），交出去后立即清空。
 * 输错的提示就写在本弹层里（[error]）：Toast 会被这层盖住，用户看不到。
 */
@Composable
fun AutoLockPasswordSheet(
    targetLabel: String,
    error: String,
    onTyping: () -> Unit,
    onConfirm: (String) -> Unit,
    onCancel: () -> Unit,
) {
    var pw by remember { mutableStateOf("") }
    Text(
        "放宽自动上锁",
        color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    Text(
        "改成「$targetLabel」前先输一次解锁密码",
        color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 16.dp),
    )
    Field(
        pw,
        {
            if (error.isNotEmpty()) onTyping()
            pw = it
        },
        "解锁密码",
        secret = true,
        error = error.isNotEmpty(),
    )
    if (error.isNotEmpty()) {
        Text(
            error,
            color = Tokens.warnText, fontSize = 12.sp, lineHeight = 18.sp,
            modifier = Modifier.padding(start = 6.dp, end = 6.dp, top = 8.dp),
        )
    }
    Spacer(Modifier.height(12.dp))
    PrimaryButton("确认", enabled = pw.isNotEmpty()) {
        val next = pw
        pw = ""
        onConfirm(next)
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

/**
 * 已解锁且有密码时，查看旧恢复码前的验身小弹层：可验旧密码或（有强指纹时）强指纹。
 * 旧密码明文只活在弹层自己的 remember 里（不进 state、不进 rememberSaveable），提交后立刻清空；错误提示也写在本弹层内。
 */
@Composable
fun LegacyRecoveryAuthSheet(
    canBiometric: Boolean,
    error: String,
    busy: Boolean,
    onTyping: () -> Unit,
    onSubmitOldPassword: (String) -> Unit,
    onBiometric: () -> Unit,
    onCancel: () -> Unit,
) {
    var oldPw by remember { mutableStateOf("") }
    Text(
        "验证身份以查看旧恢复码",
        color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    Text(
        if (canBiometric) {
            "先输入当前解锁密码，或验证强指纹后再查看旧明文恢复码文件。"
        } else {
            "先输入当前解锁密码后再查看旧明文恢复码文件。"
        },
        color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 14.dp),
    )
    Field(
        oldPw,
        {
            if (error.isNotEmpty()) onTyping()
            oldPw = it
        },
        "当前旧密码",
        secret = true,
        error = error.isNotEmpty(),
    )
    if (error.isNotEmpty()) {
        Text(
            error,
            color = Tokens.warnText, fontSize = 12.sp, lineHeight = 18.sp,
            modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 10.dp),
        )
    }
    PrimaryButton(if (busy) "验证中…" else "验证旧密码并查看", enabled = !busy && oldPw.isNotEmpty()) {
        val next = oldPw
        oldPw = ""
        onSubmitOldPassword(next)
    }
    if (canBiometric) {
        Spacer(Modifier.height(10.dp))
        QuietButton("用强指纹验证", onClick = onBiometric)
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

/** 导出去哪儿：存文件走系统文件管理器，分享走系统分享页。产物是同一份密文。 */
@Composable
fun ExportSheet(onSave: () -> Unit, onShare: () -> Unit, onCancel: () -> Unit) {
    Text(
        "导出密文备份",
        color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    Text(
        "拿到的是加密文件，换机时要配恢复码才解得开。",
        color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 16.dp),
    )
    PrimaryButton("保存到文件", onClick = onSave)
    Spacer(Modifier.height(10.dp))
    QuietButton("分享…", onClick = onShare)
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

/**
 * 导入 .eu1 密文备份：整库覆盖，不是合并。备份里的恢复码是唯一能开它的钥匙；
 * 覆盖后原库的解锁密码作废（指纹 wrap 会在解锁时按新库重包）。
 */
@Composable
fun ImportVaultSheet(overwriting: Boolean, onConfirm: (String) -> Unit, onCancel: () -> Unit) {
    var code by remember { mutableStateOf("") }
    Text(
        "导入密文备份",
        color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    Text(
        if (overwriting) "导入会整个换掉当前库，不是合并。输入这份备份的恢复码。"
        else "用备份文件恢复保险库。输入这份备份的恢复码。",
        color = if (overwriting) Tokens.warnText else Tokens.muted,
        fontSize = 12.sp, lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 16.dp),
    )
    Field(code, { code = it }, "恢复码", placeholder = "粘贴恢复码")
    PrimaryButton("导入", enabled = code.isNotBlank()) { onConfirm(code) }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}

/**
 * 导入/新建的另一份库和网关对不上（网关上存着旧库或解不开）：整份覆盖是不可逆的，
 * 必须用户点确认才上传，避免把网关原来的库悄悄盖掉。
 */
@Composable
fun OverwriteVaultSheet(onConfirm: () -> Unit, onCancel: () -> Unit) {
    Text(
        "覆盖网关上的库？",
        color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    Text(
        "网关上的库和本机这份不一样（可能打不开，或者不是同一个库）。继续会把你本机这份库整份上传，盖掉网关上原来的那份；其它设备下次同步也会跟着变。",
        color = Tokens.warnText, fontSize = 12.sp, lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 18.dp),
    )
    Box(
        Modifier
            .fillMaxWidth()
            .height(Dimens.mainButton)
            .clip(RoundedCornerShape(Dimens.rButton))
            .background(Tokens.danger)
            .clickable(role = Role.Button, onClick = onConfirm)
            .focusRing(Dimens.rButton),
        contentAlignment = Alignment.Center,
    ) {
        Text("覆盖网关", color = Tokens.onDanger, fontSize = 16.sp, fontWeight = W650)
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("先不覆盖", onClick = onCancel)
}

/** 显示用：去掉协议头，空值给个占位。 */
fun gatewayHost(url: String): String =
    url.removePrefix("https://").removePrefix("http://").trimEnd('/').ifBlank { "未设置" }

@Composable
fun PairPane(onBack: () -> Unit, onPair: (String, String, String) -> Unit, error: String) {
    var url by remember { mutableStateOf("") }
    var token by remember { mutableStateOf("") }
    var name by remember { mutableStateOf("") }
    Column(Modifier.fillMaxSize()) {
        AppBar("添加网关", onBack, backLabel = "取消", backIcon = UnlockerIcons.Close)
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState())
                .padding(top = 14.dp),
        ) {
            Text(
                "一台 Broker = 一个网关。可以同时加多台，随时切换，互不影响。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(bottom = 18.dp),
            )
            Field(name, { name = it }, "网关名", mono = false, placeholder = "my-vps / cf-worker")
            Field(url, { url = it }, "Broker", placeholder = "https://broker.example.com")
            Field(token, { token = it }, "pairing token")
            if (error.isNotBlank()) {
                Text(error, color = Tokens.dangerText, fontSize = 12.sp, fontWeight = W650, lineHeight = 18.sp)
            }
        }
        ActionsColumn {
            PrimaryButton("配对并添加") { onPair(url, token, name) }
        }
    }
}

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

@Composable
fun AutoCloseSheet(current: Int, onPick: (Int) -> Unit) {
    Text("批准后自动关闭", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 12.dp))
    val options = listOf(0 to "不关闭", 3 to "3 秒", 5 to "5 秒", 10 to "10 秒", 30 to "30 秒")
    HairList {
        options.forEachIndexed { i, (sec, label) ->
            val on = current == sec
            Row(
                Modifier
                    .fillMaxWidth()
                    .height(56.dp)
                    .clickable(role = Role.Button, onClick = { onPick(sec) })
                    .padding(vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    label,
                    color = Tokens.fg,
                    fontSize = 16.sp,
                    fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal,
                    modifier = Modifier.weight(1f),
                )
                if (on) Text("当前", color = Tokens.okText, fontFamily = FontFamily.Monospace, fontSize = 12.sp)
            }
            if (i != options.lastIndex) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
        }
    }
}

@Composable
fun AutoLockSheet(current: AutoLockTimeout, onPick: (AutoLockTimeout) -> Unit) {
    Text("自动上锁", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(start = 6.dp, end = 6.dp))
    Text(
        "从切到后台开始计时。划掉 App 或重启手机后都要重新解锁；批准落盘、签出租约和覆盖条目仍每次验证指纹。",
        color = Tokens.muted,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, top = 4.dp, bottom = 12.dp),
    )
    val options = AutoLockTimeout.entries
    HairList {
        options.forEachIndexed { i, option ->
            val on = current == option
            Row(
                Modifier
                    .fillMaxWidth()
                    .height(56.dp)
                    .clickable(role = Role.Button, onClick = { onPick(option) })
                    .padding(vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    option.label,
                    color = Tokens.fg,
                    fontSize = 16.sp,
                    fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal,
                )
                Spacer(Modifier.weight(1f))
                if (on) Text("当前", color = Tokens.okText, fontFamily = FontFamily.Monospace, fontSize = 12.sp)
            }
            if (i != options.lastIndex) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
        }
    }
}

// ---------- 设备管理：本机（审批端）与外部设备（请求端）分开 ----------

private fun deviceMeta(device: PairedDevice): String {
    val used = if (device.lastUsedAt.isBlank()) "从未使用" else "最后使用 ${deviceDate(device.lastUsedAt)}"
    return "$used · 有效期至 ${deviceDate(device.expiresAt)}"
}

@Composable
private fun SelfDeviceCard(
    device: PairedDevice,
    logoutArmed: Boolean,
    onRenew: () -> Unit,
    onRename: () -> Unit,
    onLogout: () -> Unit,
) {
    Box(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(Dimens.rCard))
            .background(Tokens.surface)
            .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
            .padding(horizontal = 16.dp, vertical = 14.dp),
    ) {
        Column {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(device.name.ifBlank { "这台手机" }, color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650, modifier = Modifier.weight(1f))
                Chip("审批端", ok = true)
            }
            Text(deviceMeta(device), color = Tokens.muted, fontSize = 11.sp, lineHeight = 16.sp, modifier = Modifier.padding(top = 6.dp))
            Row(
                Modifier.padding(top = 12.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(Tokens.raised)
                        .border(1.dp, Tokens.borderStrong, RoundedCornerShape(999.dp))
                        .clickable(role = Role.Button, onClick = onRenew)
                        .padding(horizontal = 12.dp, vertical = 6.dp)
                        .focusRing(999.dp),
                ) {
                    Text("续期 180 天", color = Tokens.accentText, fontFamily = FontFamily.Monospace, fontSize = 11.sp, fontWeight = W650)
                }
                Box(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(Tokens.raised)
                        .border(1.dp, Tokens.borderStrong, RoundedCornerShape(999.dp))
                        .clickable(role = Role.Button, onClick = onRename)
                        .padding(horizontal = 12.dp, vertical = 6.dp)
                        .focusRing(999.dp),
                ) {
                    Text("改名", color = Tokens.accentText, fontFamily = FontFamily.Monospace, fontSize = 11.sp, fontWeight = W650)
                }
                Box(
                    Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(if (logoutArmed) Tokens.danger else Tokens.raised)
                        .border(1.dp, if (logoutArmed) Tokens.danger else Tokens.borderStrong, RoundedCornerShape(999.dp))
                        .clickable(role = Role.Button, onClick = onLogout)
                        .padding(horizontal = 12.dp, vertical = 6.dp)
                        .focusRing(999.dp),
                ) {
                    Text(
                        if (logoutArmed) "再点一次确认登出" else "登出这台",
                        color = if (logoutArmed) Tokens.onDanger else Tokens.dangerText,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 11.sp,
                        fontWeight = W650,
                    )
                }
            }
        }
    }
}

@Composable
private fun ExternalDeviceRow(device: PairedDevice, onRename: (PairedDevice) -> Unit, onRevoke: (PairedDevice) -> Unit) {
    Row(
        Modifier.fillMaxWidth().padding(vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f)) {
            Text(device.name.ifBlank { "未命名设备" }, color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650)
            Text(deviceMeta(device), color = Tokens.muted, fontSize = 11.sp, lineHeight = 16.sp)
        }
        Text(
            "改名",
            color = Tokens.accentText,
            fontFamily = FontFamily.Monospace,
            fontSize = 12.sp,
            fontWeight = W650,
            modifier = Modifier
                .clip(RoundedCornerShape(999.dp))
                .clickable(role = Role.Button) { onRename(device) }
                .padding(horizontal = 12.dp, vertical = 6.dp),
        )
        Text(
            "撤销",
            color = Tokens.dangerText,
            fontFamily = FontFamily.Monospace,
            fontSize = 12.sp,
            fontWeight = W650,
            modifier = Modifier
                .clip(RoundedCornerShape(999.dp))
                .clickable(role = Role.Button) { onRevoke(device) }
                .padding(horizontal = 12.dp, vertical = 6.dp),
        )
    }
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
) {
    var now by remember { mutableLongStateOf(System.currentTimeMillis()) }
    var copied by remember { mutableStateOf(false) }
    var logoutArmed by remember { mutableStateOf(false) }
    LaunchedEffect(copied, logoutArmed) {
        if (copied || logoutArmed) {
            delay(2500)
            copied = false
            logoutArmed = false
        }
    }
    val context = LocalContext.current
    val codeLeft = ((state.pairCodeExpiresAt - now) / 1000).coerceAtLeast(0)
    val activeId = state.activePairingId

    Column(Modifier.fillMaxSize()) {
        AppBar("设备", onBack)
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState())
                .padding(top = 14.dp),
        ) {
            JoinLinkCard(
                joinLinkUrl = state.joinLinkUrl,
                onGenerate = onGenerateJoinLink,
                onDelete = onDeleteJoinLink,
                onToast = onToast,
            )
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(bottom = 16.dp)
                    .clip(RoundedCornerShape(Dimens.rCard))
                    .background(Tokens.surface)
                    .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
                    .clickable(role = Role.Button, onClick = onOpenLeases)
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(Modifier.weight(1f)) {
                    Text("已授权租约", color = Tokens.fg, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
                    Text(
                        if (state.leases.isEmpty()) "按设备查看或一键吊销 30 天免认证租约" else "当前 ${state.leases.size} 条活跃租约 · 点击管理与吊销",
                        color = Tokens.muted,
                        fontSize = 12.sp,
                        modifier = Modifier.padding(top = 2.dp),
                    )
                }
                Icon(UnlockerIcons.Chevron, contentDescription = null, tint = Tokens.dim, modifier = Modifier.size(15.dp))
            }
            if (state.pairCode.isNotBlank()) {
                Text(
                    if (state.pairCodeRole == "approver") "一次性配对码 · 桌面批准端" else "一次性配对码",
                    color = Tokens.muted, fontFamily = FontFamily.Monospace, fontSize = 11.sp, letterSpacing = 1.1.sp,
                )
                Box(
                    Modifier
                        .fillMaxWidth()
                        .padding(top = 9.dp)
                        .clip(RoundedCornerShape(Dimens.rCard))
                        .background(Tokens.surface)
                        .border(1.dp, Tokens.accent, RoundedCornerShape(Dimens.rCard))
                        .padding(horizontal = 16.dp, vertical = 18.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        state.pairCode,
                        color = Tokens.accentText,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 30.sp,
                        letterSpacing = 5.sp,
                        fontWeight = W650,
                    )
                }
                Row(
                    Modifier.fillMaxWidth().padding(top = 9.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        if (codeLeft > 0) "还剩 ${codeLeft / 60}:${(codeLeft % 60).toString().padStart(2, '0')}，只能用一次" else "已过期，请重新生成",
                        color = if (codeLeft > 0) Tokens.okText else Tokens.warnText,
                        fontSize = 12.sp,
                    )
                    Text(
                        if (copied) "已复制 ✓" else "复制",
                        color = if (copied) Tokens.okText else Tokens.accentText,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 12.sp,
                        fontWeight = W650,
                        modifier = Modifier.clickable(role = Role.Button) {
                            VaultSession.copySensitive(context, "easy-unlocker-pair", state.pairCode)
                            copied = true
                            onToast("配对码已复制")
                        },
                    )
                }
                if (state.pairCodeRole == "approver") {
                    Text(
                        "在桌面端 easy-unlocker 的「配对」里输入这个码，桌面就能直接批准请求、同步本库。",
                        color = Tokens.muted,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                        modifier = Modifier.padding(top = 14.dp),
                    )
                } else {
                    Text("在新机器上运行：", color = Tokens.muted, fontSize = 12.sp, modifier = Modifier.padding(top = 14.dp))
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .padding(top = 8.dp)
                            .clip(RoundedCornerShape(Dimens.rCard))
                            .background(Tokens.surface)
                            .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
                            .padding(horizontal = 14.dp, vertical = 12.dp),
                    ) {
                        Text(
                            "easyGet pair --broker ${state.brokerUrl} --code ${state.pairCode}",
                            color = Tokens.fg,
                            fontFamily = FontFamily.Monospace,
                            fontSize = 12.sp,
                            lineHeight = 18.sp,
                        )
                    }
                }
                Text(
                    "换来的设备令牌 180 天有效，可随时在这里撤销。",
                    color = Tokens.muted,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    modifier = Modifier.padding(top = 8.dp),
                )
                Spacer(Modifier.height(10.dp))
            }
            // 设备属于各自的网关：一台一组，看全再决定撤销哪条。本机那台只在当前网关画成卡片
            // （续期 / 登出这台只对当前网关有意义），别的网关一律按普通行列出。
            state.pairings.forEachIndexed { index, pairing ->
                val devices = state.devicesByPairing[pairing.id].orEmpty()
                val error = state.devicesErrorByPairing[pairing.id]
                val isActive = pairing.id == activeId
                DeviceGroupHeader(pairing, isActive, top = if (index == 0) 0.dp else 26.dp)
                when {
                    error != null -> Text(
                        error,
                        color = Tokens.dangerText,
                        fontSize = 12.sp,
                        lineHeight = 18.sp,
                    )
                    devices.isEmpty() -> Text(
                        if (state.devicesLoading) "加载中…" else "这台网关上还没有设备",
                        color = Tokens.muted,
                        fontSize = 13.sp,
                    )
                    else -> {
                        val self = if (isActive) devices.firstOrNull { it.current } else null
                        if (self != null) {
                            SelfDeviceCard(self, logoutArmed, onRenew = {
                                logoutArmed = false
                                onRenew()
                            }, onRename = {
                                logoutArmed = false
                                onRename(pairing.id, self)
                            }, onLogout = {
                                if (logoutArmed) {
                                    logoutArmed = false
                                    onRevoke(pairing.id, self)
                                } else {
                                    logoutArmed = true
                                }
                            })
                            if (devices.size > 1) Spacer(Modifier.height(8.dp))
                        }
                        val others = devices.filterNot { it.id == self?.id }
                        if (others.isNotEmpty()) {
                            HairList {
                                others.forEach { device ->
                                    ExternalDeviceRow(
                                        device,
                                        onRename = { onRename(pairing.id, it) },
                                        onRevoke = { onRevoke(pairing.id, it) },
                                    )
                                }
                            }
                        }
                    }
                }
            }
            Text(
                "外部设备是发起取凭据请求的一方；令牌 180 天有效，随时可撤销。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 14.dp),
            )
        }
        ActionsColumn {
            when {
                state.pairCode.isNotBlank() && codeLeft <= 0 -> PrimaryButton("重新生成配对码") { onAdd(state.pairCodeRole.ifBlank { "requester" }) }
                state.pairCode.isNotBlank() -> QuietButton("收起配对码") { onDismissCode() }
                else -> {
                    PrimaryButton("扫码配对桌面") { onScan() }
                    Spacer(Modifier.height(8.dp))
                    QuietButton("添加设备（生成配对码）") { onAdd("requester") }
                    Spacer(Modifier.height(8.dp))
                    QuietButton("配对桌面批准端（GUI）") { onAdd("approver") }
                }
            }
        }
    }
}

/** 设备页的网关分组标题：名字 + 「当前」+ 地址。 */
@Composable
private fun DeviceGroupHeader(pairing: Pairing, active: Boolean, top: Dp) {
    Row(
        Modifier.fillMaxWidth().padding(top = top, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            pairing.name,
            color = Tokens.fg,
            fontFamily = FontFamily.Monospace,
            fontSize = 15.sp,
            fontWeight = W650,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (active) Chip("当前", ok = true)
        Text(
            gatewayHost(pairing.url),
            color = Tokens.muted,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
    }
}
