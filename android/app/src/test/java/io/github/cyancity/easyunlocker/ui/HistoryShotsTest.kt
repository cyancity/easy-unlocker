package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.HistoryEntry
import io.github.cyancity.easyunlocker.data.ImportOption
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 批准记录、记录详情、Bitwarden 导入（7.6 末尾的子页写法）。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class HistoryShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val at = 1_797_000_000_000L

    private val entries = listOf(
        HistoryEntry("r1", at, "OPENAI_API_KEY", "主力机", "起草回信", "", "approved", via = "biometric", field = "密码", tookMs = 6_000, commandLine = "easyGet OPENAI_API_KEY --purpose 起草回信"),
        HistoryEntry("r2", at - 3_600_000, "github", "build-runner-02", "", "", "denied", tookMs = 12_000),
        HistoryEntry("r3", at - 86_400_000, "REDIS_URL", "", "", "", "expired", tookMs = 120_000),
        HistoryEntry("r4", at - 90_000_000, "STRIPE_KEY", "主力机", "", "", "approved", via = "device_credential", field = "备注", tookMs = 3_000),
    )

    @Test fun viaLabelsArePlain() {
        assertEquals("锁屏密码", viaText("device_credential"))
        assertEquals("指纹", viaText("biometric"))
        assertEquals("解锁密码", viaText("password"))
        assertEquals("--", viaText(""))
    }

    @Test fun importSearchMatchesNameAndUser() {
        val o = ImportOption(1, "GitHub", "cyan@example.com")
        assertTrue(importMatches(o, "git"))
        assertTrue(importMatches(o, "EXAMPLE"))
        assertTrue(importMatches(o, " "))
        assertFalse(importMatches(o, "stripe"))
    }

    @Test fun historyDefault() = rule.shoot("pr5-history-default") { HistoryPane(entries, {}, {}) }

    @Test fun historyEmpty() = rule.shoot("pr5-history-empty", listOf(ShotVariant(360, 800, false))) { HistoryPane(emptyList(), {}, {}) }

    @Test fun historyDetail() = rule.shoot("pr5-history-detail", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        HistoryDetailPane(entries[0]) {}
    }

    @Test fun historyDetailExpired() = rule.shoot("pr5-history-detail-expired", listOf(ShotVariant(360, 800, false))) {
        HistoryDetailPane(entries[2]) {}
    }

    private fun importState(n: Int, selected: Set<Int>): UiState = ShotData.vaultState().copy(
        screen = Screen.Import,
        importOptions = (1..n).map { ImportOption(it, if (it == 2) "一个名字特别长的 Bitwarden 登录条目，用来看省略号" else "Login $it", if (it % 3 == 0) "" else "user$it@example.com") },
        importSelected = selected,
        importNotice = "跳过了 3 条同名条目和 2 条附件。",
    )

    @Test fun importDefault() = rule.shoot("pr5-import", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        ImportPane(importState(14, setOf(1, 2, 5)), {}, {}, {}, {})
    }

    @Test fun importEmpty() = rule.shoot("pr5-import-empty", listOf(ShotVariant(360, 800, false))) {
        ImportPane(importState(0, emptySet()).copy(importNotice = ""), {}, {}, {}, {})
    }

    /** 审查 P2-6.3：1000 条的导出只组合看得见的几行，勾选照常。 */
    @Test fun importLargeExportIsLazy() {
        val toggled = mutableListOf<Int>()
        rule.setContent { UnlockerTheme(darkTheme = false) { ImportPane(importState(1000, emptySet()), { toggled += it }, {}, {}, {}) } }
        val composed = rule.onAllNodes(hasText("Login ", substring = true)).fetchSemanticsNodes().size
        assertTrue("composed=$composed", composed in 1..40)
        rule.onNodeWithText("Login 1").performClick()
        assertEquals(listOf(1), toggled)
    }

    @Test fun importLargeShot() = rule.shoot("pr5-import-large", listOf(ShotVariant(360, 800, true))) {
        ImportPane(importState(1000, setOf(1, 3)), {}, {}, {}, {})
    }
}
