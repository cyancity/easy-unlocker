package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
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
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.R
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.VaultAuthFlow

/**
 * 解锁、建库、引导页共用的骨架：环境光底 + 居中滚动 + 一张厚玻璃卡（r=28，浮起）。
 * [above] 画在卡片上面（旧版恢复码文件提示）。
 */
@Composable
internal fun AuthPage(above: (@Composable ColumnScope.() -> Unit)? = null, card: @Composable ColumnScope.() -> Unit) {
    EuPage {
        Column(
            Modifier
                .fillMaxSize()
                .statusBarsPadding()
                .navigationBarsPadding()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = EuDimens.page, vertical = 24.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(16.dp, Alignment.CenterVertically),
        ) {
            above?.invoke(this)
            Column(
                Modifier
                    .widthIn(max = 480.dp)
                    .fillMaxWidth()
                    .euGlass(RoundedCornerShape(28.dp), GlassKind.Thick, float = true)
                    .padding(horizontal = 20.dp, vertical = 24.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
                content = card,
            )
        }
    }
}

/** 品牌行：56dp 图标方块 + 名字 + 一行小字（机器名、网关名）。 */
@Composable
private fun BrandRow(sub: String) {
    val c = Eu.c
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        // 品牌图标用 assets/logo/easy-unlocker-icon.png 缩到 168px（56dp 的 3 倍图），不重画矢量。
        Image(painterResource(R.drawable.brand_icon), null, Modifier.size(56.dp).clip(RoundedCornerShape(14.dp)))
        Column(Modifier.weight(1f)) {
            Text("Easy Unlocker", style = Eu.t.name.copy(fontWeight = FontWeight.SemiBold), color = c.fg)
            if (sub.isNotBlank()) Text(sub, style = Eu.t.small, color = c.muted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

/** 勾选行：整行可点，左边方形勾。 */
@Composable
private fun CheckRow(label: String, checked: Boolean, onChange: (Boolean) -> Unit) {
    Row(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .toggleable(checked, role = Role.Checkbox, onValueChange = onChange)
            .padding(vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        CheckMark(checked)
        Text(label, style = Eu.t.body.copy(fontWeight = FontWeight.Medium), color = Eu.c.fg)
    }
}

/** 恢复码按 4 位一组、mono、raised 底；一行放 4 组。 */
@Composable
private fun RecoveryCodeBlock(code: String) {
    val c = Eu.c
    val groups = code.replace("-", "").replace(" ", "").chunked(4)
    Column(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(EuDimens.rCtrl))
            .background(c.raised)
            .padding(horizontal = 12.dp, vertical = 16.dp)
            .semantics { contentDescription = "恢复码 ${groups.joinToString("，")}" },
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        groups.chunked(4).forEach { line ->
            Text(line.joinToString(" "), style = Eu.t.mono.copy(fontSize = 18.sp, lineHeight = 26.sp, letterSpacing = 1.sp), color = c.fg, textAlign = TextAlign.Center)
        }
    }
}

// ---------- 建库（解锁页的空状态） ----------

@Composable
fun SetupPane(
    code: String,
    onCopyRecovery: (String) -> Unit,
    onExportRecovery: () -> Unit,
    onCreate: () -> Unit,
    onImport: () -> Unit,
) {
    val c = Eu.c
    var savedConfirmed by remember(code) { mutableStateOf(false) }
    AuthPage {
        BrandRow("新建一个只在这台手机上的库")
        Text("抄下恢复码，它只显示这一次", style = Eu.t.display, color = c.fg)
        RecoveryCodeBlock(code)
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            EuButton("复制", { onCopyRecovery(code) }, Modifier.weight(1f), icon = EuIcons.Copy, wide = true)
            EuButton("导出文件", onExportRecovery, Modifier.weight(1f), icon = EuIcons.Download, wide = true)
        }
        Notice(
            Tone.Warn,
            "没有它，换机或重装后库打不开",
            body = "恢复码不会自动写进外部 Documents 或明文文件，建好后不再显示。先抄下、复制或自己导出到安全的地方。它不上传、不联网。",
        )
        CheckRow("我已抄下或导出这份恢复码", savedConfirmed) { savedConfirmed = it }
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            EuButton("下一步：按指纹建库", onCreate, style = BtnStyle.Primary, wide = true, enabled = savedConfirmed, icon = EuIcons.Finger)
            Text("下一步会引导你开指纹封存、设解锁密码，之后日常就能直接按指纹。", style = Eu.t.small, color = c.muted, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth())
        }
        EuButton("我有备份文件，从备份恢复", onImport, style = BtnStyle.Text, wide = true)
    }
}

// ---------- 旧版明文恢复码文件 ----------

@Composable
fun LegacyRecoveryNoticeBanner(
    paths: List<String>,
    failedPaths: List<String>,
    onManage: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val failed = failedPaths.isNotEmpty()
    val shownPaths = if (failed) failedPaths else paths
    Notice(
        Tone.Danger,
        if (failed) "旧版明文恢复码没删掉，要手动删" else "发现旧版明文恢复码文件",
        modifier,
        body = if (failed) {
            "下面这些文件没能自动删除，请在文件管理器里手动删：\n${shownPaths.joinToString("\n")}"
        } else {
            "已经不再自动读取，也不会没确认就删。先查看、复制或导出留存，再删：\n${shownPaths.joinToString("\n")}"
        },
        actions = { NoticeButton(if (failed) "查看并重试删除" else "查看并清理", onClick = onManage) },
    )
}

@Composable
fun LegacyRecoveryMigrationSheet(
    code: String,
    paths: List<String>,
    failedPaths: List<String>,
    noLockscreenNote: Boolean = false,
    onCopy: (String) -> Unit,
    onExport: () -> Unit,
    onDelete: () -> Unit,
    onClose: () -> Unit,
) {
    val c = Eu.c
    var savedConfirmed by remember(code, paths) { mutableStateOf(false) }
    SheetTitle("迁移并清理旧明文恢复码", "先抄下、复制或导出下面的恢复码到安全的地方，再勾选确认，清零并删除旧明文文件。")
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        if (noLockscreenNote) {
            Notice(
                Tone.Warn,
                "这台手机没设锁屏",
                body = "库也没有解锁密码或指纹封存。为免被锁在库外（旧版本可以直接读这个文件），这次允许查看旧恢复码。请尽快抄下或导出并删掉旧文件，也建议给手机开锁屏。",
            )
        }
        if (code.isBlank()) {
            Text("旧文件内容为空或读不出来", style = Eu.t.body, color = c.muted, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(EuDimens.rCtrl)).background(c.raised).padding(16.dp))
        } else {
            RecoveryCodeBlock(code)
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                EuButton("复制", { onCopy(code) }, Modifier.weight(1f), icon = EuIcons.Copy, wide = true)
                EuButton("导出文件", onExport, Modifier.weight(1f), icon = EuIcons.Download, wide = true)
            }
        }
        if (paths.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                SectionLabel("要清理的文件")
                Text(paths.joinToString("\n"), style = Eu.t.mono.copy(fontSize = Eu.t.small.fontSize), color = c.muted)
            }
        }
        if (failedPaths.isNotEmpty()) {
            Notice(Tone.Danger, "上次没删掉，检查权限或手动删", body = failedPaths.joinToString("\n"))
        }
        CheckRow("我已抄下或导出这份恢复码", savedConfirmed) { savedConfirmed = it }
        EuButton("清零并删除旧明文文件", onDelete, style = BtnStyle.Danger, wide = true, height = EuDimens.mainButton, enabled = savedConfirmed)
        EuButton("稍后处理", onClose, wide = true, height = EuDimens.mainButton)
    }
}

