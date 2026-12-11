package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import io.github.cyancity.easyunlocker.VaultSession
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.BundleRowState
import io.github.cyancity.easyunlocker.data.BundleWire
import io.github.cyancity.easyunlocker.data.JoinRequest
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.VaultItem

@Composable
fun BundleBody(
    state: UiState,
    req: PendingRequest,
    now: Long,
    onToggleRow: (String, Int) -> Unit,
    onPickRow: (PendingRequest, Int, BundleRowState) -> Unit,
    onAddRowNew: (PendingRequest, Int, BundleRowState) -> Unit,
    onSelectRowField: (String, Int, String) -> Unit,
    onSelectLease: (String, Int) -> Unit,
) {
    val remain = req.remainingSeconds(now)
    val batchAllowed = ApprovalPolicy.isBatchAllowed(req)
    Column(Modifier.fillMaxWidth().padding(bottom = 16.dp)) {
        Text(
            "${req.requester.ifBlank { "请求方" }} 要 ${req.bundleRows.size} 个条目",
            color = Tokens.fg,
            fontSize = 20.sp,
            fontWeight = FontWeight.SemiBold,
            lineHeight = 28.sp,
        )
        Text(
            if (batchAllowed) "剩余 ${remain}s · 批量放行（不落盘）" else "剩余 ${remain}s · 含落盘标记（禁止批量放行）",
            color = if (batchAllowed) Tokens.muted else Tokens.warnText,
            fontFamily = FontFamily.Monospace,
            fontSize = 12.sp,
            modifier = Modifier.padding(top = 6.dp),
        )
        if (!batchAllowed) {
            val warnShape = RoundedCornerShape(14.dp)
            Column(
                Modifier
                    .fillMaxWidth()
                    .padding(top = 12.dp)
                    .clip(warnShape)
                    .background(Tokens.warnQuiet)
                    .border(1.5.dp, Tokens.warn, warnShape)
                    .padding(horizontal = 14.dp, vertical = 12.dp),
            ) {
                Text("会写到磁盘 · 禁止批量批准", color = Tokens.warnText, fontSize = 13.sp, fontWeight = W650)
                Text(
                    "目标路径：${ApprovalPolicy.diskTargetLabel(req.target)}\n带落盘标记的请求不能走批量放行，请拒绝后改用单条指纹确认。",
                    color = Tokens.warnText,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    modifier = Modifier.padding(top = 4.dp),
                )
            }
        }
        if (req.purpose.isNotBlank()) {
            Text(
                req.purpose,
                color = Tokens.fg,
                fontSize = 14.sp,
                lineHeight = 20.sp,
                modifier = Modifier.padding(top = 12.dp),
            )
        }
        Spacer(Modifier.height(12.dp))
        CommandBlock(req.commandLine)
        Spacer(Modifier.height(14.dp))

        req.bundleRows.forEachIndexed { index, row ->
            val matched = state.items.firstOrNull { it.id == row.selectedItemId }
            BundleItemRowCard(
                row = row,
                matched = matched,
                onToggle = { onToggleRow(req.request_id, index) },
                onPick = { onPickRow(req, index, row) },
                onAddNew = { onAddRowNew(req, index, row) },
                onField = { field -> onSelectRowField(req.request_id, index, field) },
            )
            Spacer(Modifier.height(10.dp))
        }

        val leaseChoices = ApprovalPolicy.leaseOptionsFor(req)
        if (leaseChoices.isNotEmpty()) {
            LeaseSelectorBlock(
                choices = leaseChoices,
                selectedTtl = req.selectedLeaseTtl,
                revocable = ApprovalPolicy.isRevocableLease(req),
                onSelect = { ttl -> onSelectLease(req.request_id, ttl) },
            )
        }
    }
}

