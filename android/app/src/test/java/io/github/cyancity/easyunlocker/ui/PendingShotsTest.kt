package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.OtherPending
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.BundleRowState
import io.github.cyancity.easyunlocker.data.Delivery
import io.github.cyancity.easyunlocker.data.JoinRequest
import io.github.cyancity.easyunlocker.data.LeaseMode
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.ReservedItem
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.VaultItem
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Instant

/** 待批准的截图：默认、空、最难（加入申请、别的网关、离线、长队列）、写磁盘、批量、签证书、列名、已放行；和 shots/pending-*.png 对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class PendingShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val now = Instant.parse("2026-12-12T06:02:00Z").toEpochMilli()
    private fun at(seconds: Long) = Instant.ofEpochMilli(now + seconds * 1000).toString()

    private val openai = ShotData.items.first { it.id == "e16" }
    private val ca: VaultItem = ShotData.item("ca1", "ops-ssh-ca", "key", "运维 SSH CA", "给跳板机签短时证书", note = OpenSshKey.generate().toPem())

    private fun single(id: String = "r1", item: String = "OPENAI_API_KEY", left: Long = 239, lease: Int = 0, mode: String? = null) = PendingRequest(
        request_id = id,
        item = item,
        mode = "write",
        purpose = "跑一次翻译脚本",
        ttl = 400,
        requester = "主力机终端",
        expires_at = at(left),
        delivery = Delivery.EPHEMERAL,
        selectedItemId = openai.id,
        lease_ttl = lease,
        leaseMode = mode,
        deviceId = if (mode != null) "d1" else "",
    )

    private fun disk(id: String = "r2", left: Long = 25) = PendingRequest(
        request_id = id,
        item = "SELLERPEN_DB",
        mode = "write",
        purpose = "导出昨天的订单做对账",
        ttl = 300,
        requester = "小号机 cron",
        expires_at = at(left),
        delivery = "file",
        target = "/srv/sellerpen/.env.production",
        selectedItemId = "e19",
    )

    private fun bundle(id: String = "r3", diskMark: Boolean = false) = PendingRequest(
        request_id = id,
        item = ReservedItem.BUNDLE,
        mode = "write",
        purpose = "启动 Sellerpen 本地开发环境",
        ttl = 300,
        requester = "主力机终端",
        expires_at = at(201),
        delivery = if (diskMark) "file" else Delivery.EPHEMERAL,
        target = if (diskMark) "./.env" else "",
        lease_ttl = 7200,
        bundleRows = listOf(
            BundleRowState("OPENAI_API_KEY", "OPENAI_API_KEY", selectedItemId = "e16"),
            BundleRowState("DATABASE_URL", "SELLERPEN_DB", selectedItemId = "e19", selectedField = VaultField.NOTE),
            BundleRowState("RESEND_API_KEY", "RESEND_API_KEY", selectedItemId = "e18"),
            BundleRowState("STRIPE_WEBHOOK_SECRET", "STRIPE_WEBHOOK_SECRET"),
            BundleRowState("SENTRY_DSN", "SENTRY_DSN", checked = false),
        ),
    )

    private fun sign(id: String = "r4") = PendingRequest(
        request_id = id,
        item = "ops-ssh-ca",
        mode = "sign",
        purpose = "登录重庆机房跳板机查日志",
        ttl = 300,
        requester = "主力机终端",
        expires_at = at(140),
        public_key = OpenSshKey.generate("me@laptop").authorizedLine(),
        ssh_user = "deploy",
        cert_ttl = 300,
        selectedItemId = "ca1",
    )

    private fun list(id: String = "r5") = PendingRequest(
        request_id = id,
        item = ReservedItem.LIST,
        mode = "write",
        purpose = "补全 easyGet 的条目名",
        ttl = 300,
        requester = "新装的笔记本",
        expires_at = at(280),
    )

    private val join = JoinRequest(
        id = "j1",
        session = "s-1",
        pub = "pub-1",
        brokerNonce = "n-1",
        name = "yolo-laptop-2026（新装的那台，还没改名）",
        remoteIp = "203.0.113.47",
        receivedAt = at(-252),
        expiresAt = at(48),
    )

    private fun state(pending: List<PendingRequest>, f: (UiState) -> UiState = { it }): UiState {
        val notes = openai.copy(note = "组织 ID：org-sellerpen\n项目：draft-replies")
        val items = ShotData.items.map { if (it.id == openai.id) notes else it } + ca
        return f(
            ShotData.vaultState(items = items, pending = pending).copy(
                screen = Screen.Pending,
                selectedPending = pending.firstOrNull(),
                hasPassword = true,
                lastSync = "14:00",
            ),
        )
    }

    @Composable
    private fun Page(s: UiState, openDetails: Boolean = false) {
        Box(Modifier.fillMaxSize()) {
            PendingScreen(
                state = s,
                onFocus = {}, onPick = {}, onAddNew = {}, onToggleBundleRow = { _, _ -> }, onPickBundleRow = { _, _, _ -> },
                onAddBundleRowNew = { _, _, _ -> }, onSelectBundleRowField = { _, _, _ -> }, onSelectLease = { _, _ -> },
                onApproveJoin = {}, onDenyJoin = {}, onSelectField = {}, onRemember = {}, onApprove = {},
                onApprovePassword = { _, _ -> }, onDeny = {}, onRetry = {}, onRefresh = {}, onExpire = {}, onArrived = {},
                onOpenGateway = {},
                nowOverride = now,
                openDetails = openDetails,
            )
            EuPillTabBar(EuTab.Pending, s.pendingBadge, {}, Modifier.align(Alignment.BottomCenter))
        }
    }

    @Test fun pendingDefault() = rule.shoot("pr4-pending-default") {
        Page(state(listOf(single(lease = 2592000, mode = LeaseMode.REVOCABLE), disk())) { s -> s.copy(pending = s.pending.map { if (it.request_id == "r1") it.copy(selectedLeaseTtl = 0) else it }) })
    }

    @Test fun pendingEmpty() = rule.shoot("pr4-pending-empty", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(state(emptyList()) { it.copy(timedOut = true) })
    }

    @Test fun pendingLoading() = rule.shoot("pr4-pending-loading", listOf(ShotVariant(360, 800, false))) {
        Page(state(emptyList()) { it.copy(loading = true) })
    }

    @Test fun pendingWorst() = rule.shoot("pr4-pending-worst") {
        val dup = join.copy(id = "j2", session = "s-2", pub = "pub-2", brokerNonce = "n-2", name = join.name, receivedAt = at(-100), expiresAt = at(200))
        Page(
            state(listOf(bundle(), disk(), sign(), list(), single(id = "r6", item = "WECHAT_BRIDGE_WEBHOOK_SIGNING_SECRET_FOR_PANEL_PUSH"))) {
                it.copy(
                    joinRequests = listOf(join, dup),
                    offline = true,
                    pairings = it.pairings + Pairing("p2", "my-vps", "https://vps.example.com", "t"),
                    otherPending = listOf(OtherPending("p2", 3)),
                )
            },
        )
    }

    @Test fun pendingDiskWriteDetails() = rule.shoot("pr4-pending-disk", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(state(listOf(disk(), single())), openDetails = true)
    }

    @Test fun pendingSingleDetails() = rule.shoot("pr4-pending-details", listOf(ShotVariant(412, 915, false))) {
        // 请求名和选中的条目名不同：细节里出现「记成别名」开关；有备注，出现放出哪一栏。
        Page(state(listOf(single(item = "OPENAI_KEY_FOR_TRANSLATE", lease = 7200))) { s -> s.copy(pending = s.pending.map { it.copy(selectedLeaseTtl = 7200) }, selectedPending = s.pending.first().copy(selectedLeaseTtl = 7200)) }, openDetails = true)
    }

    @Test fun pendingBundle() = rule.shoot("pr4-pending-bundle", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(state(listOf(bundle())))
    }

    @Test fun pendingBundleDisk() = rule.shoot("pr4-pending-bundle-disk", listOf(ShotVariant(360, 800, false))) {
        Page(state(listOf(bundle(diskMark = true))))
    }

    @Test fun pendingSign() = rule.shoot("pr4-pending-sign", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        Page(state(listOf(sign())), openDetails = true)
    }

    @Test fun pendingList() = rule.shoot("pr4-pending-list", listOf(ShotVariant(360, 800, false))) {
        Page(state(listOf(list())), openDetails = true)
    }

    @Test fun pendingQueue() = rule.shoot("pr4-pending-queue", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        // 展开的卡短一点，下面排队的几行（加入申请、批量、写磁盘、签证书）能露出来。
        Page(state(listOf(list(), bundle(), disk(), sign())) { it.copy(joinRequests = listOf(join), queueFocusKey = "req:r5") })
    }

    @Test fun approved() = rule.shoot("pr4-approved", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        ApprovedScreen("OPENAI_API_KEY", "主力机终端", 3, null) {}
    }
}
