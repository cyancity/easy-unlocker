package io.github.cyancity.easyunlocker.ui

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** 旧恢复码横幅：核对期间显示「正在核对…」并禁用点击，核对结束后恢复可点。 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class LegacyRecoveryBannerTest {
    @get:Rule
    val compose = createComposeRule()

    @Test
    fun checkingBannerShowsBusyLabelAndSwallowsClicks() {
        var clicks = 0
        compose.setContent {
            UnlockerTheme {
                LegacyRecoveryNoticeBanner(
                    paths = listOf("/data/old/recovery.txt"),
                    failedPaths = emptyList(),
                    checking = true,
                    onManage = { clicks++ },
                )
            }
        }
        compose.onNodeWithText("正在核对…").assertExists()
        compose.onNodeWithText("正在核对旧恢复码是否属于当前的库，请稍候…").assertExists()
        compose.onNodeWithText("正在核对…").performClick()
        compose.waitForIdle()
        assertFalse("核对中不应触发重复点击", clicks > 0)
    }

    @Test
    fun idleBannerShowsManageButtonAndIsClickable() {
        var clicks = 0
        compose.setContent {
            UnlockerTheme {
                LegacyRecoveryNoticeBanner(
                    paths = listOf("/data/old/recovery.txt"),
                    failedPaths = emptyList(),
                    checking = false,
                    onManage = { clicks++ },
                )
            }
        }
        compose.onNodeWithText("查看 / 导出并清理").assertExists().performClick()
        compose.waitForIdle()
        assertTrue("非核对状态应能点击打开", clicks > 0)
    }
}
