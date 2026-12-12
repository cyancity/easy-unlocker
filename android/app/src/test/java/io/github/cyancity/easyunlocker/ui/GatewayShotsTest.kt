package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import io.github.cyancity.easyunlocker.OtherPending
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.Pairing
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 网关列表、添加网关、设备页和设置里的几个弹层（7.6 末尾的子页写法）。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class GatewayShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val now = 1_797_000_000_000L

    private val p1 = Pairing("p1", "cf-worker", "https://broker.example.com", "t")
    private val p2 = Pairing("p2", "my-vps", "https://vps.example.com/", "t")
    private val p3 = Pairing("p3", "home-lab", "http://10.0.0.8:8787", "t")

    private fun base(): UiState = ShotData.vaultState().copy(
        screen = Screen.Devices,
        pairings = listOf(p1, p2, p3),
        activePairingId = "p1",
        otherPending = listOf(OtherPending("p2", 3)),
        devicesByPairing = mapOf(
            "p1" to listOf(
                PairedDevice("d0", "Pixel 8", "", "2026-12-12T08:00:00Z", "2027-06-10T08:00:00Z", current = true),
                PairedDevice("d1", "主力机", "", "2026-12-11T13:00:00Z", "2027-05-01T00:00:00Z", false, role = "approver"),
                PairedDevice("d2", "build-runner-02", "", "", "2027-04-02T00:00:00Z", false, role = "requester"),
            ),
            "p2" to listOf(PairedDevice("d3", "vps-cron", "", "2026-12-01T00:00:00Z", "2027-03-01T00:00:00Z", false, role = "requester")),
        ),
        devicesErrorByPairing = mapOf("p3" to "连不上 10.0.0.8:8787"),
    )

    @Composable
    private fun Devices(s: UiState, onRevoke: (String, PairedDevice) -> Unit = { _, _ -> }, onDeleteLink: () -> Unit = {}) =
        DevicesPane(s, {}, {}, {}, {}, { _, _ -> }, onRevoke, {}, {}, onDeleteLink, {}, {}, nowOverride = now)

    @Test fun pairingsDefault() = rule.shoot("pr5-pairings-default") {
        PairingsPane(base(), {}, {}, {}, {}, {})
    }

    @Test fun pairingsEmpty() = rule.shoot("pr5-pairings-empty", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        PairingsPane(base().copy(pairings = emptyList(), activePairingId = ""), {}, {}, {}, {}, {})
    }

    @Test fun pairingsWorst() = rule.shoot("pr5-pairings-worst", listOf(ShotVariant(360, 800, false))) {
        val long = Pairing("p9", "cf-worker-production-shanghai-region-02", "https://a-really-long-subdomain.broker.example-company.com/v1", "t")
        PairingsPane(base().copy(pairings = listOf(p1, long, p2), otherPending = listOf(OtherPending("p9", 128))), {}, {}, {}, {}, {})
    }

    @Test fun pairDefault() = rule.shoot("pr5-pair", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        PairPane({}, { _, _, _ -> }, "")
    }

    @Test fun pairErrorAndBusy() = rule.shoot("pr5-pair-busy", listOf(ShotVariant(360, 800, false))) {
        PairPane({}, { _, _, _ -> }, "配对失败：pairing token 不对或已用过", busy = true)
    }

    @Test fun pairBusyDoesNotSubmitTwice() {
        var calls = 0
        rule.setContent { UnlockerTheme(darkTheme = false) { PairPane({}, { _, _, _ -> calls++ }, "", busy = true) } }
        rule.onNodeWithText("正在配对").performClick()
        assertEquals(0, calls)
    }

    @Test fun devicesDefault() = rule.shoot("pr5-devices-default") { Devices(base()) }

    @Test fun devicesCode() = rule.shoot("pr5-devices-code", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Devices(base().copy(pairCode = "482913", pairCodeRole = "requester", pairCodeExpiresAt = now + 254_000))
    }

    @Test fun devicesCodeApproverExpired() = rule.shoot("pr5-devices-code-expired", listOf(ShotVariant(360, 800, false))) {
        Devices(base().copy(pairCode = "482913", pairCodeRole = "approver", pairCodeExpiresAt = now - 1_000, joinLinkUrl = "https://broker.example.com/join/7f3a9c2e"))
    }

    @Test fun devicesLoading() = rule.shoot("pr5-devices-loading", listOf(ShotVariant(360, 800, true))) {
        Devices(base().copy(devicesByPairing = emptyMap(), devicesErrorByPairing = emptyMap(), devicesLoading = true, pairings = listOf(p1)))
    }

    @Test fun revokeDeviceNeedsConfirm() {
        val revoked = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { Devices(base(), onRevoke = { _, d -> revoked += d.id }) } }
        rule.onAllNodes(hasText("撤销"))[0].performClick()
        assertEquals(emptyList<String>(), revoked)
        rule.onNodeWithText("确认撤销").performClick()
        assertEquals(listOf("d1"), revoked)
        rule.onNodeWithText("登出这台").performClick()
        assertEquals(listOf("d1"), revoked)
        rule.onNodeWithText("确认登出").performClick()
        assertEquals(listOf("d1", "d0"), revoked)
    }

    @Test fun sheets() = rule.shoot("pr5-sheet-gateway", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) { GatewayMenuSheet({}, {}) }
    }

    @Test fun sheetRemove() = rule.shoot("pr5-sheet-remove", listOf(ShotVariant(360, 800, true))) {
        EuSheetHost({}) { ConfirmRemoveGatewaySheet("cf-worker", {}, {}) }
    }

    @Test fun sheetRename() = rule.shoot("pr5-sheet-rename", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) { RenameGatewaySheet("cf-worker", {}, {}) }
    }

    @Test fun sheetPassword() = rule.shoot("pr5-sheet-password", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        EuSheetHost({}) { PasswordSheet(hasPassword = true, {}, {}, {}) }
    }

    @Test fun sheetExport() = rule.shoot("pr5-sheet-export", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) { ExportSheet({}, {}, {}) }
    }

    @Test fun sheetImportVault() = rule.shoot("pr5-sheet-importvault", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        EuSheetHost({}) { ImportVaultSheet(overwriting = true, {}, {}) }
    }

    /** 审查 P1-1：点了「撤销」后那台设备被刷新掉，挪上来的下一台不带确认态。 */
    @Test fun armedRevokeDoesNotCarryToNextDevice() {
        var s by mutableStateOf(base())
        val revoked = mutableListOf<String>()
        rule.setContent { UnlockerTheme(darkTheme = false) { Devices(s, onRevoke = { _, d -> revoked += d.id }) } }
        rule.onAllNodes(hasText("撤销"))[0].performClick()
        rule.onNodeWithText("确认撤销").assertExists()
        s = s.copy(devicesByPairing = s.devicesByPairing + ("p1" to s.devicesByPairing.getValue("p1").filterNot { it.id == "d1" }))
        rule.waitForIdle()
        rule.onNodeWithText("确认撤销").assertDoesNotExist()
        assertEquals(emptyList<String>(), revoked)
    }

    /** 审查 P1-2：链接没展开（重开 App 后的常态）时，「作废现有链接」也要点两次。 */
    @Test fun voidExistingLinkNeedsConfirm() {
        var deleted = 0
        rule.setContent { UnlockerTheme(darkTheme = false) { Devices(base().copy(joinLinkUrl = ""), onDeleteLink = { deleted++ }) } }
        rule.onNodeWithText("作废现有链接").performScrollTo().performClick()
        assertEquals(0, deleted)
        rule.onNodeWithText("确认作废").performClick()
        assertEquals(1, deleted)
    }

    @Test fun voidExistingLinkShot() = rule.shoot("pr5-devices-link-void", listOf(ShotVariant(360, 800, false))) {
        Devices(base().copy(pairings = listOf(p1)))
    }
}
