package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.data.VaultAuthFlow

/** 弹层底部按钮区：主按钮在上，次按钮依次往下，全宽 52dp。 */
@Composable
private fun SheetActions(content: @Composable () -> Unit) {
    Column(Modifier.fillMaxWidth().padding(top = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) { content() }
}

@Composable
fun GatewayMenuSheet(onRename: () -> Unit, onDelete: () -> Unit) {
    SheetTitle("网关操作")
    MenuItem(EuIcons.Pencil, "改个名字", onRename, sub = "只改这台手机上的显示名")
    MenuItem(EuIcons.Trash, "移除这台网关", onDelete, danger = true)
}

@Composable
fun RenameGatewaySheet(current: String, onConfirm: (String) -> Unit, onCancel: () -> Unit) {
    var name by remember(current) { mutableStateOf(current) }
    SheetTitle("改个名字", "只改这台手机上的显示名；请求从哪台来、往哪台批都不受影响。")
    EuTextField(name, { name = it }, label = "网关名", placeholder = "my-vps / cf-worker")
    SheetActions {
        EuButton("保存", { onConfirm(name) }, style = BtnStyle.Primary, wide = true, enabled = name.isNotBlank())
        EuButton("取消", onCancel, wide = true, height = EuDimens.mainButton)
    }
}

@Composable
fun RenameDeviceSheet(current: String, onConfirm: (String) -> Unit, onCancel: () -> Unit) {
    var name by remember(current) { mutableStateOf(current) }
    SheetTitle("改个名字", "改的是 Broker 上的设备名，设备列表里所有人都看到新名字。")
    EuTextField(name, { name = it }, label = "设备名", placeholder = "my-laptop")
    SheetActions {
        EuButton("保存", { onConfirm(name) }, style = BtnStyle.Primary, wide = true, enabled = name.isNotBlank())
        EuButton("取消", onCancel, wide = true, height = EuDimens.mainButton)
    }
}

@Composable
fun ConfirmRemoveGatewaySheet(name: String, onConfirm: () -> Unit, onCancel: () -> Unit) {
    SheetTitle("移除“$name”？", "只是不再从这台网关收请求、往它批；本地条目和别的网关都不受影响。以后要用可以重新添加。")
    SheetActions {
        EuButton("移除", onConfirm, style = BtnStyle.Danger, wide = true, height = EuDimens.mainButton)
        EuButton("取消", onCancel, wide = true, height = EuDimens.mainButton)
    }
}

/**
 * 解锁密码的设置/更换/清除。密码是指纹之外的兜底认证：解锁保险库、
 * 批准请求都能用。只存在这台手机上；重导或新建库后要重设。
 */
@Composable
fun PasswordSheet(hasPassword: Boolean, onSet: (String) -> Unit, onClear: () -> Unit, onCancel: () -> Unit) {
    var pw by remember { mutableStateOf("") }
    var confirm by remember { mutableStateOf("") }
    SheetTitle(
        if (hasPassword) "更换解锁密码" else "设置解锁密码",
        "指纹用不了的时候用它。密码只在这台手机上，至少 6 位；新建或重新导入库后要重设。",
    )
    Column(verticalArrangement = Arrangement.spacedBy(14.dp)) {
        EuTextField(pw, { pw = it }, label = "解锁密码", secret = true)
        EuTextField(
            confirm,
            { confirm = it },
            label = "再输一次",
            secret = true,
            error = if (confirm.isNotEmpty() && pw != confirm) "两次输入不一样" else null,
        )
    }
    SheetActions {
        EuButton(
            if (hasPassword) "更新密码" else "设置密码",
            {
                val next = pw
                pw = ""
                confirm = ""
                onSet(next)
            },
            style = BtnStyle.Primary,
            wide = true,
            enabled = VaultAuthFlow.validatePassword(pw, confirm) == null,
        )
        if (hasPassword) EuButton("清除密码", onClear, style = BtnStyle.GhostDanger, wide = true, height = EuDimens.mainButton)
        EuButton("取消", onCancel, wide = true, height = EuDimens.mainButton)
    }
}

/** 导出去哪儿：存文件走系统文件管理器，分享走系统分享页。产物是同一份密文。 */
@Composable
fun ExportSheet(onSave: () -> Unit, onShare: () -> Unit, onCancel: () -> Unit) {
    SheetTitle("导出密文备份", "拿到的是加密文件，换机时要配恢复码才解得开。")
    SheetActions {
        EuButton("保存到文件", onSave, style = BtnStyle.Primary, wide = true, icon = EuIcons.Download)
        EuButton("分享…", onShare, wide = true, height = EuDimens.mainButton, icon = EuIcons.Upload)
        EuButton("取消", onCancel, style = BtnStyle.Text, wide = true)
    }
}

/**
 * 导入 .eu1 密文备份：整库覆盖，不是合并。备份里的恢复码是唯一能开它的钥匙；
 * 覆盖后原库的解锁密码作废（指纹 wrap 会在解锁时按新库重包）。
 */
@Composable
fun ImportVaultSheet(overwriting: Boolean, onConfirm: (String) -> Unit, onCancel: () -> Unit) {
    var code by remember { mutableStateOf("") }
    SheetTitle("导入密文备份", if (overwriting) null else "用备份文件恢复保险库。输入这份备份的恢复码。")
    if (overwriting) {
        Notice(Tone.Warn, "会整个换掉当前库，不是合并", Modifier.padding(bottom = 14.dp), body = "输入这份备份的恢复码。导入后原来的解锁密码作废，要重设。")
    }
    EuTextField(code, { code = it }, label = "恢复码", placeholder = "粘贴恢复码", mono = true)
    SheetActions {
        EuButton("导入", { onConfirm(code) }, style = if (overwriting) BtnStyle.Danger else BtnStyle.Primary, wide = true, height = EuDimens.mainButton, enabled = code.isNotBlank())
        EuButton("取消", onCancel, wide = true, height = EuDimens.mainButton)
    }
}
