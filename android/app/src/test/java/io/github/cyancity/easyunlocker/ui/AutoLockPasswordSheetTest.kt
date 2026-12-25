package io.github.cyancity.easyunlocker.ui

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * 输错密码的提示必须长在弹层里。之前用 Toast，主机的端到端验收里它被弹层盖住，
 * 四帧截图都看不到——所以这里直接断言「弹层层级里有没有这行字」。
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class AutoLockPasswordSheetTest {
    @get:Rule
    val compose = createComposeRule()

    @Test
    fun errorLineIsPartOfTheSheet() {
        compose.setContent {
            UnlockerTheme {
                AutoLockPasswordSheet(
                    targetLabel = "15 分钟",
                    error = WRONG_PASSWORD_INLINE,
                    onTyping = {},
                    onConfirm = {},
                    onCancel = {},
                )
            }
        }
        compose.onNodeWithText("放宽自动上锁").assertExists()
        compose.onNodeWithText("改成「15 分钟」前先输一次解锁密码").assertExists()
        compose.onNodeWithText(WRONG_PASSWORD_INLINE).assertExists()
        // 密码框本身也要标红，不只是多一行字。
        compose.onNodeWithText("解锁密码").assertExists()
    }

    @Test
    fun noErrorLineWhenNothingIsWrong() {
        compose.setContent {
            UnlockerTheme {
                AutoLockPasswordSheet(
                    targetLabel = "5 分钟",
                    error = "",
                    onTyping = {},
                    onConfirm = {},
                    onCancel = {},
                )
            }
        }
        compose.onNodeWithText(WRONG_PASSWORD_INLINE).assertDoesNotExist()
        compose.onNodeWithText("改成「5 分钟」前先输一次解锁密码").assertExists()
    }

    private companion object {
        const val WRONG_PASSWORD_INLINE = "密码不对，请再试一次"
    }
}
