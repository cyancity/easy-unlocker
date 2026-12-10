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
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.OnboardingSource
import io.github.cyancity.easyunlocker.data.VaultAuthFlow

/**
 * Post-create / post-import / recovery-unlock onboarding step:
 * verifies biometric sealing status (with explicit one-tap retry on failure/cancel)
 * and guides the user to set an unlock password before entering the vault.
 */
@Composable
fun SetupSecurityPane(
    state: UiState,
    onEnableBiometric: () -> Unit,
    onCompletePassword: (String, String) -> Unit,
    onSkipPassword: () -> Unit,
    onClearError: () -> Unit,
) {
    var pw by remember { mutableStateOf("") }
    var confirm by remember { mutableStateOf("") }
    val localError = when {
        confirm.isNotEmpty() && pw != confirm -> "两次输入的密码不一致"
        pw.isNotEmpty() && pw.isBlank() -> "解锁密码不能全是空格"
        pw.isNotEmpty() && pw.length < VaultAuthFlow.MIN_PASSWORD_LENGTH ->
            "解锁密码至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位"
        else -> ""
    }
    val displayError = state.formError.ifBlank { localError }
    val canSubmit = VaultAuthFlow.validatePassword(pw, confirm) == null

    val step1Label = when (state.onboardingSource) {
        OnboardingSource.CREATE -> "1 恢复码 ✓"
        OnboardingSource.IMPORT -> "1 导入备份 ✓"
        OnboardingSource.RECOVERY_UNLOCK -> "1 恢复码解锁 ✓"
    }

    Column(Modifier.fillMaxSize()) {
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = Dimens.page, vertical = 20.dp),
        ) {
            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                StepChip(step1Label, done = true)
                StepChip(
                    if (state.canFingerprint) "2 指纹封存 ✓" else "2 指纹封存",
                    done = state.canFingerprint,
                    warn = !state.canFingerprint,
                )
                StepChip("3 设置密码", active = true)
            }
            Spacer(Modifier.height(18.dp))
            Text(
                "完成解锁配置",
                color = Tokens.fg,
                fontSize = 30.sp,
                fontWeight = W650,
                lineHeight = 38.sp,
            )
            Text(
                "配好指纹封存与解锁密码后，日常打开和批准请求都不用再输恢复码。",
                color = Tokens.muted,
                fontSize = 13.sp,
                lineHeight = 19.sp,
                modifier = Modifier.padding(top = 6.dp, bottom = 18.dp),
            )

            BiometricStatusCard(
                enabled = state.canFingerprint,
                error = state.biometricSealError,
                onEnable = onEnableBiometric,
            )

            Spacer(Modifier.height(22.dp))
            Text(
                "设置解锁密码",
                color = Tokens.fg,
                fontSize = 17.sp,
                fontWeight = W650,
                lineHeight = 24.sp,
            )
            Text(
                "指纹不可用时的备用解锁与批准方式，至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位。仅在本机加密封存，不保存明文。",
                color = Tokens.muted,
                fontSize = 12.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(top = 4.dp, bottom = 14.dp),
            )

            Field(
                value = pw,
                onChange = { pw = it; onClearError() },
                label = "解锁密码",
                placeholder = "至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位",
                secret = true,
                error = displayError.isNotBlank(),
            )
            Field(
                value = confirm,
                onChange = { confirm = it; onClearError() },
                label = "确认解锁密码",
                placeholder = "再输入一次解锁密码",
                secret = true,
                error = displayError.isNotBlank(),
            )
            if (displayError.isNotBlank()) {
                Text(
                    displayError,
                    color = Tokens.dangerText,
                    fontSize = 12.sp,
                    fontWeight = W650,
                    lineHeight = 18.sp,
                    modifier = Modifier.padding(bottom = 8.dp),
                )
            }
        }
        ActionsColumn {
            PrimaryButton("保存密码并进入保险库", enabled = canSubmit) {
                val p = pw
                val c = confirm
                pw = ""
                confirm = ""
                onCompletePassword(p, c)
            }
            DeclineButton("稍后设置密码") {
                pw = ""
                confirm = ""
                onSkipPassword()
            }
            Text(
                "跳过后仍可随时在「设置 → 解锁密码」中补设。",
                color = Tokens.muted,
                fontSize = 11.sp,
                lineHeight = 16.sp,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
    }
}

