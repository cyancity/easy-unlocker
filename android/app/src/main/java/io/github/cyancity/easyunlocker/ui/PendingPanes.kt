package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.VaultItem

@Composable
fun PickerSheet(
    items: List<VaultItem>,
    forCA: Boolean,
    onAddNew: () -> Unit,
    onChoose: (String) -> Unit,
) {
    Text(
        if (forCA) "用哪条 CA 签" else "放出哪一条",
        color = Tokens.fg,
        fontSize = 17.sp,
        fontWeight = W650,
        lineHeight = 24.sp,
        modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 12.dp),
    )
    HairList {
        // 新建入口固定在第一行：未匹配/已匹配/sign 三种场景下位置都一样。
        Column(
            Modifier
                .fillMaxWidth()
                .clickable(role = Role.Button, onClick = onAddNew)
                .padding(vertical = 12.dp),
        ) {
            Text(
                "＋ 新建条目",
                color = Tokens.accentText,
                fontFamily = FontFamily.Monospace,
                fontSize = 16.sp,
                fontWeight = FontWeight.SemiBold,
            )
        }
        if (items.isNotEmpty()) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
        items.forEachIndexed { i, it ->
            Column(
                Modifier
                    .fillMaxWidth()
                    .clickable(role = Role.Button, onClick = { onChoose(it.id) })
                    .padding(vertical = 12.dp),
            ) {
                Text(it.name, color = Tokens.fg, fontFamily = FontFamily.Monospace, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
                Text("••••••••", color = Tokens.muted, fontFamily = FontFamily.Monospace, fontSize = 13.sp, modifier = Modifier.padding(top = 4.dp))
                if (it.aliases.isNotEmpty()) {
                    Row(Modifier.padding(top = 6.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Chip("别名 ${it.aliases.first()}")
                    }
                }
            }
            if (i != items.lastIndex) Box(Modifier.fillMaxWidth().height(1.dp).background(Tokens.border))
        }
    }
}

/**
 * 批准页就地新建条目：字段与编辑页同款。保存成功后由 ViewModel 把新条目
 * 选进发起这张表单的请求卡（requestId 绑定）；校验/写库失败只把错误留在表单内，不关弹层。
 */
@Composable
fun AddItemSheet(
    requestId: String,
    prefill: String,
    forCA: Boolean,
    error: String,
    onChange: () -> Unit,
    onCancel: () -> Unit,
    onSave: (String, String, String, String) -> Boolean,
) {
    var name by remember(prefill) { mutableStateOf(prefill) }
    var secret by remember { mutableStateOf("") }
    var note by remember { mutableStateOf("") }
    Text("新建条目", color = Tokens.fg, fontSize = 17.sp, fontWeight = W650, lineHeight = 24.sp, modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 12.dp))
    if (forCA) {
        Text(
            "这条会当 CA 用——密码或备注里要有一把 OpenSSH ed25519 私钥（可点下面生成）。",
            color = Tokens.muted,
            fontSize = 12.sp,
            lineHeight = 18.sp,
            modifier = Modifier.padding(start = 6.dp, end = 6.dp, bottom = 14.dp),
        )
    }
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
        Text(error, color = Tokens.dangerText, fontSize = 12.sp, fontWeight = W650, lineHeight = 18.sp, modifier = Modifier.padding(top = 14.dp))
    }
    Spacer(Modifier.height(18.dp))
    PrimaryButton("保存并选用") {
        // 保存失败时错误已经在表单里，弹层留着让用户改；成功才关。
        if (onSave(requestId, name, secret, note)) onCancel()
    }
    Spacer(Modifier.height(10.dp))
    QuietButton("取消", onClick = onCancel)
}
