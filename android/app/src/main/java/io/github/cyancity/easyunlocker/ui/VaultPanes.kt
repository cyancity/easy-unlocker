package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.crypto.OpenSshKey

@Composable
fun EditPane(
    isNew: Boolean,
    initialName: String,
    initialSecret: String,
    initialNote: String,
    error: String,
    onChange: () -> Unit,
    onCancel: () -> Unit,
    onSave: (String, String, String) -> Unit,
) {
    var name by remember(initialName) { mutableStateOf(initialName) }
    var secret by remember(initialSecret) { mutableStateOf(initialSecret) }
    var note by remember(initialNote) { mutableStateOf(initialNote) }
    Column(Modifier.fillMaxSize()) {
        AppBar(if (isNew) "添加条目" else "编辑条目", onCancel, backLabel = "取消", backIcon = UnlockerIcons.Close)
        Column(
            Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = Dimens.page)
                .verticalScroll(rememberScrollState())
                .padding(top = 14.dp),
        ) {
            Field(name, { name = it; onChange() }, "名称", error = error.isNotBlank(), placeholder = "OPENAI_API_KEY")
            Field(secret, { secret = it; onChange() }, "密码 · 短值", error = error.isNotBlank(), placeholder = "粘贴 token / 密码")
            Field(
                note,
                { note = it; onChange() },
                "备注 · 长文本（可空）",
                error = error.isNotBlank(),
                placeholder = "SSH 私钥、整段 .env 放这里",
                multiline = true,
            )
            if (OpenSshKey.looksLikePrivateKey(note)) {
                Text(
                    "备注里是一把 SSH 私钥——这条可以当 CA 给 easyGet ssh 签证书。",
                    color = Tokens.accentText,
                    fontSize = 12.sp,
                    lineHeight = 18.sp,
                    modifier = Modifier.padding(top = 6.dp),
                )
            } else {
                Text(
                    "要当 SSH CA 用的话：",
                    color = Tokens.muted,
                    fontSize = 12.sp,
                    modifier = Modifier.padding(top = 6.dp),
                )
                QuietButton("生成一把 SSH CA 私钥填进备注", modifier = Modifier.padding(top = 8.dp)) {
                    note = OpenSshKey.generate().toPem()
                    onChange()
                }
            }
            if (error.isNotBlank()) {
                Text(error, color = Tokens.dangerText, fontSize = 12.sp, fontWeight = W650, lineHeight = 18.sp)
            } else {
                Text("和 easyGet 里的请求名可以不同，审批时手选对齐。", color = Tokens.muted, fontSize = 12.sp, lineHeight = 18.sp)
            }
        }
        ActionsColumn {
            PrimaryButton("保存") { onSave(name, secret, note) }
        }
    }
}

@Composable
fun ItemMenuSheet(onEdit: () -> Unit, onDelete: () -> Unit) {
    Text("条目操作", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 12.dp))
    HairList {
        Box(
            Modifier
                .fillMaxWidth()
                .height(60.dp)
                .clickable(role = Role.Button, onClick = onEdit)
                .padding(vertical = 12.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            Text("编辑名称、密码与备注", color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650)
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
            Text("删除这条凭据", color = Tokens.dangerText, fontFamily = FontFamily.Monospace, fontSize = 15.sp, fontWeight = W650)
        }
    }
}

@Composable
fun ConfirmDeleteSheet(name: String, onConfirm: () -> Unit, onCancel: () -> Unit) {
    Text("删除 $name？", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(horizontal = 6.dp))
    Text(
        "删除后无法撤销。恢复只能靠密文备份 + 恢复码。",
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
        Text("删除", color = Tokens.onDanger, fontSize = 16.sp, fontWeight = W650)
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}
