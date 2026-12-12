package io.github.cyancity.easyunlocker.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.AutoLockTimeout

/** 「12月2日」→「12 月 2 日」：数字和汉字之间留空，和别处一致。 */
internal fun spacedDate(stamp: String): String = stamp.replace(Regex("(\\d+)月(\\d+)日"), "$1 月 $2 日")

/**
 * 设置（v2，实现说明 7.6）：顶上提示条（没开指纹封存、旧版恢复码文件、没配对网关），
 * 下面 5 组白卡。自动上锁原地展开选，改宽松要先按指纹（外面处理）。
 */
@Composable
fun SettingsScreen(
    state: UiState,
    showBiometricBanner: Boolean,
    onEnableBiometricSeal: () -> Unit,
    onOpenLegacyRecovery: () -> Unit,
    onAddGateway: () -> Unit,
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
    onAutoLock: (AutoLockTimeout) -> Unit,
    onPassword: () -> Unit,
    autoLockOpen: Boolean = false,
) {
    val c = Eu.c
    var barH by remember { mutableStateOf(0.dp) }
    var lockOpen by rememberSaveable { mutableStateOf(autoLockOpen) }
    val navBottom = WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    EuPage {
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(top = barH + 12.dp, bottom = EuDimens.contentBottom + navBottom)
                .padding(horizontal = EuDimens.page),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (showBiometricBanner) BiometricSealNotice(state.biometricSealError, onEnableBiometricSeal)
            if (state.legacyRecoveryFiles.isNotEmpty() || state.legacyRecoveryDeleteFailedPaths.isNotEmpty()) {
                LegacyRecoveryNotice(state.legacyRecoveryFiles, state.legacyRecoveryDeleteFailedPaths, onOpenLegacyRecovery)
            }
            if (state.pairings.isEmpty()) {
                Notice(
                    Tone.Accent,
                    "还没配对网关",
                    body = "配对以后，电脑和脚本的取用请求才能发到这台手机上批准。",
                    icon = EuIcons.Server,
                ) { NoticeButton("添加网关", onAddGateway, primary = true) }
            }

            SettingGroup("安全") {
                val never = state.autoLock == AutoLockTimeout.NEVER
                EuSettingRow(
                    EuIcons.Timer,
                    "自动上锁",
                    "离开 App 后多久要重新验证",
                    value = state.autoLock.label,
                    warn = never,
                    expanded = lockOpen,
                    onClick = { lockOpen = !lockOpen },
                )
                AnimatedVisibility(lockOpen) { AutoLockChoices(state.autoLock, onAutoLock) }
                RowDivider()
                EuSettingRow(
                    EuIcons.Finger,
                    "指纹封存",
                    "用系统密钥库封存库的钥匙",
                    value = if (state.canFingerprint) "已开启" else "没开",
                    warn = !state.canFingerprint,
                    onClick = onEnableBiometricSeal,
                )
                RowDivider()
                EuSettingRow(
                    EuIcons.Lock,
                    "解锁密码",
                    "指纹用不了时用它，至少 6 位",
                    value = if (state.hasPassword) "已设置" else "没设",
                    onClick = onPassword,
                )
            }

            SettingGroup("网关和设备") {
                EuSettingRow(
                    EuIcons.Server,
                    "网关",
                    "转发取用请求",
                    value = when {
                        state.pairings.isEmpty() -> "没配对"
                        state.pairings.size > 1 -> "${state.deviceName}，共 ${state.pairings.size} 个"
                        else -> state.deviceName.ifBlank { gatewayHost(state.brokerUrl) }
                    },
                    onClick = onGateways,
                )
                RowDivider()
                EuSettingRow(
                    EuIcons.Devices,
                    "设备",
                    "配对码、加入链接、扫码配对",
                    value = if (state.devices.isEmpty()) "" else "${state.devices.size} 台",
                    onClick = onDevices,
                )
                RowDivider()
                EuSettingRow(
                    EuIcons.Link,
                    "已授权租约",
                    "免批的机器，可以一键吊销",
                    value = if (state.leases.isEmpty()) "" else "${state.leases.size} 条",
                    onClick = onLeases,
                )
                RowDivider()
                val unconfirmed = state.diskWriteEvents.count { it.isUnconfirmed }
                EuSettingRow(
                    EuIcons.Disk,
                    "落盘记录",
                    "近 7 天写进磁盘的凭据",
                    value = when {
                        state.diskWriteEvents.isEmpty() -> ""
                        unconfirmed > 0 -> "${state.diskWriteEvents.size} 条，$unconfirmed 条没确认"
                        else -> "${state.diskWriteEvents.size} 条"
                    },
                    warn = unconfirmed > 0,
                    onClick = onDiskWrites,
                )
                RowDivider()
                EuSettingRow(
                    EuIcons.History,
                    "批准记录",
                    "只存在这台手机上，最多 200 条",
                    value = if (state.history.isEmpty()) "" else "${state.history.size} 条",
                    onClick = onHistory,
                )
            }

            SettingGroup("批准的时候") {
                EuSettingRow(
                    EuIcons.Clock,
                    "批准后自动关闭",
                    "批完停在“已放行”几秒后退出",
                    value = if (state.autoCloseSeconds <= 0) "不关闭" else "${state.autoCloseSeconds} 秒",
                    onClick = onAutoClose,
                )
                RowDivider()
                SwitchSettingRow(EuIcons.Vibrate, "放行时震动", state.haptics, onHaptics)
                RowDivider()
                SwitchSettingRow(EuIcons.Volume, "放行时提示音", state.sound, onSound)
            }

            SettingGroup("备份和导入") {
                EuSettingRow(
                    EuIcons.Upload,
                    "导出密文备份",
                    "换机时配恢复码才解得开",
                    value = if (state.lastExportAt.isBlank()) "" else "上次 ${spacedDate(state.lastExportAt)}",
                    onClick = onExport,
                )
                RowDivider()
                EuSettingRow(EuIcons.Download, "导入密文备份", "会整个换掉当前库，要恢复码", onClick = onImportVault)
                RowDivider()
                EuSettingRow(
                    EuIcons.File,
                    "导入 Bitwarden 备份",
                    "只支持 JSON，同名不覆盖",
                    value = if (state.lastImportAt.isBlank()) "" else "上次 ${spacedDate(state.lastImportAt)}",
                    onClick = onImport,
                )
            }

            SettingGroup("关于") {
                EuSettingRow(EuIcons.Bell, "推送通道", "收待批准通知用", value = "FCM")
            }
            Text(
                "恢复码只在建库时显示一次，不以明文存在手机上。",
                style = Eu.t.small,
                color = c.muted,
                modifier = Modifier.padding(start = 4.dp, top = 4.dp),
            )
        }
        EuTopBar("设置", onHeight = { barH = it })
    }
}

