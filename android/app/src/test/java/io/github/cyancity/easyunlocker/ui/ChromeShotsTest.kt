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
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.data.CredCategory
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
            EuToast("已放行：OPENAI_API_KEY → 主力机终端", Modifier.align(Alignment.BottomCenter).padding(bottom = 96.dp))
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

