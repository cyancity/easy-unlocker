package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.hasSetTextAction
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.Delivery
import io.github.cyancity.easyunlocker.data.OnboardingSource
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PendingRequest
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 解锁（布局 A/B/C）、建库、引导和旧版恢复码弹层（7.2），对照 shots/unlock-*.png。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class AuthShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun req(id: String, item: String) = PendingRequest(
        request_id = id, item = item, mode = "write", purpose = "", ttl = 400, requester = "主力机终端",
        expires_at = "2099-01-01T00:00:00Z", delivery = Delivery.EPHEMERAL,
    )

    private fun base(): UiState = UiState(
        screen = Screen.Unlock,
        canFingerprint = true,
        hasPassword = true,
        pairings = listOf(Pairing("p1", "cf-worker", "https://broker.example.com", "t")),
        activePairingId = "p1",
        devicesByPairing = mapOf("p1" to listOf(PairedDevice("d0", "Pixel 8", "", "", "", current = true))),
    )

    private val code = "3f9a-0c2b-77de-41a0-9b3e-c5d1-08f2-6a4e"

    @Test fun subtitleAndSteps() {
        assertEquals("Pixel 8，网关 cf-worker", unlockSubtitle(base()))
        assertEquals("还没配对网关", unlockSubtitle(UiState()))
        assertEquals("第 2 步，共 3 步：导入备份好了，还差指纹封存", onboardingStepText(OnboardingSource.IMPORT, false))
        assertEquals("第 3 步，共 3 步：恢复码、指纹封存都好了", onboardingStepText(OnboardingSource.CREATE, true))
    }

    @Test fun unlockDefault() = rule.shoot("pr5-unlock-default") {
        UnlockPane(base().copy(pending = listOf(req("r1", "OPENAI_API_KEY"), req("r2", "github"))), false, {}, {}, {})
    }

    @Test fun unlockLocked() = rule.shoot("pr5-unlock-locked", listOf(ShotVariant(360, 800, false))) {
        UnlockPane(base(), false, {}, {}, {})
    }

    @Test fun unlockPasswordOnly() = rule.shoot("pr5-unlock-password", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        UnlockPane(base().copy(canFingerprint = false), false, {}, {}, {})
    }

    @Test fun unlockWorst() = rule.shoot("pr5-unlock-worst", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        UnlockPane(
            base().copy(
                canFingerprint = false,
                hasPassword = false,
                pending = (1..5).map { req("r$it", "VERY_LONG_CREDENTIAL_NAME_$it") },
                legacyRecoveryFiles = listOf("/storage/emulated/0/Documents/easy-unlocker-recovery.txt"),
            ),
            false, {}, {}, {},
        )
    }

    @Test fun wrongPasswordShowsUnderField() {
        var state by mutableStateOf(base().copy(canFingerprint = false))
        var tried = ""
        rule.setContent { UnlockerTheme(darkTheme = false) { UnlockPane(state, false, {}, {}, { tried = it }) } }
        rule.onNode(hasSetTextAction()).performTextInput("hunter22")
        rule.onNodeWithText("用密码解锁").performClick()
        assertEquals("hunter22", tried)
        // 解锁时 VM 先清掉旧 message，失败后再写原因。
        state = state.copy(message = "密码不对")
        rule.waitForIdle()
        rule.onNodeWithText("密码不对").assertExists()
    }

    @Test fun setup() = rule.shoot("pr5-setup", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        SetupPane(code, {}, {}, {}, {})
    }

    @Test fun setupSecurity() = rule.shoot("pr5-setup-security", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        SetupSecurityPane(base().copy(screen = Screen.SetupSecurity, canFingerprint = false, onboardingSource = OnboardingSource.IMPORT), {}, { _, _ -> }, {}, {})
    }

    @Test fun setupSecurityDone() = rule.shoot("pr5-setup-security-done", listOf(ShotVariant(360, 800, true))) {
        SetupSecurityPane(base().copy(screen = Screen.SetupSecurity, formError = "解锁密码至少 6 位"), {}, { _, _ -> }, {}, {})
    }

    @Test fun legacySheet() = rule.shoot("pr5-legacy-sheet", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) {
            LegacyRecoveryMigrationSheet(code, listOf("/storage/emulated/0/Documents/easy-unlocker-recovery.txt"), emptyList(), noLockscreenNote = true, onCopy = {}, onExport = {}, onDelete = {}, onClose = {})
        }
    }
}
