package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.VaultItem
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 复核必改的回归：私钥不上屏（M01）、没回执不显示写入时间（M10）、禁用按钮不可点（M07）、指纹锁定提示（M08）。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class ReviewFixesTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun q(s: String) = JSONObject.quote(s)

    private val caItem: VaultItem = ShotData.item(
        "k1",
        "my-ssh-ca",
        "key",
        title = "SSH 证书签发 CA",
        extra = mapOf("key_type" to q("ed25519"), "key_path" to q("~/.ssh/easy_ca")),
        note = OpenSshKey.generate().toPem(),
    ).copy(secret = "")

    @Test
    fun m01PrivateKeyNeverOnScreen() {
        val state = ShotData.vaultState(items = listOf(caItem)).copy(screen = Screen.Item, openItemId = caItem.id)
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                ItemScreen(
                    state = state,
                    item = caItem,
                    secureScreen = true,
                    onBack = {}, onMenu = {}, onCopy = {}, onGoPending = {}, onGoLeases = {},
                    purposeSlot = { PurposeSection(it) {} },
                )
            }
        }
        rule.waitForIdle()
        // 私钥本体（PEM 头、密钥行）一个都不能进组合。
        rule.onAllNodesWithText("PRIVATE KEY", substring = true).assertCountEquals(0)
        // 私钥体（PEM 里的 base64 行）也不能被当公钥带出来。
        val keyBody = caItem.note.lines().first { it.isNotBlank() && !it.startsWith("-----") }
        rule.onAllNodesWithText(keyBody, substring = true).assertCountEquals(0)
        // 也不许被当成「备注」整段露出。
        rule.onAllNodesWithText("备注").assertCountEquals(0)
        rule.onNodeWithText("私钥不在屏幕上显示").assertExists()
        rule.onNodeWithText("复制私钥").assertExists()
    }

    @Test
    fun m10UnconfirmedDiskWriteShowsNoWriteTime() {
        val at = "2026-12-12T07:40:00Z"
        val event = DiskWriteEvent(
            id = "dw1",
            requestId = "r1",
            deviceId = "d1",
            deviceName = "build-runner-02",
            item = "OPENAI_API_KEY",
            path = "/srv/app/.env",
            envKey = "OPENAI_API_KEY",
            status = "unconfirmed",
            approvedAt = at,
            writtenAt = "",
            createdAt = at,
        )
        val state = UiState(screen = Screen.DiskWriteDetail, openDiskWriteEvent = event, openDiskWriteEventId = event.id)
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                DiskWriteDetailPane(state, onBack = {}, onRevokeDeviceLeases = {}, onRevokeItemLeases = {}, onOpenLeases = {}, onOpenList = {})
            }
        }
        rule.waitForIdle()
        rule.onNodeWithText("写入时间").assertExists()
        rule.onAllNodesWithText("没收到").assertCountEquals(1)
        // 批准时间照常显示一次；写入时间不能再拿它兜底，所以整页只有这一处。
        assertEquals(1, rule.onAllNodesWithText(formatAuditTimestamp(at)).fetchSemanticsNodes().size)
    }

    @Test
    fun m07DisabledButtonCannotBeClicked() {
        var clicks = 0
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                EuButton("下一步：按指纹建库", { clicks++ }, style = BtnStyle.Primary, enabled = false)
            }
        }
        rule.onNodeWithText("下一步：按指纹建库").assertIsNotEnabled()
        rule.onNodeWithText("下一步：按指纹建库").performClick()
        assertEquals(0, clicks)
    }

    @Test
    fun m08FingerprintLockoutShowsNoticeAndPasswordForm() {
        val state = UiState(
            screen = Screen.Unlock,
            canFingerprint = true,
            hasPassword = true,
            fingerprintLockedOut = true,
        )
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                UnlockPane(state, skipVisual = false, onFingerprint = {}, onUnlock = {}, onUnlockPassword = {})
            }
        }
        rule.waitForIdle()
        rule.onNodeWithText("指纹试了太多次").assertExists()
        rule.onNodeWithText("系统暂时锁住了指纹。改用锁屏密码或解锁密码。").assertExists()
        // 提示说的密码入口要当场展开，不能再让用户找。
        rule.onNodeWithText("解锁密码").assertExists()
    }
}
