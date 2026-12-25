package io.github.cyancity.easyunlocker.ui

import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithText
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * 验证 PasswordSheet 清晰展示验证入口、忘了旧密码的「导出密文备份→导入并填恢复码」说明，以及弹层内常驻错误提示。
 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [35])
class PasswordSheetTest {
    private companion object {
        const val FORGOT_PASSWORD_HINT = "忘了旧密码：先导出密文备份，再导入它并填恢复码，即可重设。"
    }

    @get:Rule
    val compose = createComposeRule()

    @Test
    fun existingPasswordWithoutBiometricShowsOldPasswordRecoverySwitchAndInlineError() {
        compose.setContent {
            UnlockerTheme {
                PasswordSheet(
                    hasPassword = true,
                    canBiometric = false,
                    canDeviceCredential = false,
                    error = "旧密码不对，请再试一次",
                    busy = false,
                    onTyping = {},
                    onChangeWithOldPassword = { _, _, _ -> },
                    onClearWithOldPassword = {},
                    onChangeWithBiometric = { _, _ -> },
                    onClearWithBiometric = {},
                    onSetFirstWithDeviceCredential = { _, _ -> },
                    onChangeWithRecoveryCode = { _, _, _ -> },
                    onCancel = {},
                )
            }
        }
        compose.onNodeWithText("更换或清除解锁密码").assertExists()
        compose.onNodeWithText("当前旧密码").assertExists()
        // 已有密码且没可用强指纹：只认旧密码，不提供「恢复码」或「指纹」绕过入口。
        compose.onNodeWithText("恢复码").assertDoesNotExist()
        compose.onNodeWithText("指纹").assertDoesNotExist()
        compose.onNodeWithText("旧密码不对，请再试一次").assertExists()
        // 已有密码时恢复码不能直接换/清；忘了旧密码走「导出密文备份→导入并填恢复码」重设。
        compose.onNodeWithText(FORGOT_PASSWORD_HINT, substring = true).assertExists()
    }

    @Test
    fun existingPasswordWithBiometricOffersOldPasswordAndBiometricModes() {
        compose.setContent {
            UnlockerTheme {
                PasswordSheet(
                    hasPassword = true,
                    canBiometric = true,
                    canDeviceCredential = false,
                    error = "",
                    busy = false,
                    onTyping = {},
                    onChangeWithOldPassword = { _, _, _ -> },
                    onClearWithOldPassword = {},
                    onChangeWithBiometric = { _, _ -> },
                    onClearWithBiometric = {},
                    onSetFirstWithDeviceCredential = { _, _ -> },
                    onChangeWithRecoveryCode = { _, _, _ -> },
                    onCancel = {},
                )
            }
        }
        compose.onNodeWithText("旧密码").assertExists()
        compose.onNodeWithText("指纹").assertExists()
        // 已有密码时恢复码不能绕过旧密码。
        compose.onNodeWithText("恢复码").assertDoesNotExist()
        compose.onNodeWithText(FORGOT_PASSWORD_HINT, substring = true).assertExists()
    }

    @Test
    fun firstTimeSetupWithoutBiometricOrLockscreenRequiresRecoveryCode() {
        compose.setContent {
            UnlockerTheme {
                PasswordSheet(
                    hasPassword = false,
                    canBiometric = false,
                    canDeviceCredential = false,
                    error = "",
                    busy = false,
                    onTyping = {},
                    onChangeWithOldPassword = { _, _, _ -> },
                    onClearWithOldPassword = {},
                    onChangeWithBiometric = { _, _ -> },
                    onClearWithBiometric = {},
                    onSetFirstWithDeviceCredential = { _, _ -> },
                    onChangeWithRecoveryCode = { _, _, _ -> },
                    onCancel = {},
                )
            }
        }
        compose.onNodeWithText("设置解锁密码").assertExists()
        compose.onNodeWithText("保险库恢复码").assertExists()
        compose.onNodeWithText("恢复码验证并设置密码").assertExists()
    }
}
