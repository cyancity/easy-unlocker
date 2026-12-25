package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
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
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.R
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.VaultAuthFlow

@Composable
fun SetupPane(
    code: String,
    onCopyRecovery: (String) -> Unit,
    onExportRecovery: () -> Unit,
    onCreate: () -> Unit,
    onImport: () -> Unit,
) {
    var savedConfirmed by remember(code) { mutableStateOf(false) }
    Column(Modifier.fillMaxSize()) {
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = Dimens.page, vertical = 20.dp),
            verticalArrangement = Arrangement.Center,
        ) {
            Icon(painterResource(R.drawable.ic_unlocker), contentDescription = null, tint = Tokens.accentText, modifier = Modifier.size(26.dp))
            Spacer(Modifier.height(22.dp))
            Text(
                "抄下恢复码，只显示这一次。",
                color = Tokens.fg,
                fontSize = 34.sp,
                fontWeight = W650,
                lineHeight = 45.sp,
                letterSpacing = 0.sp,
            )
            Spacer(Modifier.height(22.dp))
            Box(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(Dimens.rCard))
                    .background(Tokens.surface)
                    .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
                    .padding(horizontal = 16.dp, vertical = 20.dp),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    code,
                    color = Tokens.fg,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 16.sp,
                    textAlign = TextAlign.Center,
                )
            }
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(top = 12.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                QuietButton("复制恢复码", Modifier.weight(1f)) { onCopyRecovery(code) }
                QuietButton("导出文件", Modifier.weight(1f), onClick = onExportRecovery)
            }
            Text(
                "恢复码不会自动写入外部 Documents 或明文文件，创建后不再显示。请先抄写、复制或自行导出到安全位置。",
                color = Tokens.warnText,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 12.dp),
            )
            Text(
                "换机或重装时没有它，这份库打不开。它不上传、不联网。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 6.dp),
            )
            Text(
                "下一步将立即引导启用指纹封存并设置解锁密码，完成后即可日常快捷解锁。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 6.dp),
            )
            Row(
                Modifier
                    .fillMaxWidth()
                    .padding(top = 16.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .clickable(role = Role.Checkbox) { savedConfirmed = !savedConfirmed }
                    .padding(vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Box(
                    Modifier
                        .size(22.dp)
                        .clip(RoundedCornerShape(6.dp))
                        .background(if (savedConfirmed) Tokens.accent else Tokens.raised)
                        .border(1.dp, if (savedConfirmed) Tokens.accent else Tokens.borderStrong, RoundedCornerShape(6.dp)),
                    contentAlignment = Alignment.Center,
                ) {
                    if (savedConfirmed) {
                        Text("✓", color = Tokens.onAccent, fontSize = 12.sp, fontWeight = FontWeight.Bold)
                    }
                }
                Text(
                    "我已抄下或导出这份恢复码",
                    color = Tokens.fg,
                    fontSize = 13.sp,
                    fontWeight = FontWeight.SemiBold,
                )
            }
        }
        ActionsColumn {
            PrimaryButton("下一步：指纹封存并创建", enabled = savedConfirmed, onClick = onCreate)
            QuietButton("导入已有备份", onClick = onImport)
        }
    }
}

@Composable
fun LegacyRecoveryNoticeBanner(
    paths: List<String>,
    failedPaths: List<String>,
    checking: Boolean = false,
    onManage: () -> Unit,
) {
    val failed = failedPaths.isNotEmpty()
    val shownPaths = if (failed) failedPaths else paths
    val shape = RoundedCornerShape(14.dp)
    val borderColor = if (failed) Tokens.danger else Tokens.warn
    val textColor = if (failed) Tokens.dangerText else Tokens.warnText
    Column(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = Dimens.page, vertical = 10.dp)
            .clip(shape)
            .background(Tokens.warnQuiet)
            .border(1.dp, borderColor, shape)
            .padding(horizontal = 14.dp, vertical = 12.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(UnlockerIcons.Warn, contentDescription = null, tint = textColor, modifier = Modifier.size(16.dp))
            Text(
                if (failed) "旧明文恢复码删除失败，请手动删除" else "检测到旧版明文恢复码文件",
                color = textColor,
                fontSize = 13.sp,
                fontWeight = W650,
            )
        }
        Text(
            if (failed) {
                "以下明文恢复码文件未能自动删除，请在文件管理器中手动删除：\n${shownPaths.joinToString("\n")}"
            } else {
                "已停用自动读取旧明文文件，且不会在未确认前自动删除。请先查看、复制或导出留存后再手动删除：\n${shownPaths.joinToString("\n")}"
            },
            color = textColor,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(top = 6.dp),
        )
        Box(
            Modifier
                .padding(top = 10.dp)
                .clip(RoundedCornerShape(999.dp))
                .border(1.dp, borderColor, RoundedCornerShape(999.dp))
                .clickable(enabled = !checking, role = Role.Button, onClick = onManage)
                .padding(horizontal = 12.dp, vertical = 6.dp),
        ) {
            Text(
                when {
                    checking -> "正在核对…"
                    failed -> "查看并重试删除"
                    else -> "查看 / 导出并清理"
                },
                color = textColor,
                fontSize = 12.sp,
                fontWeight = W650,
            )
        }
        if (checking) {
            Text(
                "正在核对旧恢复码是否属于当前的库，请稍候…",
                color = textColor,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 6.dp),
            )
        }
    }
}