// ---------- 解锁 ----------

/** 解锁页品牌行下面那行小字：这台手机在当前网关上的名字 + 网关名。 */
internal fun unlockSubtitle(state: UiState): String {
    val self = state.devicesByPairing[state.activePairingId]?.firstOrNull { it.current }?.name.orEmpty()
    val gateway = state.deviceName.takeIf { it.isNotBlank() }?.let { "网关 $it" }.orEmpty()
    return listOf(self, gateway).filter { it.isNotBlank() }.joinToString("，").ifBlank { "还没配对网关" }
}

private enum class UnlockForm { None, Password, Recovery }

@Composable
fun UnlockPane(
    state: UiState,
    skipVisual: Boolean,
    onFingerprint: () -> Unit,
    onUnlock: (String) -> Unit,
    onUnlockPassword: (String) -> Unit,
    onOpenLegacyRecovery: () -> Unit = {},
) {
    val c = Eu.c
    val plan = VaultAuthFlow.resolveUnlockScreen(
        canFingerprint = state.canFingerprint,
        hasPassword = state.hasPassword,
    )
    val auto = state.canFingerprint && (state.pending.isNotEmpty() || state.fromNotification)
    var asked by remember { mutableStateOf(false) }
    var showRecovery by remember(plan.expandRecoveryByDefault) { mutableStateOf(plan.expandRecoveryByDefault) }
    var showPassword by remember(plan.passwordIsPrimary) { mutableStateOf(plan.passwordIsPrimary) }
    var code by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    // 提交后等结果：出错时 bg 会把原因写进 message（同时 toast），这里接到输入框下面。
    var submitted by remember { mutableStateOf(UnlockForm.None) }
    LaunchedEffect(auto) {
        if (auto && !asked) {
            asked = true
            onFingerprint()
        }
    }
    if (skipVisual) {
        // 从通知点进来：只画环境光底，直接弹系统指纹框。
        EuPage {}
        return
    }
    val error = state.message.takeIf { submitted != UnlockForm.None && it.isNotBlank() }
    val busy = submitted != UnlockForm.None && error == null
    val pending = state.pending
    val legacy = state.legacyRecoveryFiles.isNotEmpty() || state.legacyRecoveryDeleteFailedPaths.isNotEmpty()

    fun submitPassword() {
        val pw = password
        password = ""
        submitted = UnlockForm.Password
        onUnlockPassword(pw)
    }

    fun submitRecovery() {
        val value = code
        code = ""
        submitted = UnlockForm.Recovery
        onUnlock(value)
    }

    AuthPage(
        above = if (!legacy) null else {
            { LegacyRecoveryNoticeBanner(state.legacyRecoveryFiles, state.legacyRecoveryDeleteFailedPaths, onOpenLegacyRecovery, Modifier.widthIn(max = 480.dp)) }
        },
    ) {
        BrandRow(unlockSubtitle(state))
        Text(if (pending.isNotEmpty()) "有 ${pending.size} 条请求在等你" else "库已锁上", style = Eu.t.display, color = c.fg)
        if (pending.isNotEmpty()) {
            // 最多 3 个请求名，一行一个全宽胶囊（7.2 PendingNames）。
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                pending.take(3).forEach { p ->
                    Text(
                        p.item,
                        style = Eu.t.mono,
                        color = c.fg,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(50))
                            .background(c.fgSoft)
                            .padding(horizontal = 16.dp, vertical = 8.dp),
                    )
                }
                if (pending.size > 3) Text("还有 ${pending.size - 3} 条，解锁后看全部", style = Eu.t.small, color = c.muted)
            }
        }
        if (plan.showFingerprintPrimary) {
            // 布局 A：指纹圈，点了同主按钮。
            Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                Box(
                    Modifier
                        .size(112.dp)
                        .clip(CircleShape)
                        .background(c.accentQuiet)
                        .clickable(role = Role.Button, onClick = onFingerprint)
                        .semantics { contentDescription = "用指纹解锁" },
                    contentAlignment = Alignment.Center,
                ) {
                    if (busy) {
                        CircularProgressIndicator(Modifier.size(48.dp), color = c.accentText, strokeWidth = 3.dp)
                    } else {
                        Icon(EuIcons.Finger, null, tint = c.accentText, modifier = Modifier.size(52.dp))
                    }
                }
            }
        }
        if (plan.fingerprintUnavailableHint.isNotBlank()) {
            Notice(Tone.Neutral, plan.fingerprintUnavailableHint)
        }
        // 唯一主按钮：有指纹就是指纹，只有密码就是密码，只有恢复码就是恢复码。
        when {
            plan.showFingerprintPrimary -> EuButton(if (busy) "正在解开库" else "用指纹解锁", onFingerprint, style = BtnStyle.Primary, wide = true, icon = EuIcons.Finger, busy = busy)
        }
        if (plan.showPasswordSection && showPassword) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                EuTextField(
                    password,
                    { password = it; if (submitted == UnlockForm.Password) submitted = UnlockForm.None },
                    label = "解锁密码",
                    placeholder = "输入解锁密码",
                    secret = true,
                    error = error.takeIf { submitted == UnlockForm.Password },
                )
                EuButton(
                    if (busy && submitted == UnlockForm.Password) "正在解开库" else "用密码解锁",
                    { submitPassword() },
                    style = if (plan.passwordIsPrimary) BtnStyle.Primary else BtnStyle.Ghost,
                    wide = true,
                    height = EuDimens.mainButton,
                    enabled = password.isNotBlank(),
                    busy = busy && submitted == UnlockForm.Password,
                )
            }
        }
        if (plan.recoveryIsPrimary || showRecovery) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                EuTextField(
                    code,
                    { code = it; if (submitted == UnlockForm.Recovery) submitted = UnlockForm.None },
                    label = "恢复码",
                    placeholder = "粘贴恢复码",
                    mono = true,
                    error = error.takeIf { submitted == UnlockForm.Recovery },
                )
                EuButton(
                    if (busy && submitted == UnlockForm.Recovery) "正在解开库" else "用恢复码解锁",
                    { submitRecovery() },
                    style = if (plan.recoveryIsPrimary) BtnStyle.Primary else BtnStyle.Ghost,
                    wide = true,
                    height = EuDimens.mainButton,
                    enabled = code.isNotBlank(),
                    busy = busy && submitted == UnlockForm.Recovery,
                )
            }
        }
        val showPwLink = plan.showPasswordSection && !showPassword
        val showRecLink = !plan.recoveryIsPrimary && !showRecovery
        if (showPwLink || showRecLink) {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.Center) {
                if (showPwLink) EuButton("用解锁密码", { showPassword = true }, style = BtnStyle.Text)
                if (showRecLink) EuButton("用恢复码", { showRecovery = true }, style = BtnStyle.Text)
            }
        }
        Text("认证只在这台手机上完成", style = Eu.t.small, color = c.muted, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth())
    }
}
