package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import android.view.ViewGroup
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.getUnclippedBoundsInRoot
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.height
import androidx.core.graphics.Insets
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import io.github.cyancity.easyunlocker.data.BundleRequestItem
import io.github.cyancity.easyunlocker.data.ItemMeta
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.VaultItem
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.LocalDate

/** 条目详情的截图：默认、最难（长名、长变量名、快过期、有人在等、同步失败）、已删、SSH CA，和 shots/detail-*.png 对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class DetailShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun q(s: String) = JSONObject.quote(s)

    private val openai: VaultItem = ShotData.items.first { it.id == "e16" }.let { base ->
        base.copy(
            extra = base.extra + mapOf(
                "vendor" to q("OpenAI"),
                "purpose" to q("Sellerpen 起草回信、yolo-panel 的助手调用 GPT 时用。三台机器的 .env 里都有，值相同，已合成一条。"),
                "purpose_short" to q("Sellerpen 起草回信、面板助手调 GPT"),
                "purpose_source" to q("auto"),
                "usages" to """[{"project":"sellerpen","path":"server/draft.ts","line":18,"machine":"主力机"},{"project":"yolo-panel","path":"apps/server/src/ai/assist.ts","line":42,"machine":"主力机"}]""",
                "last_used_note" to q("今天 14:02 主力机取用，你在这台手机上批准了"),
            ),
        )
    }

    private fun state(item: VaultItem?, extra: (UiState) -> UiState = { it }): UiState = extra(
        ShotData.vaultState(items = listOfNotNull(item)).copy(screen = Screen.Item, openItemId = item?.id),
    )

    @Composable
    private fun Screen(s: UiState) {
        ItemScreen(
            state = s,
            item = s.items.firstOrNull { it.id == s.openItemId },
            secureScreen = true,
            onBack = {}, onMenu = {}, onCopy = {}, onGoPending = {}, onGoLeases = {},
            purposeSlot = { meta -> PurposeSection(meta) {} },
        )
    }

    @Test fun detailDefault() = rule.shoot("pr3-detail-default") {
        Screen(state(openai) { it.copy(leases = listOf(ActiveLease("l1", "d1", "主力机", "OPENAI_API_KEY", vaultItemId = "e16"), ActiveLease("l2", "d2", "小号机", "OPENAI_KEY", vaultItemId = "e16"))) })
    }

    @Test fun detailWorst() = rule.shoot("pr3-detail-worst", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        val soon = LocalDate.now().plusDays(2).toString()
        val worst = ShotData.item(
            "w1",
            "BRIDGE_SECRET",
            "token",
            title = "小号机上的微信桥接给面板推送消息时用来算签名的那把长期有效推送密钥（旧版，迁移完就删）",
            varName = "SELLERPEN_PRODUCTION_READ_REPLICA_DATABASE_URL_FOR_ANALYTICS_AND_EXPORTS",
            expires = soon,
            aliases = listOf("BRIDGE_SECRET_OLD", "WECHAT_BRIDGE_WEBHOOK_SECRET", "PANEL_PUSH_SIGNING_KEY"),
            extra = mapOf(
                "scope" to q("给面板推送消息时签名，只在小号机和主力机之间用，换了新桥接后作废"),
                "purpose" to q("小号机的微信桥接给 yolo-panel 推送消息时，用它算签名，面板用同一把校验。迁移到新版桥接以后这一条就没用了，记得删掉。"),
                "purpose_source" to q("user"),
            ),
            note = "第一行说明\n第二行说明\n第三行说明",
        )
        Screen(
            state(worst) {
                it.copy(
                    vaultSyncFailed = true,
                    pending = listOf(PendingRequest(request_id = "r1", item = "BRIDGE_SECRET_OLD", requester = "小号机", purpose = "小号微信桥接要用它签推送，请求里写的用途很长很长，需要你仔细核对目标机器和交付方式以后再批准。")),
                )
            },
        )
    }

    /** 字段少的账号密码：一屏能看到「怎么取用」、租约入口和底部上锁说明。 */
    @Test fun detailLoginBottom() = rule.shoot("pr3-detail-login", listOf(ShotVariant(412, 915, false), ShotVariant(360, 800, true))) {
        val login = ShotData.item(
            "e10",
            "github",
            "login",
            title = "GitHub",
            extra = mapOf(
                "username" to q("yolo-dev"),
                "site" to q("github.com"),
                "last_used_note" to q("昨天 22:10 主力机取用"),
            ),
        )
        Screen(state(login) { it.copy(leases = listOf(ActiveLease("l1", "d1", "主力机", "github", vaultItemId = "e10"))) })
    }

    @Test fun detailDeleted() = rule.shoot("pr3-detail-empty", listOf(ShotVariant(360, 800, false))) {
        Screen(state(null))
    }

    @Test fun detailSshCa() = rule.shoot("pr3-detail-ca", listOf(ShotVariant(412, 915, false), ShotVariant(360, 800, true))) {
        val key = ShotData.item(
            "k1",
            "my-ssh-ca",
            "key",
            title = "SSH 证书签发 CA",
            extra = mapOf("key_type" to q("ed25519"), "key_path" to q("~/.ssh/easy_ca")),
            note = OpenSshKey.generate().toPem(),
        ).copy(secret = "")
        Screen(state(key) { it.copy(autoLock = io.github.cyancity.easyunlocker.data.AutoLockTimeout.IMMEDIATE) })
    }

    /** 审查 P2-2：点了保存但指纹取消（用途没变），输入框和草稿都还在；真写进去了才收起。 */
    @Test fun purposeDraftSurvivesCancelledSave() {
        var item by mutableStateOf(openai)
        val saves = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { PurposeSection(ItemMeta.of(item)) { saves += it } } }
        rule.onNodeWithText("改用途").performClick()
        rule.onNode(hasSetTextAction()).performTextReplacement("只给面板助手用")
        rule.onNodeWithText("保存用途").performClick()
        assertEquals(listOf("只给面板助手用"), saves)
        rule.waitForIdle()
        rule.onNode(hasSetTextAction()).assertExists()
        rule.onNodeWithText("只给面板助手用").assertExists()
        // 指纹通过、写进库：条目的用途变了，输入框收起。
        item = item.copy(extra = ItemMeta.withPurpose(item.extra, "只给面板助手用"))
        rule.waitForIdle()
        rule.onNode(hasSetTextAction()).assertDoesNotExist()
        rule.onNodeWithText("改用途").assertExists()
    }

    /** 审查 P2-1：批量请求里点到这条，或者按变量名点到，详情页也挂「正在等这条」。 */
    @Test fun bundleAndVarNameRequestsShowWaitingBanner() {
        var s by mutableStateOf(state(openai) { it.copy(pending = listOf(PendingRequest(request_id = "b1", requester = "主力机", items = listOf(BundleRequestItem("OPENAI_API_KEY", openai.name))))) })
        rule.setContent { UnlockerTheme(darkTheme = false) { Screen(s) } }
        rule.onNodeWithText("主力机正在等这条").assertExists()
        val withVar = openai.copy(extra = openai.extra + ("var_name" to q("OPENAI_PROD_KEY")))
        s = state(withVar) { it.copy(pending = listOf(PendingRequest(request_id = "r2", requester = "小号机", item = "openai_prod_key"))) }
        rule.waitForIdle()
        rule.onNodeWithText("小号机正在等这条").assertExists()
    }

    /** 审查 P1-3：软键盘弹起时，详情页滚动区缩到键盘上面，滚到底的最后一行不被挡。 */
    @Test fun detailScrollsAboveKeyboard() {
        rule.runOnUiThread { WindowCompat.setDecorFitsSystemWindows(rule.activity.window, false) }
        rule.setContent { UnlockerTheme(darkTheme = false) { Screen(state(openai)) } }
        val footer = lockFooterText(state(openai).autoLock, true)
        rule.runOnUiThread {
            val root = rule.activity.findViewById<ViewGroup>(android.R.id.content).getChildAt(0)
            val insets = WindowInsetsCompat.Builder()
                .setInsets(WindowInsetsCompat.Type.ime(), Insets.of(0, 0, 0, 900))
                .setVisible(WindowInsetsCompat.Type.ime(), true)
                .build()
            ViewCompat.dispatchApplyWindowInsets(root, insets)
        }
        rule.waitForIdle()
        rule.onNodeWithText(footer).performScrollTo()
        val rootH = rule.onRoot().getUnclippedBoundsInRoot().height
        val bottom = rule.onNodeWithText(footer).getUnclippedBoundsInRoot().bottom
        // 900px 在 xxhdpi 下是 300dp。
        assertTrue("bottom=$bottom rootH=$rootH", bottom <= rootH - 300.dp)
    }
}