@Composable
private fun StepChip(
    text: String,
    done: Boolean = false,
    active: Boolean = false,
    warn: Boolean = false,
) {
    val bg = when {
        done -> Tokens.accentQuiet
        warn -> Tokens.warnQuiet
        active -> Tokens.surface
        else -> Tokens.raised
    }
    val border = when {
        done -> Tokens.accent
        warn -> Tokens.warn
        active -> Tokens.borderStrong
        else -> Tokens.border
    }
    val fg = when {
        done -> Tokens.accentText
        warn -> Tokens.warnText
        active -> Tokens.fg
        else -> Tokens.muted
    }
    val shape = RoundedCornerShape(999.dp)
    Box(
        Modifier
            .clip(shape)
            .background(bg)
            .border(1.dp, border, shape)
            .padding(horizontal = 10.dp, vertical = 5.dp),
    ) {
        Text(text, color = fg, fontFamily = FontFamily.Monospace, fontSize = 11.sp, fontWeight = W650)
    }
}

@Composable
private fun BiometricStatusCard(
    enabled: Boolean,
    error: String,
    onEnable: () -> Unit,
) {
    val shape = RoundedCornerShape(14.dp)
    val bg = if (enabled) Tokens.accentQuiet else Tokens.warnQuiet
    val borderColor = if (enabled) Tokens.accent else Tokens.warn
    val fgColor = if (enabled) Tokens.accentText else Tokens.warnText

    Column(
        Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(bg)
            .border(1.dp, borderColor, shape)
            .padding(horizontal = 14.dp, vertical = 12.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(
                if (enabled) UnlockerIcons.Check else UnlockerIcons.Fingerprint,
                contentDescription = null,
                tint = fgColor,
                modifier = Modifier.size(16.dp),
            )
            Text(
                if (enabled) "指纹封存已启用" else "尚未启用指纹封存",
                color = fgColor,
                fontSize = 14.sp,
                fontWeight = W650,
            )
        }
        Text(
            if (enabled) {
                "保险库密钥已通过系统密钥库完成指纹封存，下次打开可直接指纹解锁。"
            } else {
                error.ifBlank { "完成一次指纹验证即可封存密钥，之后打开无需重复输恢复码。" }
            },
            color = fgColor,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(top = 6.dp),
        )
        if (!enabled) {
            Box(
                Modifier
                    .padding(top = 10.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .border(1.dp, borderColor, RoundedCornerShape(999.dp))
                    .clickable(role = Role.Button, onClick = onEnable)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
            ) {
                Text("立即启用指纹封存", color = fgColor, fontSize = 12.sp, fontWeight = W650)
            }
        }
    }
}

/**
 * Shown on unlocked main screens whenever vault.wrap is missing so users never get silently left
 * without fingerprint sealing after cancelling or hitting a Keystore error.
 */
@Composable
fun BiometricSealBanner(
    error: String,
    onEnable: () -> Unit,
) {
    val shape = RoundedCornerShape(14.dp)
    Column(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = Dimens.page, vertical = 8.dp)
            .clip(shape)
            .background(Tokens.warnQuiet)
            .border(1.dp, Tokens.warn, shape)
            .padding(horizontal = 14.dp, vertical = 12.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(UnlockerIcons.Fingerprint, contentDescription = null, tint = Tokens.warnText, modifier = Modifier.size(16.dp))
            Text("尚未启用指纹封存", color = Tokens.warnText, fontSize = 13.sp, fontWeight = W650)
        }
        Text(
            error.ifBlank { "当前未写入指纹封存，下次解锁将无法直接刷指纹。点击下方按钮完成一次指纹确认即可启用。" },
            color = Tokens.warnText,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(top = 5.dp),
        )
        Box(
            Modifier
                .padding(top = 10.dp)
                .clip(RoundedCornerShape(999.dp))
                .border(1.dp, Tokens.warn, RoundedCornerShape(999.dp))
                .clickable(role = Role.Button, onClick = onEnable)
                .padding(horizontal = 12.dp, vertical = 6.dp),
        ) {
            Text("立即启用指纹封存", color = Tokens.warnText, fontSize = 12.sp, fontWeight = W650)
        }
    }
}
