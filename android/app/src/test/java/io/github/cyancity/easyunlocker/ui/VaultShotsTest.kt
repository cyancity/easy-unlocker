package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.data.IcuRomanizer
import io.github.cyancity.easyunlocker.data.PendingRequest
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
}
