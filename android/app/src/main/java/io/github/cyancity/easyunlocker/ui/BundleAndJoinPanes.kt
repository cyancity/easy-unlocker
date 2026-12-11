package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import io.github.cyancity.easyunlocker.VaultSession
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
private fun FieldPill(label: String, selected: Boolean, onClick: () -> Unit) {
    Box(
        Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(if (selected) Tokens.accent else Tokens.raised)
            .border(1.dp, if (selected) Tokens.accent else Tokens.borderStrong, RoundedCornerShape(999.dp))
            .clickable(role = Role.RadioButton, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 5.dp),
    ) {
        Text(
            label,
            color = if (selected) Tokens.onAccent else Tokens.muted,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            fontWeight = FontWeight.SemiBold,
        )
    }
}

@Composable
fun JoinLinkCard(
    joinLinkUrl: String,
    onGenerate: (Boolean) -> Unit,
    onDelete: () -> Unit,
    onToast: (String) -> Unit,
) {
    val context = LocalContext.current
    Column(
        Modifier
            .fillMaxWidth()
            .padding(bottom = 16.dp)
            .clip(RoundedCornerShape(Dimens.rCard))
            .background(Tokens.surface)
            .border(1.dp, Tokens.border, RoundedCornerShape(Dimens.rCard))
            .padding(14.dp),
    ) {
        Text("推送式加入链接", color = Tokens.fg, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
        Text(
            "新机器运行 easyGet join <链接> 即可推送到本机审批，无需抄配对码。",
            color = Tokens.muted,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(top = 4.dp),
        )
        if (joinLinkUrl.isNotBlank()) {
            Text(
                joinLinkUrl,
                color = Tokens.accentText,
                fontFamily = FontFamily.Monospace,
                fontSize = 12.sp,
                modifier = Modifier.padding(top = 10.dp),
            )
            Row(Modifier.padding(top = 10.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FieldPill("复制", selected = true) {
                    VaultSession.copySensitive(context, "easy-unlocker-join", joinLinkUrl)
                    onToast("加入链接已复制")
                }
                FieldPill("轮换", selected = false) { onGenerate(true) }
                FieldPill("作废", selected = false) { onDelete() }
            }
        } else {
            Row(Modifier.padding(top = 10.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FieldPill("生成加入链接", selected = true) { onGenerate(false) }
                FieldPill("轮换链接", selected = false) { onGenerate(true) }
                FieldPill("作废现有链接", selected = false) { onDelete() }
            }
        }
    }
}
