package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.unit.dp
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 设计 token 的截图：字阶、颜色角色、类别色、图标、环境光上的玻璃。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class TokenShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    /** 审查 P2-6.4：比 2dp 还小的玻璃面，内缩描边的尺寸夹到 0，画的时候不崩。 */
    @Test fun tinyGlassDraws() {
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                Row {
                    Box(Modifier.size(1.dp).euGlass(RoundedCornerShape(12.dp)))
                    Box(Modifier.size(0.dp).euGlass(RoundedCornerShape(12.dp), GlassKind.Thick, float = true))
                    Box(Modifier.size(1.dp).lens(RoundedCornerShape(50), Eu.c))
                }
            }
        }
        rule.onRoot().captureToImage()
    }

    @Test fun tokens() = rule.shoot("pr1a-tokens") {
        val c = Eu.c
        Box(Modifier.fillMaxSize()) {
            AmbientBackdrop()
            Column(Modifier.fillMaxSize().padding(top = 112.dp, start = EuDimens.page, end = EuDimens.page), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text("display 有 2 条请求在等你", style = Eu.t.display, color = c.fg)
                Text("title 凭据库", style = Eu.t.title, color = c.fg)
                Text("detail OpenAI 接口密钥", style = Eu.t.detail, color = c.fg)
                Text("sub 还在排队 3 条", style = Eu.t.sub, color = c.fg)
                Text("name 阿里云 OSS 访问密钥", style = Eu.t.name, color = c.fg)
                Text("body 值已用这次请求的临时公钥封好，网关只转发、解不开。", style = Eu.t.body, color = c.fg)
                Text("small 30 条，14:01 已同步", style = Eu.t.small, color = c.muted)
                Text("mono OPENAI_API_KEY 04:59", style = Eu.t.mono, color = c.fg)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    listOf(c.accent, c.accentText, c.accentQuiet, c.okText, c.okQuiet, c.warnText, c.warnQuiet, c.dangerText, c.dangerQuiet)
                        .forEach { Swatch(it) }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    listOf(c.login, c.totp, c.api, c.token, c.db, c.key).forEach { cc ->
                        Box(Modifier.size(32.dp).background(cc.tileBg, RoundedCornerShape(8.dp)), contentAlignment = Alignment.Center) {
                            Box(Modifier.size(12.dp).background(cc.tileFg, RoundedCornerShape(3.dp)))
                        }
                    }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    listOf(
                        EuIcons.Inbox, EuIcons.Vault, EuIcons.Settings, EuIcons.Search, EuIcons.Refresh, EuIcons.Plus,
                        EuIcons.Copy, EuIcons.Eye, EuIcons.Finger, EuIcons.Timer, EuIcons.CatKey, EuIcons.CatDb,
                    ).forEach { Icon(it, null, tint = c.fg, modifier = Modifier.size(24.dp)) }
                }
                Box(
                    Modifier.fillMaxWidth().height(56.dp).euGlass(RoundedCornerShape(EuDimens.rCard), GlassKind.Thick, float = true),
                    contentAlignment = Alignment.Center,
                ) { Text("厚玻璃浮层", style = Eu.t.name, color = c.fg) }
            }
            Box(
                Modifier.fillMaxWidth().height(96.dp).euGlass(RoundedCornerShape(bottomStart = EuDimens.rSurface, bottomEnd = EuDimens.rSurface)),
                contentAlignment = Alignment.CenterStart,
            ) { Text("玻璃顶栏", style = Eu.t.title, color = c.fg, modifier = Modifier.padding(start = EuDimens.page)) }
        }
    }

    @androidx.compose.runtime.Composable
    private fun Swatch(color: Color) {
        Box(Modifier.size(30.dp).background(color, RoundedCornerShape(8.dp)))
    }
}
