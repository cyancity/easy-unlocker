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
import android.view.ViewGroup
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.click
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTouchInput
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.data.CredCategory
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** v2 外壳（顶栏、标签栏、提示、弹层）的截图：360/412 宽 × 浅深色，和设计稿 shots/ 对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class ChromeShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    /** 审查 P1-3：点面板里的标题和空白不关弹层，点遮罩才关。 */
    @Test fun sheetPanelTapDoesNotDismiss() {
        var dismissed = 0
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                EuSheetHost({ dismissed++ }) {
                    SheetTitle("给网关改个名", "只改这台手机上显示的名字。")
                    Spacer(Modifier.height(80.dp).fillMaxWidth().testTag("gap"))
                }
            }
        }
        rule.onNodeWithText("给网关改个名").performClick()
        rule.onNodeWithText("只改这台手机上显示的名字。").performClick()
        rule.onNodeWithTag("gap").performTouchInput { click(center) }
        assertEquals(0, dismissed)
        rule.onNodeWithContentDescription("关闭弹层").performTouchInput { click(topCenter) }
        assertEquals(1, dismissed)
    }

    /** 审查 P1-3：软键盘弹出时，面板底边跟着抬到键盘上面。 */
    @Test fun sheetRisesAboveKeyboard() {
        rule.runOnUiThread { WindowCompat.setDecorFitsSystemWindows(rule.activity.window, false) }
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                EuSheetHost({}) {
                    SheetTitle("给网关改个名")
                    Spacer(Modifier.height(48.dp).fillMaxWidth().testTag("last"))
                }
            }
        }
        val before = rule.onNodeWithTag("last").getUnclippedBoundsInRoot().bottom
        rule.runOnUiThread {
            val root = rule.activity.findViewById<ViewGroup>(android.R.id.content).getChildAt(0)
            val insets = WindowInsetsCompat.Builder()
                .setInsets(WindowInsetsCompat.Type.ime(), Insets.of(0, 0, 0, 900))
                .setVisible(WindowInsetsCompat.Type.ime(), true)
                .build()
            ViewCompat.dispatchApplyWindowInsets(root, insets)
        }
        rule.waitForIdle()
        val after = rule.onNodeWithTag("last").getUnclippedBoundsInRoot().bottom
        // 900px 在 xxhdpi 下是 300dp，面板至少要抬起 250dp。
        assertTrue("before=$before after=$after", before - after > 250.dp)
    }

    @Test fun chrome() = rule.shoot("pr1c-chrome") {
        EuPage {
            Column(Modifier.fillMaxSize()) {
                EuTopBar("凭据库", sub = "30 条，14:01 已同步", actions = {
                    EuIconButton(EuIcons.Refresh, "同步", {})
                    AccentIconButton(EuIcons.Plus, "添加一条凭据", {})
                })
                Spacer(Modifier.height(12.dp))
                EuAppBar("凭据库", {}, actions = { EuIconButton(EuIcons.More, "更多", {}) })
                Column(Modifier.padding(EuDimens.page)) {
                    EmptyState(EuIcons.Vault, "库里还没有凭据", "添加第一条，或者从桌面导入。") {
                        EuButton("添加一条凭据", {}, style = BtnStyle.Primary)
                    }
                }
            }
            EuToast("已放行：OPENAI_API_KEY → 主力机终端", Modifier.align(Alignment.BottomCenter).padding(bottom = EuDimens.tabBar + EuDimens.tabBarBottom + 20.dp))
            EuPillTabBar(EuTab.Vault, 2, {}, Modifier.align(Alignment.BottomCenter))
        }
    }

    @Test fun sheet() = rule.shoot("pr1c-sheet") {
        EuPage {
            Box(Modifier.fillMaxSize().padding(EuDimens.page)) {
                Text("凭据库", style = Eu.t.title, color = Eu.c.fg)
            }
            EuSheetHost({}) {
                SheetTitle("删除“OpenAI 接口密钥”？", "删除后撤销不了，只能靠密文备份加恢复码找回。")
                MenuItem(EuIcons.Pencil, "编辑名称、密码、用途和备注", {})
                MenuItem(EuIcons.Sort, "改排序首字母", {}, sub = "现在排在 Z 组，按读音自动排")
                MenuItem(EuIcons.Trash, "删除这条凭据", {}, danger = true)
                Column(Modifier.fillMaxWidth().padding(top = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    EuButton("删除这条凭据", {}, style = BtnStyle.Danger, wide = true)
                    EuButton("取消", {}, wide = true)
                }
            }
        }
    }
}