/** 自动上锁的 5 个单选行；选了永不，下面出 warn 提示条。 */
@Composable
private fun AutoLockChoices(current: AutoLockTimeout, onPick: (AutoLockTimeout) -> Unit) {
    val c = Eu.c
    Column(Modifier.fillMaxWidth().background(c.fgSoft).padding(vertical = 6.dp)) {
        Column(Modifier.selectableGroup().semantics { contentDescription = "自动上锁" }) {
            AutoLockTimeout.entries.forEach { option ->
                RadioRow(
                    option.label,
                    selected = option == current,
                    onClick = { if (option != current) onPick(option) },
                    note = when (option) {
                        AutoLockTimeout.IMMEDIATE -> "最安全"
                        AutoLockTimeout.DEFAULT -> "默认"
                        AutoLockTimeout.NEVER -> "直到关闭 App"
                        else -> null
                    },
                    modifier = Modifier.padding(start = 4.dp),
                )
            }
        }
        if (current == AutoLockTimeout.NEVER) {
            Notice(
                Tone.Warn,
                "选了永不，手机解锁着时谁拿到它，都能直接打开所有凭据。",
                Modifier.padding(horizontal = 12.dp, vertical = 6.dp),
                body = "划掉 App 或重启手机后才要重新解锁。",
            )
        }
        Text(
            "从切到后台开始计时。改得更宽松要先按一次指纹；批准落盘、签出租约和覆盖条目照旧每次按指纹。",
            style = Eu.t.small,
            color = c.muted,
            modifier = Modifier.padding(horizontal = EuDimens.page, vertical = 8.dp),
        )
    }
}

