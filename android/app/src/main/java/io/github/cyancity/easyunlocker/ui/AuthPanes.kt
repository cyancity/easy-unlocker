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
            PrimaryButton("指纹确认并创建", enabled = savedConfirmed, onClick = onCreate)
            QuietButton("导入已有备份", onClick = onImport)
        }
    }
}

@Composable
fun LegacyRecoveryDeletedBanner(onDismiss: () -> Unit) {
    val shape = RoundedCornerShape(14.dp)
    Column(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = Dimens.page, vertical = 10.dp)
            .clip(shape)
            .background(Tokens.warnQuiet)
            .border(1.dp, Tokens.warn, shape)
            .padding(horizontal = 14.dp, vertical = 12.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(UnlockerIcons.Warn, contentDescription = null, tint = Tokens.warnText, modifier = Modifier.size(16.dp))
            Text(
                "已删除旧版明文恢复码文件",
                color = Tokens.warnText,
                fontSize = 13.sp,
                fontWeight = W650,
            )
        }
        Text(
            "应用已自动删除之前写入外部 Documents 或本地的明文恢复码文件。请确认你自己已另外抄写或留存恢复码。",
            color = Tokens.warnText,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(top = 6.dp),
        )
        Box(
            Modifier
                .padding(top = 10.dp)
                .clip(RoundedCornerShape(999.dp))
                .border(1.dp, Tokens.warn, RoundedCornerShape(999.dp))
                .clickable(role = Role.Button, onClick = onDismiss)
                .padding(horizontal = 12.dp, vertical = 6.dp),
        ) {
            Text("我已确认留存", color = Tokens.warnText, fontSize = 12.sp, fontWeight = W650)
        }
    }
}

@Composable
fun UnlockPane(
    state: UiState,
    skipVisual: Boolean,
    onFingerprint: () -> Unit,
    onUnlock: (String) -> Unit,
    onUnlockPassword: (String) -> Unit,
) {
    val auto = state.canFingerprint && (state.pending.isNotEmpty() || state.fromNotification)
    var asked by remember { mutableStateOf(false) }
    var showRecovery by remember { mutableStateOf(false) }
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
            Modifier.weight(1f).fillMaxWidth().padding(horizontal = Dimens.page),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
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
        }
        ActionsColumn {
            PrimaryButton("指纹解锁", onClick = onFingerprint)
            if (state.hasPassword) {
                Field(password, { password = it }, "解锁密码", placeholder = "输入解锁密码", secret = true)
                QuietButton("密码解锁") { onUnlockPassword(password) }
            }
            if (showRecovery) {
                Field(code, { code = it }, "恢复码", placeholder = "粘贴恢复码")
                QuietButton("用恢复码解锁") { onUnlock(code) }
            } else {
                DeclineButton("用恢复码") { showRecovery = true }
            }
        }
    }
}
