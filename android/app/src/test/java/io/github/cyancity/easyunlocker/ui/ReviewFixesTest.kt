package io.github.cyancity.easyunlocker.ui

import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasAnyDescendant
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.CredCategory
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.VaultItem
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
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

    /** M07 的视觉部分：禁用按钮整颗变淡。只测语义抓不住「底还是满色、只有字变淡」那种回归。 */
    @Test
    fun m07DisabledButtonLooksFaded() {
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                Box(Modifier.fillMaxSize().background(Color.White)) {
                    Column(Modifier.padding(16.dp)) {
                        EuButton("可用按钮", {}, style = BtnStyle.Primary)
                        Spacer(Modifier.height(16.dp))
                        EuButton("禁用按钮", {}, style = BtnStyle.Primary, enabled = false)
                    }
                }
            }
        }
        rule.waitForIdle()
        val on = rule.onNode(hasAnyDescendant(hasText("可用按钮")) and hasClickAction(), useUnmergedTree = true).getUnclippedBoundsInRoot()
        val off = rule.onNode(hasAnyDescendant(hasText("禁用按钮")) and hasClickAction(), useUnmergedTree = true).getUnclippedBoundsInRoot()
        val bmp = capture()
        val onColor = sampleBackground(bmp, on.left.value, (on.top.value + on.bottom.value) / 2f)
        val offColor = sampleBackground(bmp, off.left.value, (off.top.value + off.bottom.value) / 2f)
        // 改前：禁用只把字变半透明，底还是同一个主色，两个取样点一样；改后整个底和字一起变淡。
        assertNotEquals(onColor, offColor)
        assertTrue("禁用按钮的底应该明显更淡", luminance(offColor) > luminance(onColor) + 25.0)
    }

    private fun capture(): Bitmap {
        val view = rule.activity.window.decorView
        val bmp = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
        rule.runOnUiThread { view.draw(Canvas(bmp)) }
        return bmp
    }

    /** 取按钮左侧内边距里的底色，避开文字和图标。 */
    private fun sampleBackground(bmp: Bitmap, leftDp: Float, centerYDp: Float): Int {
        val d = rule.activity.resources.displayMetrics.density
        val x = ((leftDp + 8f) * d).toInt().coerceIn(0, bmp.width - 1)
        val y = (centerYDp * d).toInt().coerceIn(0, bmp.height - 1)
        return bmp.getPixel(x, y)
    }

    private fun luminance(argb: Int): Double {
        val r = (argb shr 16) and 0xff
        val g = (argb shr 8) and 0xff
        val b = argb and 0xff
        return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }

    private fun totpItem(id: String, name: String, secret: String, cat: String? = "totp"): VaultItem {
        val extra = buildMap {
            if (cat != null) put("category", q(cat))
            put("username", q("yolo-dev"))
            put("site", q("example.com"))
        }
        return VaultItem(id = id, name = name, aliases = emptyList(), secret = secret, note = "", extra = extra)
    }

    private fun showItem(item: VaultItem) {
        val state = ShotData.vaultState(items = listOf(item)).copy(screen = Screen.Item, openItemId = item.id)
        rule.setContent {
            UnlockerTheme(darkTheme = false) {
                ItemScreen(state, item, true, {}, {}, {}, {}, {}) { PurposeSection(it) {} }
            }
        }
        rule.waitForIdle()
    }

    /** 合法种子：既要有当前验证码，也要保留种子本身（按住显示 + 复制），不能只剩一个算出来的码。 */
    @Test
    fun totpValidSeedShowsCodeAndKeepsSeedRow() {
        showItem(totpItem("t1", "GitHub 两步验证", "JBSWY3DPEHPK3PXP"))
        rule.onNodeWithText("验证码").assertExists()
        rule.onAllNodesWithText("还剩", substring = true).assertCountEquals(1)
        rule.onNodeWithText("种子").assertExists()
        rule.onNodeWithContentDescription("按住显示种子").assertExists()
        rule.onNodeWithText("复制种子").assertExists()
        // 种子本身默认遮住。
        rule.onAllNodesWithText("JBSWY3DPEHPK3PXP").assertCountEquals(0)
    }

    /** 解不出合法 Base32 种子：退回原来的遮罩行，绝不算一个假验证码出来。 */
    @Test
    fun totpInvalidSeedFallsBackToMaskedRow() {
        showItem(totpItem("t2", "GitHub 两步验证", "PASSWORD"))
        rule.onAllNodesWithText("还剩", substring = true).assertCountEquals(0)
        rule.onNodeWithText("验证码").assertExists()
        rule.onAllNodesWithText("PASSWORD").assertCountEquals(0)
    }

    /** 显式 totp 条目：全字母 16 位种子也能出码（真种子约 3.6% 是这样）。 */
    @Test
    fun explicitTotpAllLetterSeedShowsCode() {
        showItem(totpItem("t4a", "内部两步验证", "ABCDEFGHIJKLMNOP", cat = "totp"))
        rule.onAllNodesWithText("还剩", substring = true).assertCountEquals(1)
    }

    /** 名字被猜成两步验证的普通条目（纯字母值）同样不能出假码。 */
    @Test
    fun guessedTotpWithAlphabeticValueDoesNotShowCode() {
        val item = totpItem("t3", "PROD_RECOVERY", "abcdefghijklmnop", cat = null)
        assertEquals(CredCategory.TOTP, ItemMeta.of(item).category)
        showItem(item)
        rule.onAllNodesWithText("还剩", substring = true).assertCountEquals(0)
    }

    /** 恢复码要能按住看；用过的划线由渲染用的纯函数兜住。 */
    @Test
    fun recoveryCodesRevealAndMarkUsed() {
        val item = totpItem("t4", "GitHub 两步验证", "JBSWY3DPEHPK3PXP").copy(
            extra = mapOf(
                "category" to q("totp"),
                "recovery_codes" to """[{"code":"RC-1111","used":true},{"code":"RC-2222","used":false}]""",
            ),
        )
        showItem(item)
        rule.onAllNodesWithText("RC-1111").assertCountEquals(0)
        rule.onNodeWithContentDescription("按住显示恢复码").performSemanticsAction(SemanticsActions.OnClick)
        rule.waitForIdle()
        rule.onNodeWithText("RC-1111").assertExists()
        rule.onNodeWithText("RC-2222").assertExists()
        rule.onNodeWithContentDescription("已用 RC-1111").assertExists()
        assertEquals(androidx.compose.ui.text.style.TextDecoration.LineThrough, recoveryCodeDecoration(used = true))
        assertEquals(null, recoveryCodeDecoration(used = false))
    }

    @Test
    fun recoveryCodesFallBackToLegacyFieldAndNewlines() {
        val extra = mapOf(
            "recovery_codes" to "[]",
            "recovery" to q("AAAA-1111\nBBBB-2222（已用）\nCCCC-3333 [used]\n"),
        )
        val codes = ItemMeta.of(VaultItem(id = "id", name = "github-2fa", secret = "JBSWY3DPEHPK3PXP", extra = extra)).recoveryCodes
        assertEquals(listOf("AAAA-1111", "BBBB-2222", "CCCC-3333"), codes.map { it.code })
        assertEquals(listOf(false, true, true), codes.map { it.used })
    }

    /** recovery_codes 格式坏掉时也要回退到 recovery，和桌面 ExtractRecoveryCodes 一致。 */
    @Test
    fun malformedRecoveryCodesFallBack() {
        val extra = mapOf(
            "recovery_codes" to "not-json",
            "recovery" to q("AAAA-1111"),
        )
        val codes = ItemMeta.of(VaultItem(id = "id", name = "github-2fa", secret = "JBSWY3DPEHPK3PXP", extra = extra)).recoveryCodes
        assertEquals(listOf("AAAA-1111"), codes.map { it.code })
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