@Composable
private fun SettingGroup(title: String, content: @Composable ColumnScope.() -> Unit) {
    val c = Eu.c
    Column(Modifier.fillMaxWidth()) {
        SectionLabel(title)
        Column(
            Modifier.fillMaxWidth().euCard(RoundedCornerShape(EuDimens.rCard), c).clip(RoundedCornerShape(EuDimens.rCard)),
            content = content,
        )
    }
}

@Composable
private fun RowDivider() {
    Box(Modifier.fillMaxWidth().height(1.dp).background(Eu.c.hair))
}

/**
 * 设置行：64 起，左图标，中间名字 + 描述，右边值（最多约四成宽、单行省略）+ 箭头。
 * [expanded] 不为空时是原地展开的行，箭头朝下并跟着转；[onClick] 为空是只读行，没有箭头。
 */
@Composable
private fun EuSettingRow(
    icon: ImageVector,
    title: String,
    desc: String,
    value: String = "",
    warn: Boolean = false,
    expanded: Boolean? = null,
    onClick: (() -> Unit)? = null,
) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.settingRow)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .semantics(mergeDescendants = true) {
                if (expanded != null) stateDescription = if (expanded) "已展开，已选$value" else "已收起，已选$value"
            }
            .padding(start = 16.dp, end = 12.dp, top = 12.dp, bottom = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Icon(icon, null, tint = c.muted, modifier = Modifier.size(22.dp))
        Column(Modifier.weight(1f)) {
            Text(title, style = Eu.t.name, color = c.fg)
            Text(desc, style = Eu.t.small, color = c.muted)
        }
        if (value.isNotBlank()) {
            Row(
                Modifier.widthIn(max = 150.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (warn) Icon(EuIcons.Alert, null, tint = c.warnText, modifier = Modifier.size(16.dp))
                Text(value, style = Eu.t.small, color = if (warn) c.warnText else c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (onClick != null) {
            Icon(
                if (expanded != null) EuIcons.Down else EuIcons.Right,
                null,
                tint = c.muted,
                modifier = Modifier.size(20.dp).graphicsLayer { rotationZ = if (expanded == true) 180f else 0f },
            )
        }
    }
}

@Composable
private fun SwitchSettingRow(icon: ImageVector, title: String, on: Boolean, onChange: (Boolean) -> Unit) {
    val c = Eu.c
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = EuDimens.settingRow)
            .toggleable(value = on, role = Role.Switch, onValueChange = onChange)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Icon(icon, null, tint = c.muted, modifier = Modifier.size(22.dp))
        Text(title, style = Eu.t.name, color = c.fg, modifier = Modifier.weight(1f))
        EuSwitch(on)
    }
}

/** 批准后自动关闭：不关闭 / 3 / 5 / 10 / 30 秒，点一下就生效。 */
@Composable
fun AutoCloseSheet(current: Int, onPick: (Int) -> Unit) {
    SheetTitle("批准后自动关闭", lead = "批完停在“已放行”几秒后退出 App。")
    Column(Modifier.selectableGroup().semantics { contentDescription = "批准后自动关闭" }) {
        listOf(0 to "不关闭", 3 to "3 秒", 5 to "5 秒", 10 to "10 秒", 30 to "30 秒").forEach { (sec, label) ->
            RadioRow(label, selected = current == sec, onClick = { onPick(sec) })
        }
    }
}