@Composable
fun LegacyRecoveryMigrationSheet(
    code: String,
    paths: List<String>,
    failedPaths: List<String>,
    foreignPaths: List<String> = emptyList(),
    noLockscreenNote: Boolean = false,
    onCopy: (String) -> Unit,
    onExport: () -> Unit,
    onDelete: () -> Unit,
    onClose: () -> Unit,
) {
    var savedConfirmed by remember(code, paths) { mutableStateOf(false) }
    Text(
        "迁移并清理旧明文恢复码",
        color = Tokens.fg,
        fontSize = 17.sp,
        fontWeight = W650,
        lineHeight = 24.sp,
        modifier = Modifier.padding(horizontal = 6.dp),
    )
    Text(
        "请先抄写、复制或导出下方恢复码到安全位置，再勾选确认并清零删除旧明文文件。",
        color = Tokens.muted,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, top = 6.dp, bottom = 14.dp),
    )
    if (noLockscreenNote) {
        Text(
            "说明：当前设备未设置系统锁屏，且保险库没有解锁密码或指纹封存；为避免被锁死在库外（旧版本可直接读取此文件），已允许查看旧恢复码。请尽快抄写或导出并删除旧文件，同时建议为设备开启锁屏。",
            color = Tokens.warnText,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier
                .fillMaxWidth()
                .padding(bottom = 12.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(Tokens.warnQuiet)
                .border(1.dp, Tokens.warn, RoundedCornerShape(12.dp))
                .padding(horizontal = 12.dp, vertical = 10.dp),
        )
    }
    Box(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(Dimens.rCard))
            .background(Tokens.bg)
            .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
            .padding(horizontal = 14.dp, vertical = 16.dp),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            code.ifBlank { "旧文件内容为空或无法读取" },
            color = if (code.isBlank()) Tokens.muted else Tokens.fg,
            fontFamily = FontFamily.Monospace,
            fontSize = 14.sp,
            textAlign = TextAlign.Center,
        )
    }
    if (code.isNotBlank()) {
        Row(
            Modifier.fillMaxWidth().padding(top = 12.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            QuietButton("复制恢复码", Modifier.weight(1f)) { onCopy(code) }
            QuietButton("导出文件", Modifier.weight(1f), onClick = onExport)
        }
    }
    if (paths.isNotEmpty()) {
        Text(
            "待清理文件：\n${paths.joinToString("\n")}",
            color = Tokens.muted,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            lineHeight = 16.sp,
            modifier = Modifier.padding(top = 12.dp),
        )
    }
    if (failedPaths.isNotEmpty()) {
        Text(
            "上次删除失败，请检查权限或手动删除：\n${failedPaths.joinToString("\n")}",
            color = Tokens.dangerText,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            lineHeight = 16.sp,
            modifier = Modifier.padding(top = 8.dp),
        )
    }
    if (foreignPaths.isNotEmpty()) {
        Text(
            "有旧恢复码文件不属于当前的库，未删除，请核对后手动处理：\n${foreignPaths.joinToString("\n")}",
            color = Tokens.warnText,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier
                .fillMaxWidth()
                .padding(top = 8.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(Tokens.warnQuiet)
                .border(1.dp, Tokens.warn, RoundedCornerShape(12.dp))
                .padding(horizontal = 12.dp, vertical = 10.dp),
        )
    }
    Row(
        Modifier
            .fillMaxWidth()
            .padding(top = 14.dp, bottom = 14.dp)
            .clip(RoundedCornerShape(12.dp))
            .clickable(role = Role.Checkbox) { savedConfirmed = !savedConfirmed }
            .padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Box(
            Modifier
                .size(22.dp)
                .clip(RoundedCornerShape(6.dp))
                .background(if (savedConfirmed) Tokens.accent else Tokens.raised)
                .border(1.dp, if (savedConfirmed) Tokens.accent else Tokens.borderStrong, RoundedCornerShape(6.dp)),
            contentAlignment = Alignment.Center,
        ) {
            if (savedConfirmed) {
                Text("✓", color = Tokens.onAccent, fontSize = 12.sp, fontWeight = FontWeight.Bold)
            }
        }
        Text("我已抄写或导出这份恢复码", color = Tokens.fg, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
    }
    PrimaryButton("清零并删除旧明文文件", enabled = savedConfirmed, onClick = onDelete)
    Spacer(Modifier.height(10.dp))
    QuietButton("稍后处理", onClick = onClose)
}

@Composable
fun UnlockPane(
    state: UiState,
    skipVisual: Boolean,
    onFingerprint: () -> Unit,
    onUnlock: (String) -> Unit,
    onUnlockPassword: (String) -> Unit,
) {
    val plan = VaultAuthFlow.resolveUnlockScreen(
        canFingerprint = state.canFingerprint,
        hasPassword = state.hasPassword,
    )
    val auto = state.canFingerprint && (state.pending.isNotEmpty() || state.fromNotification)
    var asked by remember { mutableStateOf(false) }
    var showRecovery by remember(plan.expandRecoveryByDefault) { mutableStateOf(plan.expandRecoveryByDefault) }
    var code by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    LaunchedEffect(auto) {
        if (auto && !asked) {
            asked = true
            onFingerprint()
        }
    }
    if (skipVisual) {
        Box(Modifier.fillMaxSize().background(Tokens.bg))
        return
    }
    val pending = state.pending
    Column(Modifier.fillMaxSize()) {
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = Dimens.page, vertical = 20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            if (plan.showFingerprintPrimary) {
                Box(contentAlignment = Alignment.Center) {
                    Box(Modifier.size(148.dp).clip(CircleShape).background(Tokens.accentQuiet))
                    Box(
                        Modifier
                            .size(132.dp)
                            .clip(CircleShape)
                            .border(1.5.dp, Tokens.accent, CircleShape)
                            .clickable(role = Role.Button, onClick = onFingerprint)
                            .semantics { contentDescription = "指纹解锁" }
                            .focusRing(66.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(UnlockerIcons.Fingerprint, contentDescription = null, tint = Tokens.accentText, modifier = Modifier.size(52.dp))
                    }
                }
            } else {
                Box(contentAlignment = Alignment.Center) {
                    Box(Modifier.size(116.dp).clip(CircleShape).background(Tokens.raised))
                    Box(
                        Modifier
                            .size(100.dp)
                            .clip(CircleShape)
                            .border(1.dp, Tokens.borderStrong, CircleShape),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(UnlockerIcons.Lock, contentDescription = null, tint = Tokens.muted, modifier = Modifier.size(40.dp))
                    }
                }
            }
            Spacer(Modifier.height(10.dp))
            Text(
                if (pending.isNotEmpty()) "有 ${pending.size} 条请求在等你" else "库已锁上",
                color = Tokens.fg,
                fontSize = 34.sp,
                fontWeight = W650,
                lineHeight = 45.sp,
                letterSpacing = 0.sp,
                textAlign = TextAlign.Center,
            )
            if (pending.isNotEmpty()) {
                Text(
                    pending.joinToString(" · ") { it.item },
                    color = Tokens.muted,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 13.sp,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 8.dp),
                )
            }
            if (plan.fingerprintUnavailableHint.isNotBlank()) {
                Text(
                    plan.fingerprintUnavailableHint,
                    color = Tokens.muted,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 10.dp, start = 12.dp, end = 12.dp),
                )
            }
        }
        ActionsColumn {
            if (plan.showFingerprintPrimary) {
                PrimaryButton("指纹解锁", onClick = onFingerprint)
            }
            if (plan.showPasswordSection) {
                Field(password, { password = it }, "解锁密码", placeholder = "输入解锁密码", secret = true)
                if (plan.passwordIsPrimary) {
                    PrimaryButton("密码解锁", enabled = password.isNotBlank()) {
                        val pw = password
                        password = ""
                        onUnlockPassword(pw)
                    }
                } else {
                    QuietButton("密码解锁") {
                        val pw = password
                        password = ""
                        onUnlockPassword(pw)
                    }
                }
            }
            if (plan.recoveryIsPrimary) {
                Field(code, { code = it }, "恢复码", placeholder = "粘贴恢复码")
                PrimaryButton("用恢复码解锁", enabled = code.isNotBlank()) {
                    val c = code
                    code = ""
                    onUnlock(c)
                }
            } else if (showRecovery) {
                Field(code, { code = it }, "恢复码", placeholder = "粘贴恢复码")
                QuietButton("用恢复码解锁") {
                    val c = code
                    code = ""
                    onUnlock(c)
                }
            } else {
                DeclineButton("用恢复码") { showRecovery = true }
            }
        }
    }
}