@Composable
private fun BundleItemRowCard(
    row: BundleRowState,
    matched: VaultItem?,
    onToggle: () -> Unit,
    onPick: () -> Unit,
    onAddNew: () -> Unit,
    onField: (String) -> Unit,
) {
    val hasValue = matched != null &&
        if (row.selectedField == VaultField.NOTE) matched.note.isNotBlank() else matched.secret.isNotBlank()
    Column(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(Dimens.rCard))
            .background(Tokens.surface)
            .border(1.dp, if (row.checked && !hasValue) Tokens.warn else Tokens.border, RoundedCornerShape(Dimens.rCard))
            .padding(14.dp),
    ) {
        Row(
            Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                Modifier
                    .size(22.dp)
                    .clip(RoundedCornerShape(6.dp))
                    .background(if (row.checked) Tokens.accent else Tokens.raised)
                    .border(1.dp, if (row.checked) Tokens.accent else Tokens.borderStrong, RoundedCornerShape(6.dp))
                    .clickable(role = Role.Checkbox, onClick = onToggle),
                contentAlignment = Alignment.Center,
            ) {
                if (row.checked) Text("✓", color = Tokens.onAccent, fontSize = 12.sp, fontWeight = FontWeight.Bold)
            }
            Column(Modifier.weight(1f)) {
                Text(
                    row.env,
                    color = Tokens.fg,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                )
                Text(
                    if (matched != null) "→ ${matched.name}" else "未匹配（请求：${row.item}）",
                    color = if (matched != null) Tokens.okText else Tokens.warnText,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 12.sp,
                    modifier = Modifier.padding(top = 2.dp),
                )
            }
            Text(
                if (matched != null) "换一条" else "选条目",
                color = Tokens.accentText,
                fontFamily = FontFamily.Monospace,
                fontSize = 12.sp,
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .clickable(role = Role.Button, onClick = onPick)
                    .padding(horizontal = 8.dp, vertical = 4.dp),
            )
            if (matched == null) {
                Text(
                    "新建",
                    color = Tokens.okText,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 12.sp,
                    modifier = Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .clickable(role = Role.Button, onClick = onAddNew)
                        .padding(horizontal = 8.dp, vertical = 4.dp),
                )
            }
        }
        if (matched != null && row.checked) {
            Row(
                Modifier.padding(top = 10.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                val isNote = row.selectedField == VaultField.NOTE
                FieldPill("密码", selected = !isNote) { onField(VaultField.PASSWORD) }
                FieldPill("备注", selected = isNote) { onField(VaultField.NOTE) }
            }
        }
    }
}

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

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun LeaseSelectorBlock(
    choices: List<Pair<Int, String>>,
    selectedTtl: Int,
    revocable: Boolean = false,
    onSelect: (Int) -> Unit,
) {
    Column(Modifier.fillMaxWidth().padding(top = 8.dp)) {
        Text(
            if (revocable) "免认证租约（仅不落盘 · 手机可随时吊销）" else "本机内存租约（可缩短，不能延长）",
            color = Tokens.muted,
            fontFamily = FontFamily.Monospace,
            fontSize = 11.sp,
            modifier = Modifier.padding(bottom = 8.dp),
        )
        FlowRow(
            Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            choices.forEach { (ttl, label) ->
                FieldPill(label, selected = selectedTtl == ttl) { onSelect(ttl) }
            }
        }
    }
}

@Composable
fun JoinRequestCard(
    req: JoinRequest,
    now: Long,
    duplicateWarning: Boolean = false,
    onApprove: () -> Unit,
    onDeny: () -> Unit,
) {
    val remain = req.remainingSeconds(now)
    Column(
        Modifier
            .fillMaxWidth()
            .padding(bottom = 14.dp)
            .clip(RoundedCornerShape(Dimens.rCard))
            .background(Tokens.surface)
            .border(1.dp, if (duplicateWarning) Tokens.warnText else Tokens.accent, RoundedCornerShape(Dimens.rCard))
            .padding(16.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween, modifier = Modifier.fillMaxWidth()) {
            Text("新设备申请加入", color = Tokens.fg, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
            Chip("剩余 ${remain}s", warn = remain < 60)
        }
        if (duplicateWarning) {
            Text(
                "注意：当前存在校验码相同或设备名相同的其他待批申请，请务必核对终端画面后再决定",
                color = Tokens.warnText,
                fontSize = 12.sp,
                fontWeight = FontWeight.SemiBold,
                modifier = Modifier.padding(top = 8.dp),
            )
        }
        Text(
            "设备名：${req.name} · 来源 IP：${req.remoteIp}",
            color = Tokens.muted,
            fontFamily = FontFamily.Monospace,
            fontSize = 12.sp,
            modifier = Modifier.padding(top = 8.dp),
        )
        Text(
            "请核对终端显示的 6 位校验码：",
            color = Tokens.muted,
            fontSize = 12.sp,
            modifier = Modifier.padding(top = 12.dp),
        )
        Text(
            req.sasCode(),
            color = Tokens.accentText,
            fontFamily = FontFamily.Monospace,
            fontSize = 28.sp,
            letterSpacing = 4.sp,
            fontWeight = FontWeight.Bold,
            modifier = Modifier.padding(top = 6.dp, bottom = 12.dp),
        )
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(Modifier.weight(1f)) { PrimaryButton("批准加入", onClick = onApprove) }
            Box(Modifier.weight(1f)) { DeclineButton("拒绝", onClick = onDeny) }
        }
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
