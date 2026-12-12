package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.HistoryEntry
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.Pairing
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 设置页截图：默认、自动上锁展开、选了永不的最难情况、没配对；和 shots/settings-*.png 对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class SettingsShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private fun base(): UiState = ShotData.vaultState().copy(
        screen = Screen.Settings,
        hasPassword = true,
        autoLock = AutoLockTimeout.IMMEDIATE,
        pairings = listOf(Pairing("p1", "cf-worker", "https://broker.example.com", "t"), Pairing("p2", "my-vps", "https://vps.example.com", "t")),
        devicesByPairing = mapOf("p1" to (1..3).map { PairedDevice("d$it", "机器 $it", "", "", "", false) }),
        leases = (1..5).map { ActiveLease("l$it", "d1", "主力机", "K$it") },
        diskWriteEvents = (1..4).map { DiskWriteEvent("w$it", "r$it", item = "K$it", path = "/tmp/.env") },
        history = (1..128).map { HistoryEntry("h$it", 0L, "K", "主力机", "", "", "approved") },
        lastExportAt = "12月2日",
        lastImportAt = "11月20日",
    )

    @Composable
    private fun Page(s: UiState, banner: Boolean = false, open: Boolean = false) {
        Box(Modifier.fillMaxSize()) {
            SettingsScreen(
                state = s, showBiometricBanner = banner, onEnableBiometricSeal = {}, onOpenLegacyRecovery = {}, onAddGateway = {},
                onGateways = {}, onDevices = {}, onLeases = {}, onDiskWrites = {}, onHistory = {}, onExport = {}, onImport = {},
                onImportVault = {}, onHaptics = {}, onSound = {}, onAutoClose = {}, onAutoLock = {}, onPassword = {},
                autoLockOpen = open,
            )
            EuPillTabBar(EuTab.Settings, 2, {}, Modifier.align(Alignment.BottomCenter))
        }
    }

    @Test fun spacedDateAddsSpaces() {
        assertEquals("12 月 2 日", spacedDate("12月2日"))
        assertEquals("昨天", spacedDate("昨天"))
    }

    @Test fun settingsDefault() = rule.shoot("pr5-settings-default") { Page(base()) }

    @Test fun settingsAutoLock() = rule.shoot("pr5-settings-autolock", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(base(), open = true)
    }

    @Test fun settingsNever() = rule.shoot("pr5-settings-never", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(base().copy(autoLock = AutoLockTimeout.NEVER), open = true)
    }

    @Test fun settingsWorst() = rule.shoot("pr5-settings-worst", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(
            base().copy(
                canFingerprint = false,
                hasPassword = false,
                autoLock = AutoLockTimeout.NEVER,
                legacyRecoveryFiles = listOf("/storage/emulated/0/Documents/easy-unlocker-recovery.txt"),
                pairings = listOf(Pairing("p1", "cf-worker-production-shanghai-02", "https://broker.example.com", "t")) +
                    (2..4).map { Pairing("p$it", "gw-$it", "https://gw$it.example.com", "t") },
                diskWriteEvents = (1..50).map { DiskWriteEvent("w$it", "r$it", item = "K$it", path = "/tmp/.env", status = if (it == 1) "unconfirmed" else "confirmed") },
            ),
            banner = true,
        )
    }

    @Test fun settingsEmpty() = rule.shoot("pr5-settings-empty", listOf(ShotVariant(360, 800, false))) {
        Page(base().copy(pairings = emptyList(), activePairingId = "", leases = emptyList(), diskWriteEvents = emptyList(), history = emptyList(), devicesByPairing = emptyMap()))
    }

    @Test fun autoCloseSheet() = rule.shoot("pr5-autoclose", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) { AutoCloseSheet(3) {} }
    }
}
