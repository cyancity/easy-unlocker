package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.getValue
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.VaultField
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Instant

/** 已授权租约、落盘记录和落盘详情（7.7、7.8），对照 shots/leases-*.png、diskwrites-*.png。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class LeaseShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val now = Instant.parse("2026-12-12T08:00:00Z").toEpochMilli()
    private fun inDays(d: Long, h: Long = 0) = Instant.ofEpochMilli(now).plusSeconds(d * 86_400 + h * 3_600).toString()

    private val leases = listOf(
        ActiveLease("l1", "d1", "主力机", "OPENAI_API_KEY", vaultItem = "OpenAI", vaultItemId = "e16", expiresAt = inDays(29, 5), useCount = 42),
        ActiveLease("l2", "d1", "主力机", "github", vaultItemId = "e10", field = VaultField.PASSWORD, expiresAt = inDays(6), useCount = 3),
        ActiveLease("l3", "d2", "build-runner-02", "REDIS_URL", expiresAt = inDays(0, 3), useCount = 120),
        ActiveLease("l4", "d2", "build-runner-02", "OPENAI_KEY", vaultItem = "OPENAI_API_KEY", vaultItemId = "e16", expiresAt = inDays(11), useCount = 9),
    )

    private val events = listOf(
        DiskWriteEvent(
            "w1", "r1", deviceId = "d2", deviceName = "build-runner-02", item = "STRIPE_KEY", envKey = "STRIPE_SECRET_KEY",
            path = "/srv/app/.env", status = "unconfirmed", approvedAt = "2026-12-12T07:40:00Z", createdAt = "2026-12-12T07:40:00Z",
        ),
        DiskWriteEvent(
            "w2", "r2", deviceId = "d1", deviceName = "主力机", item = "OPENAI_API_KEY", path = "~/workspace/.env",
            approvedAt = "2026-12-11T13:02:00Z", writtenAt = "2026-12-11T13:02:03Z",
        ),
        DiskWriteEvent("w3", "r3", deviceId = "d1", deviceName = "主力机", item = "github", path = "~/.netrc", writtenAt = "2026-12-10T01:15:00Z"),
    )

    private fun base(): UiState = ShotData.vaultState().copy(screen = Screen.Leases, leases = leases, diskWriteEvents = events)

    @Composable
    private fun Leases(s: UiState, onSingle: (String) -> Unit = {}, onDevice: (String) -> Unit = {}, onAll: () -> Unit = {}) =
        LeasesPane(s, {}, {}, onSingle, onDevice, onAll, nowOverride = now)

    @Test fun expiryReadsLikeTheDesign() {
        val utc = java.time.ZoneOffset.UTC
        assertEquals("今天 11:00", leaseExpiry(inDays(0, 3), now, utc))
        assertEquals("1 月 10 日", leaseExpiry(inDays(29, 5), now, utc))
        // 旧网关发 epoch 秒：退回 deviceDate 的日期写法。
        assertEquals(io.github.cyancity.easyunlocker.data.deviceDate("1764547200"), leaseExpiry("1764547200", now, utc))
    }

    @Test fun cjkJoinSpacesLatinOnly() {
        assertEquals("吊销 build-runner-02 的全部租约", cjkJoin("吊销", "build-runner-02", "的全部租约"))
        assertEquals("吊销主力机的全部租约", cjkJoin("吊销", "主力机", "的全部租约"))
        assertEquals("今天 20:10 到期", cjkJoin("今天 20:10", "到期"))
        assertEquals("1 月 9 日到期", cjkJoin("1 月 9 日", "到期"))
    }

    @Test fun leasesDefault() = rule.shoot("pr5-leases-default") { Leases(base()) }

    @Test fun leasesWorst() = rule.shoot("pr5-leases-worst", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        val many = (1..9).map {
            ActiveLease(
                "x$it", if (it % 3 == 0) "" else "d$it", if (it == 1) "一台名字特别长的构建机-shanghai-production-runner" else "",
                "VERY_LONG_ENVIRONMENT_VARIABLE_NAME_$it", expiresAt = if (it == 2) inDays(-1) else inDays(it.toLong()),
                field = if (it % 2 == 0) VaultField.NOTE else "",
            )
        }
        Leases(base().copy(leases = many))
    }

    @Test fun leasesEmpty() = rule.shoot("pr5-leases-empty", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Leases(base().copy(leases = emptyList()))
    }

    @Test fun leasesLoading() = rule.shoot("pr5-leases-loading", listOf(ShotVariant(360, 800, false))) {
        Leases(base().copy(leases = emptyList(), leasesLoading = true))
    }

    @Test fun leasesError() = rule.shoot("pr5-leases-error", listOf(ShotVariant(360, 800, true))) {
        Leases(base().copy(leases = emptyList(), leasesError = "连不上网关：cf-worker 超时"))
    }

    @Test fun revokeAllNeedsSecondTap() {
        var all = 0
        rule.setContent { UnlockerTheme(darkTheme = false) { Leases(base(), onAll = { all++ }) } }
        rule.onNodeWithText("全部吊销（4 条）").performClick()
        assertEquals(0, all)
        rule.onNodeWithText("再点一次，吊销全部 4 条").performClick()
        assertEquals(1, all)
    }

    @Test fun revokeAllDisarmsAfterThreeSeconds() {
        var all = 0
        rule.mainClock.autoAdvance = false
        rule.setContent { UnlockerTheme(darkTheme = false) { Leases(base(), onAll = { all++ }) } }
        rule.onNodeWithText("全部吊销（4 条）").performClick()
        rule.mainClock.advanceTimeBy(3_500)
        rule.waitForIdle()
        rule.onNodeWithText("全部吊销（4 条）").assertExists()
        assertEquals(0, all)
    }

    @Test fun revokeDeviceAndSingleNeedConfirm() {
        val devices = mutableListOf<String>()
        val singles = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { Leases(base(), onSingle = { singles += it }, onDevice = { devices += it }) } }
        rule.onNodeWithText("确认吊销 2 条").assertDoesNotExist()
        rule.onAllNodes(hasText("吊销整机"))[0].performClick()
        assertEquals(emptyList<String>(), devices)
        rule.onNodeWithText("确认吊销 2 条").performClick()
        assertEquals(listOf("d1"), devices)
        rule.onAllNodes(hasText("吊销"))[0].performClick()
        assertEquals(emptyList<String>(), singles)
        rule.onNodeWithText("确认").performClick()
        assertEquals(listOf("l1"), singles)
        // 关掉确认不吊销。
        rule.onAllNodes(hasText("吊销"))[0].performClick()
        rule.onNodeWithContentDescription("先不吊销").performClick()
        assertEquals(listOf("l1"), singles)
    }

    @Test fun diskWritesDefault() = rule.shoot("pr5-diskwrites-default") { DiskWritesPane(base(), {}, {}, {}) }

    @Test fun diskWritesWorst() = rule.shoot("pr5-diskwrites-worst", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        val many = (1..12).map {
            DiskWriteEvent(
                "m$it", "r$it", deviceName = if (it == 1) "一台名字特别长的构建机-shanghai-production-runner" else "",
                deviceId = if (it % 4 == 0) "" else "d$it",
                item = "VERY_LONG_CREDENTIAL_NAME_FOR_TESTING_$it", envKey = "ENV_KEY_$it",
                path = "/home/ubuntu/orca/workspaces/some/really/deep/project/directory/that/keeps/going/.env.production.local",
                status = if (it % 3 == 1) "unconfirmed" else "confirmed", createdAt = "2026-12-%02dT%02d:00:00Z".format(12 - it % 7, it),
            )
        }
        DiskWritesPane(base().copy(diskWriteEvents = many), {}, {}, {})
    }

    @Test fun diskWritesEmpty() = rule.shoot("pr5-diskwrites-empty", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        DiskWritesPane(base().copy(diskWriteEvents = emptyList()), {}, {}, {})
    }

    @Test fun diskWriteDetailUnconfirmed() = rule.shoot("pr5-diskwrite-detail", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        DiskWriteDetailPane(base().copy(openDiskWriteEventId = "w1"), {}, {}, {}, {}, {})
    }

    @Test fun diskWriteDetailMatched() = rule.shoot("pr5-diskwrite-detail-ok", listOf(ShotVariant(360, 800, false))) {
        DiskWriteDetailPane(base().copy(openDiskWriteEventId = "w2"), {}, {}, {}, {}, {})
    }

    @Test fun diskWriteDetailMissing() = rule.shoot("pr5-diskwrite-detail-missing", listOf(ShotVariant(360, 800, true))) {
        DiskWriteDetailPane(base().copy(openDiskWriteEventId = "gone", diskWritesError = ""), {}, {}, {}, {}, {})
    }

    @Test fun detailRevokeItemUsesMatchedId() {
        val items = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { DiskWriteDetailPane(base().copy(openDiskWriteEventId = "w2"), {}, {}, { items += it }, {}, {}) } }
        rule.onNodeWithText("吊销这条凭据的租约").performClick()
        assertEquals(emptyList<String>(), items)
        rule.onNodeWithText("确认吊销这条凭据的租约").performClick()
        assertEquals(listOf("e16"), items)
    }

    /** 审查 P1-1：点过「吊销整机」后那台的租约没了，挪上来的下一台不能带着确认态，点一次不能吊销。 */
    @Test fun armedDeviceConfirmDoesNotCarryToNextGroup() {
        var s by mutableStateOf(base())
        val devices = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { Leases(s, onDevice = { devices += it }) } }
        rule.onAllNodes(hasText("吊销整机"))[0].performClick()
        rule.onNodeWithText("确认吊销 2 条").assertExists()
        s = s.copy(leases = leases.filter { it.deviceId != "d1" })
        rule.waitForIdle()
        rule.onNode(hasText("确认吊销", substring = true)).assertDoesNotExist()
        rule.onAllNodes(hasText("吊销整机"))[0].performClick()
        assertEquals(emptyList<String>(), devices)
        // 同一台的租约数变了，确认态也清掉，不会按旧条数确认。
        rule.onNodeWithText("确认吊销 2 条").assertExists()
        s = s.copy(leases = s.leases + ActiveLease("l9", "d2", "build-runner-02", "NEW_KEY", expiresAt = inDays(3)))
        rule.waitForIdle()
        rule.onNode(hasText("确认吊销", substring = true)).assertDoesNotExist()
    }

    /** 审查 P1-1：单条租约点了「吊销」后被刷新掉，挪上来的那条不带确认态。 */
    @Test fun armedSingleConfirmDoesNotCarryToNextLease() {
        var s by mutableStateOf(base())
        val singles = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { Leases(s, onSingle = { singles += it }) } }
        rule.onAllNodes(hasText("吊销"))[0].performClick()
        rule.onNodeWithText("确认").assertExists()
        s = s.copy(leases = leases.drop(1))
        rule.waitForIdle()
        rule.onNodeWithText("确认").assertDoesNotExist()
        assertEquals(emptyList<String>(), singles)
    }

    /** 审查 P1-1：「全部吊销」点了一次之后租约变了，要重新点两次。 */
    @Test fun armedRevokeAllResetsWhenLeasesChange() {
        var s by mutableStateOf(base())
        var all = 0
        rule.setContent { UnlockerTheme(darkTheme = false) { Leases(s, onAll = { all++ }) } }
        rule.onNodeWithText("全部吊销（4 条）").performClick()
        s = s.copy(leases = leases + ActiveLease("l9", "d3", "新机器", "NEW_KEY", expiresAt = inDays(3)))
        rule.waitForIdle()
        rule.onNodeWithText("全部吊销（5 条）").assertExists()
        rule.onNode(hasText("再点一次", substring = true)).assertDoesNotExist()
        assertEquals(0, all)
    }

    /** 审查 P1-1：落盘详情页点了确认后切到另一条记录，确认态不带过去。 */
    @Test fun diskDetailConfirmResetsOnEventSwitch() {
        var s by mutableStateOf(base().copy(openDiskWriteEventId = "w2"))
        val devices = mutableListOf<String>()
        val items = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { DiskWriteDetailPane(s, {}, { devices += it }, { items += it }, {}, {}) } }
        rule.onNode(hasText("吊销", substring = true) and hasText("全部租约", substring = true)).performClick()
        rule.onNodeWithText("吊销这条凭据的租约").performClick()
        rule.onAllNodes(hasText("确认吊销", substring = true)).assertCountEquals(2)
        s = s.copy(openDiskWriteEventId = "w3")
        rule.waitForIdle()
        rule.onAllNodes(hasText("确认吊销", substring = true)).assertCountEquals(0)
        assertEquals(emptyList<String>(), devices)
        assertEquals(emptyList<String>(), items)
    }
}
