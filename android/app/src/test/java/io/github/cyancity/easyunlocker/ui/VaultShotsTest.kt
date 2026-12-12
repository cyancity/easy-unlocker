package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performTouchInput
import io.github.cyancity.easyunlocker.data.BundleRequestItem
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.VaultItem
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.data.IcuRomanizer
import io.github.cyancity.easyunlocker.data.PendingRequest
import java.time.LocalDate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 凭据库列表的截图：默认、按住索引条、矮屏、空库、加载、同步失败，和设计稿 shots/list-*.png 对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class VaultShotsTest {
    /** 和设计稿一样带上底部标签栏。 */
    @Composable
    private fun WithTabs(pending: Int = 0, content: @Composable () -> Unit) {
        Box(Modifier.fillMaxSize()) {
            content()
            EuPillTabBar(EuTab.Vault, pending, {}, Modifier.align(Alignment.BottomCenter))
        }
    }

    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    @Test fun listDefault() = rule.shoot("pr2-list-default") {
        val pending = listOf(PendingRequest(request_id = "r1", item = "OPENAI_API_KEY", requester = "主力机终端"))
        WithTabs(pending = 1) { VaultPane(ShotData.vaultState(pending = pending), rememberLazyListState(), {}, {}, {}, {}, romanizer = IcuRomanizer) }
    }

    @Test fun listIndexPressed() = rule.shoot("pr2-list-index-pressed") {
        WithTabs { VaultPane(ShotData.vaultState(), rememberLazyListState(), {}, {}, {}, {}, indexPreview = 'M') }
    }

    @Test fun listShortScreen() = rule.shoot(
        "pr2-list-short",
        listOf(ShotVariant(360, 640, false), ShotVariant(360, 640, true)),
    ) {
        WithTabs { VaultPane(ShotData.vaultState(), rememberLazyListState(), {}, {}, {}, {}, indexPreview = 'C') }
    }

    @Test fun listEmpty() = rule.shoot("pr2-list-empty", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        WithTabs { VaultPane(ShotData.vaultState(items = emptyList()), rememberLazyListState(), {}, {}, {}, {}) }
    }

    @Test fun listLoading() = rule.shoot("pr2-list-loading", listOf(ShotVariant(412, 915, false))) {
        WithTabs { VaultPane(ShotData.vaultState(items = emptyList()).copy(loading = true), rememberLazyListState(), {}, {}, {}, {}) }
    }

    @Test fun listSyncFailed() = rule.shoot("pr2-list-error", listOf(ShotVariant(412, 915, false), ShotVariant(360, 800, true))) {
        WithTabs {
            VaultPane(
                ShotData.vaultState().copy(vaultSyncFailed = true, vaultSync = "同步失败，已保留本地库：连不上网关"),
                rememberLazyListState(),
                {}, {}, {}, {},
                showBiometricBanner = true,
            )
        }
    }

    /** 审查 P2-6.1：有提示条时滚到组头吸顶，组头上面没有透明缝。对照 pr2-list-error。 */
    @Test fun listNoticeScrolled() = rule.shoot("pr2-list-notice-scrolled", listOf(ShotVariant(412, 915, false), ShotVariant(360, 800, true))) {
        WithTabs {
            VaultPane(
                ShotData.vaultState().copy(vaultSyncFailed = true, vaultSync = "同步失败，已保留本地库：连不上网关"),
                rememberLazyListState(initialFirstVisibleItemIndex = 3),
                {}, {}, {}, {},
            )
        }
    }

    /** 审查 P1-5 / P2-R2-1：拖动中后台刷新换了索引，手势不断；松手后气泡要按真实时间及时收起。 */
    @Test fun indexBubbleClearsAfterRefreshAndRelease() {
        var state by mutableStateOf(ShotData.vaultState())
        rule.setContent { UnlockerTheme(darkTheme = false) { VaultPane(state, rememberLazyListState(), {}, {}, {}, {}) } }
        val bar = rule.onNodeWithContentDescription("按字母跳转")
        bar.performTouchInput { down(Offset(center.x, 4f)); moveBy(Offset(0f, 60f)) }
        rule.onNodeWithTag(INDEX_BUBBLE_TAG).assertExists()
        // 拖着的时候：同步删掉一条、来了一条待批准，索引条的条数变了。
        state = state.copy(items = state.items.drop(1), pending = listOf(PendingRequest(request_id = "r1", item = "github")))
        rule.waitForIdle()
        bar.performTouchInput { moveBy(Offset(0f, 40f)) }
        rule.onNodeWithTag(INDEX_BUBBLE_TAG).assertExists()
        val releasedAt = System.nanoTime()
        bar.performTouchInput { up() }
        waitBubbleGoneAndAssertTimely(releasedAt, "松手")
    }

    /** 审查 P1-5 / P2-R2-1：取消路径独立成用例，不被前一次松手后的状态影响。 */
    @Test fun indexBubbleClearsAfterCancel() {
        rule.setContent { UnlockerTheme(darkTheme = false) { VaultPane(ShotData.vaultState(), rememberLazyListState(), {}, {}, {}, {}) } }
        val bar = rule.onNodeWithContentDescription("按字母跳转")
        bar.performTouchInput { down(Offset(center.x, 4f)); moveBy(Offset(0f, 80f)) }
        rule.onNodeWithTag(INDEX_BUBBLE_TAG).assertExists()
        val cancelledAt = System.nanoTime()
        bar.performTouchInput { cancel() }
        waitBubbleGoneAndAssertTimely(cancelledAt, "取消")
    }

    /** 松手后气泡停 400ms 再淡出；这段 delay 走真实时间，不跟测试时钟走，所以用 5 秒轮询防死等并记录真实耗时。 */
    private fun waitBubbleGoneAndAssertTimely(startedAt: Long, action: String) {
        rule.waitUntil(5_000) { rule.onAllNodesWithTag(INDEX_BUBBLE_TAG).fetchSemanticsNodes().isEmpty() }
        val elapsedMs = (System.nanoTime() - startedAt) / 1_000_000
        rule.onNodeWithTag(INDEX_BUBBLE_TAG).assertDoesNotExist()
        assertTrue("$action 后气泡用了 ${elapsedMs}ms 才消失，超过 1500ms", elapsedMs <= 1_500)
    }

    /** 审查 P1-6：600 条的库，同步回来只改了一条，只重建那一条；批量请求里的条目也挂「在等批准」。 */
    @Test fun rowCacheRebuildsOnlyChangedItems() {
        val items = (1..600).map { VaultItem(id = "i$it", name = "ITEM_$it", secret = "s", extra = ItemMeta.withPurpose(emptyMap(), "第 $it 条")) }
        val cache = VaultRowCache(IcuRomanizer)
        val first = cache.build(items)
        assertEquals(600, cache.lastBuilt)
        val changed = items.toMutableList().also { it[10] = it[10].copy(name = "阿里云", updatedAt = 5) }
        val second = cache.build(changed)
        assertEquals(1, cache.lastBuilt)
        assertTrue(first[0] === second[0])
        assertEquals('A', second[10].letter)
        cache.build(changed)
        assertEquals(0, cache.lastBuilt)

        val names = pendingItemNames(listOf(PendingRequest(request_id = "b", items = listOf(BundleRequestItem("X", "item_7")))))
        assertTrue(isRequested(items[6], ItemMeta.of(items[6]), names))
        assertFalse(isRequested(items[7], ItemMeta.of(items[7]), names))
        val withVar = items[8].copy(extra = mapOf("var_name" to "\"PANEL_KEY\""))
        assertTrue(isRequested(withVar, ItemMeta.of(withVar), pendingItemNames(listOf(PendingRequest(item = "panel_key")))))
    }

    /** 审查 P2-6.2：列表的有效期标签和详情页同一套说法。 */
    @Test fun expiryChipWording() {
        assertEquals(null, expiryChip(null))
        assertEquals(null, expiryChip(31))
        assertEquals("23 天过期" to Tone.Warn, expiryChip(23))
        assertEquals("今天过期" to Tone.Warn, expiryChip(0))
        assertEquals("已过期" to Tone.Danger, expiryChip(-2))
    }

    /** 审查 P2-R2-2：行缓存只缓存解析出的日期；隔天重组时用渲染日期现算，不用建行那天的天数。 */
    @Test fun rowExpiryDaysUseRenderDateNotCachedDays() {
        val buildDay = LocalDate.of(2026, 3, 10)
        val expires = buildDay.plusDays(1)
        val item = VaultItem(id = "expiry", name = "EXPIRY", secret = "s", extra = mapOf("expires_at" to "\"$expires\""))
        val row = VaultRow(item, ItemMeta.of(item), item.name, "E")

        assertEquals(1L, row.daysToExpiry(buildDay))
        assertEquals(0L, row.daysToExpiry(buildDay.plusDays(1)))
        assertEquals(-1L, row.daysToExpiry(buildDay.plusDays(2)))
    }
}
