package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.width
import io.github.cyancity.easyunlocker.data.CredCategory
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** v2 基础组件的截图：360/412 宽 × 浅深色，和设计稿 shots/ 对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class ControlShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    /** 审查 P2-6.5：没有复制态的图标按钮不再按「已复制」占宽；复制态下读屏读「已复制」。 */
    @Test fun buttonDoneWidthAndSemantics() {
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                Column {
                    EuButton("扫", {}, Modifier.testTag("plain"), icon = EuIcons.Copy)
                    EuButton("扫", {}, Modifier.testTag("copyable"), icon = EuIcons.Copy, done = false)
                    EuButton("复制", {}, icon = EuIcons.Copy, done = true)
                }
            }
        }
        val plain = rule.onNodeWithTag("plain").getUnclippedBoundsInRoot().width
        val copyable = rule.onNodeWithTag("copyable").getUnclippedBoundsInRoot().width
        assertTrue("plain=$plain copyable=$copyable", plain < copyable)
        rule.onAllNodesWithText("已复制").assertCountEquals(1)
        rule.onAllNodesWithText("复制").assertCountEquals(0)
    }

    @Test fun controls() = rule.shoot("pr1b-controls") {
        Box(Modifier.fillMaxSize()) {
            AmbientBackdrop()
            Column(
                Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(EuDimens.page),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                EuButton("用指纹解锁", {}, style = BtnStyle.Primary, wide = true)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    EuButton("按住显示", {}, icon = EuIcons.Eye, modifier = Modifier.weight(1f))
                    EuButton("复制密钥", {}, style = BtnStyle.Soft, icon = EuIcons.Copy, modifier = Modifier.weight(1f))
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    EuButton("复制", {}, icon = EuIcons.Copy, done = true)
                    EuButton("拒绝", {}, style = BtnStyle.GhostDanger)
                    EuButton("改用途", {}, style = BtnStyle.Text, icon = EuIcons.Pencil)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    StatusChip("完全匹配", Tone.Ok)
                    StatusChip("23 天过期", Tone.Warn, EuIcons.Alert)
                    StatusChip("主力机")
                }
                Notice(Tone.Warn, "连接中断", body = "上次同步 14:00，正在自动重试") { NoticeButton("现在重试", {}) }
                Notice(Tone.Danger, "发现旧版明文恢复码文件")
                EuTextField("", {}, label = "名称", placeholder = "比如 OpenAI 接口密钥", hint = "和 easyGet 里的请求名可以不同")
                EuTextField("#items", {}, label = "名称", error = "这个名字留给系统用，换一个")
                EuSegmented(listOf("仅这次", "15 分钟", "2 小时", "8 小时"), 2, {})
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
                    CredCategory.entries.forEach { CategoryTile(it.short.take(1), it) }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
                    CredCategory.entries.forEach { CategoryDot(it) }
                    EuSwitch(true)
                    EuSwitch(false)
                }
                RadioRow("立即", true, {}, note = "最安全")
                RadioRow("直到关闭 App", false, {})
                CheckRow("我已抄下或导出这份恢复码", true, {})
                MonoBlock("easyGet OPENAI_API_KEY", onCopy = {})
                Spacer(Modifier.height(EuDimens.contentBottom))
            }
        }
    }
}
