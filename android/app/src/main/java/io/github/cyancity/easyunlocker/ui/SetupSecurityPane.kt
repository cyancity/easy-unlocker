package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.widthIn
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.OnboardingSource
import io.github.cyancity.easyunlocker.data.VaultAuthFlow

/** 引导页顶上那行小字：三步走到哪一步，第一步按来源写。 */
internal fun onboardingStepText(source: OnboardingSource, canFingerprint: Boolean): String {
    val first = when (source) {
        OnboardingSource.CREATE -> "恢复码"
        OnboardingSource.IMPORT -> "导入备份"
        OnboardingSource.RECOVERY_UNLOCK -> "恢复码解锁"
    }
    return if (canFingerprint) {
        "第 3 步，共 3 步：$first、指纹封存都好了"
    } else {
        "第 2 步，共 3 步：${first}好了，还差指纹封存"
    }
}

/**
 * 建库、导入或用恢复码解锁之后的引导：确认指纹封存（失败或取消可以一键重试），
 * 再引导设解锁密码，然后进库。
 */
@Composable
fun SetupSecurityPane(
    state: UiState,
    onEnableBiometric: () -> Unit,
    onCompletePassword: (String, String) -> Unit,
    onSkipPassword: () -> Unit,
    onClearError: () -> Unit,
    onOpenLegacyRecovery: () -> Unit = {},
) {
    val c = Eu.c
    val legacy = state.legacyRecoveryFiles.isNotEmpty() || state.legacyRecoveryDeleteFailedPaths.isNotEmpty()
    var pw by remember { mutableStateOf("") }
    var confirm by remember { mutableStateOf("") }
    val localError = when {
        confirm.isNotEmpty() && pw != confirm -> "两次输入的密码不一样"
        pw.isNotEmpty() && pw.isBlank() -> "解锁密码不能全是空格"
        pw.isNotEmpty() && pw.length < VaultAuthFlow.MIN_PASSWORD_LENGTH ->
            "解锁密码至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位"
        else -> ""
    }
    val displayError = state.formError.ifBlank { localError }
    val canSubmit = VaultAuthFlow.validatePassword(pw, confirm) == null

    AuthPage(
        above = if (!legacy) null else {
            { LegacyRecoveryNoticeBanner(state.legacyRecoveryFiles, state.legacyRecoveryDeleteFailedPaths, onOpenLegacyRecovery, Modifier.widthIn(max = 480.dp)) }
        },
    ) {
        Text(onboardingStepText(state.onboardingSource, state.canFingerprint), style = Eu.t.small, color = c.muted)
        Text("完成解锁配置", style = Eu.t.display, color = c.fg)
        Text("配好指纹封存和解锁密码，日常打开和批准请求都不用再输恢复码。", style = Eu.t.body, color = c.muted)
        BiometricStatus(state.canFingerprint, state.biometricSealError, onEnableBiometric)
        SectionLabel("设置解锁密码")
        Text(
            "指纹用不了时的备用解锁和批准方式，至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位。只在这台手机上加密封存，不存明文。",
            style = Eu.t.small,
            color = c.muted,
        )
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
            EuTextField(
                pw,
                { pw = it; onClearError() },
                label = "解锁密码",
                placeholder = "至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位",
                secret = true,
            )
            EuTextField(
                confirm,
                { confirm = it; onClearError() },
                label = "再输一次",
                placeholder = "再输一次解锁密码",
                secret = true,
                error = displayError.ifBlank { null },
            )
        }
        EuButton(
            "保存密码并进入保险库",
            {
                val p = pw
                val cf = confirm
                pw = ""
                confirm = ""
                onCompletePassword(p, cf)
            },
            style = BtnStyle.Primary,
            wide = true,
            enabled = canSubmit,
        )
        Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
            EuButton(
                "稍后设置密码",
                {
                    pw = ""
                    confirm = ""
                    onSkipPassword()
                },
                style = BtnStyle.Text,
                wide = true,
            )
            Text("跳过后随时可以在「设置」里的「解锁密码」补设。", style = Eu.t.small, color = c.muted, textAlign = TextAlign.Center, modifier = Modifier.fillMaxWidth())
        }
    }
}

@Composable
private fun BiometricStatus(enabled: Boolean, error: String, onEnable: () -> Unit) {
    if (enabled) {
        Notice(Tone.Ok, "指纹封存已开启", body = "库的钥匙已经用系统密钥库按指纹封存，下次打开直接按指纹。")
    } else {
        Notice(
            Tone.Warn,
            "还没开指纹封存",
            body = error.ifBlank { "按一次指纹就能封存钥匙，之后打开不用再输恢复码。" },
            icon = EuIcons.Finger,
            actions = { NoticeButton("开启指纹封存", onClick = onEnable) },
        )
    }
}
