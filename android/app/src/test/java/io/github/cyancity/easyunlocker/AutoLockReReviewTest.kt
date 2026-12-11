package io.github.cyancity.easyunlocker

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.AutoLockController
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.BrokerClient
import io.github.cyancity.easyunlocker.data.BrokerHttpException
import io.github.cyancity.easyunlocker.data.Delivery
import io.github.cyancity.easyunlocker.data.ImportOption
import io.github.cyancity.easyunlocker.data.LockSteps
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.RemoteLockLatch
import io.github.cyancity.easyunlocker.data.ReservedItem
import io.github.cyancity.easyunlocker.data.SyncResult
import io.github.cyancity.easyunlocker.data.VaultItem
import io.github.cyancity.easyunlocker.data.VaultPull
import io.github.cyancity.easyunlocker.data.VaultPush
import io.github.cyancity.easyunlocker.data.VaultRemote
import io.github.cyancity.easyunlocker.data.VaultRepository
import io.github.cyancity.easyunlocker.data.VaultSyncer
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File

/** PR #50 复审 N1–N5 的回归测试：每条都复现复审报告里的探针场景。 */
class AutoLockReReviewTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private var now = 1_000_000L

    private fun controller(timeout: AutoLockTimeout) =
        AutoLockController { now }.apply { this.timeout = timeout }

    // ---------- N1：老式不可吊销短租约（最长 8 小时）同样每次强生物识别 ----------

    private fun legacy8h(item: String) = PendingRequest(
        request_id = "r-legacy",
        item = item,
        mode = "write",
        delivery = Delivery.EPHEMERAL,
        lease_ttl = 28_800,
        leaseMode = null, // 请求方故意省掉 lease_mode
        selectedLeaseTtl = 28_800,
    )

    @Test
    fun n1_legacyShortLeaseCannotBeApprovedWithPasswordPinOrNothing() {
        listOf(legacy8h("API_KEY"), legacy8h(ReservedItem.BUNDLE)).forEach { req ->
            assertFalse(ApprovalPolicy.isRevocableLease(req))
            assertEquals(28_800, ApprovalPolicy.resolveApprovedLeaseTtl(req, req.selectedLeaseTtl))
            assertTrue(req.item, ApprovalPolicy.requiresBiometricConfirmation(req))
            assertNotNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_PASSWORD))
            assertNotNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_DEVICE_CREDENTIAL))
            assertNotNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_NONE))
            assertNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_BIOMETRIC))
        }
        val once = legacy8h("API_KEY").copy(selectedLeaseTtl = 0)
        assertFalse("选「仅这次」不签租约，照旧可以用密码", ApprovalPolicy.requiresBiometricConfirmation(once))
        assertNull(ApprovalPolicy.checkApprovalAllowed(once, ApprovalPolicy.VIA_PASSWORD))
    }

    // ---------- N2：飞行中的回调落地时库已锁过，不逃出锁屏、不写回已清掉的东西 ----------

    private val lockedNow = UiState(screen = Screen.Unlock, toast = UNBOUND_TOAST)

    private fun landLocked(next: UiState) = landAfterLock(lockedNow, next, stillUnlocked = false)

    @Test
    fun n2_pairCallbackStaysOnLockScreen() {
        assertEquals(Screen.Unlock, landLocked(lockedNow.copy(screen = Screen.Pairings)).screen)
    }

    @Test
    fun n2_pairOfferCallbackStaysOnLockScreen() {
        assertEquals(Screen.Unlock, landLocked(lockedNow.copy(screen = Screen.Devices)).screen)
    }

    @Test
    fun n2_revokeDeviceCallbackStaysOnLockScreen() {
        assertEquals(Screen.Unlock, landLocked(lockedNow.copy(screen = Screen.Settings, toast = "已撤销")).screen)
    }

    @Test
    fun n2_createPairCodeCallbackDoesNotWriteTheCodeBack() {
        val out = landLocked(lockedNow.copy(pairCode = "123456", pairCodeExpiresAt = 99, pairCodeRole = "approver"))
        assertEquals("", out.pairCode)
        assertEquals("", out.pairCodeRole)
        assertEquals(0L, out.pairCodeExpiresAt)
    }

    @Test
    fun n2_generateJoinLinkCallbackDoesNotWriteTheLinkBack() {
        assertEquals("", landLocked(lockedNow.copy(joinLinkUrl = "https://gw/join/abc")).joinLinkUrl)
    }

    @Test
    fun n2_loadLeasesCallbackDoesNotWriteLeasesBack() {
        val out = landLocked(lockedNow.copy(leases = listOf(ActiveLease(id = "l1", deviceId = "d", item = "K"))))
        assertTrue(out.leases.isEmpty())
    }

    @Test
    fun n2_revokeLeasesCallbackDoesNotWriteLeasesBack() {
        val out = landLocked(
            lockedNow.copy(leases = listOf(ActiveLease(id = "l2", deviceId = "d", item = "K")), toast = "已吊销 1 条"),
        )
        assertTrue(out.leases.isEmpty())
        assertEquals(Screen.Unlock, out.screen)
    }

    @Test
    fun n2_importParseCallbackDoesNotOpenThePickerWhileLocked() {
        val out = landLocked(
            lockedNow.copy(screen = Screen.Import, importOptions = listOf(ImportOption(1, "github", "me")), importSelected = setOf(1)),
        )
        assertEquals(Screen.Unlock, out.screen)
        assertTrue(out.importOptions.isEmpty())
        assertTrue(out.importSelected.isEmpty())
    }

    @Test
    fun n2_approveCallbackKeepsTheLockToastAndTheLockScreen() {
        val out = landLocked(
            lockedNow.copy(screen = Screen.Approved, toast = "", items = listOf(VaultItem(id = "1", name = "github", secret = "gh"))),
        )
        assertEquals(Screen.Unlock, out.screen)
        assertEquals("刚弹出的上锁提示不能被空 toast 盖掉", UNBOUND_TOAST, out.toast)
        assertTrue(out.items.isEmpty())
    }

    @Test
    fun n2_stillUnlockedCallbackLandsUntouched() {
        val next = UiState(screen = Screen.Pairings, pairCode = "123456", toast = "")
        assertEquals(next, landAfterLock(lockedNow, next, stillUnlocked = true))
    }

    // ---------- N3：锁着不挂唤醒闹钟；锁库每一步互不牵连 ----------

    @Test
    fun n3_noWakeAlarmWhileTheVaultIsLocked() {
        var unlocked = false
        val auto = controller(AutoLockTimeout.FIVE_MINUTES).apply { vaultUnlocked = { unlocked } }
        auto.onStart()
        auto.onStop(changingConfigurations = false)
        assertNull("停在解锁页退后台：没有可清的密钥，不挂闹钟", auto.nextCheckIn())
        assertNull(auto.wakeAt())
        unlocked = true
        assertEquals(5 * 60_000L, auto.nextCheckIn())
    }

    @Test
    fun n3_aThrowingClipboardWipeDoesNotSkipTheUiScrub() {
        val ran = mutableListOf<String>()
        val failed = LockSteps.runAll(
            listOf(
                { ran += "key" },
                { throw SecurityException("clipboard denied in background") },
                { ran += "vm1" },
                { ran += "vm2" },
            ),
        )
        assertEquals(1, failed)
        assertEquals(listOf("key", "vm1", "vm2"), ran)
    }

    // ---------- N4：宽限不叠加、总共不超过 2 分钟；转屏中途断掉也照样计时 ----------

    @Test
    fun n4_sheetHoldAndFilePickerGraceDoNotStack() {
        listOf(AutoLockTimeout.IMMEDIATE, AutoLockTimeout.ONE_MINUTE).forEach { timeout ->
            now = 1_000_000L
            val auto = controller(timeout)
            auto.onStart()
            auto.hold() // 迁移弹层
            auto.setPicking(true) // 点了导出文件
            auto.onStop(changingConfigurations = false)
            val base = timeout.millis!!
            now += base + AutoLockController.MAX_GRACE_MS - 1
            assertFalse(timeout.name, auto.check())
            now += 1
            assertTrue("${timeout.name}：宽限总共只有 2 分钟", auto.check())
        }
    }

    @Test
    fun n4_rotationInterruptedBeforeTheNewActivityStartsStillLocks() {
        val auto = controller(AutoLockTimeout.IMMEDIATE)
        auto.onStart()
        auto.onStop(changingConfigurations = true) // 转屏到一半息屏，新 Activity 没起来
        assertTrue("表必须已经在走", auto.inBackground)
        assertFalse("转屏空档内不锁", auto.check())
        assertEquals(AutoLockController.ROTATE_GRACE_MS, auto.nextCheckIn())
        now += AutoLockController.ROTATE_GRACE_MS
        assertTrue(auto.check())
    }

    @Test
    fun n4_normalRotationDoesNotLock() {
        val auto = controller(AutoLockTimeout.IMMEDIATE)
        auto.onStart()
        auto.onStop(changingConfigurations = true)
        now += 800L
        assertFalse(auto.onStart())
        assertFalse(auto.inBackground)
    }

    // ---------- N5：只认 Broker 自己的 JSON 401；别的网关解绑说清是哪台 ----------

    @Test
    fun n5_captivePortalHtml401IsNotAnUnbind() {
        val html = "<html><body>Please sign in to Wi-Fi</body></html>"
        assertFalse(BrokerHttpException(401, html).unauthorized)
        assertFalse(BrokerHttpException(401, "").unauthorized)
        assertFalse(BrokerHttpException(403, BROKER_401).unauthorized)
        assertTrue(BrokerHttpException(401, BROKER_401).unauthorized)
        assertFalse(RemoteLockLatch().onPendingFetch("gw", BrokerHttpException(401, html)))

        val dir = tmp.newFolder("phone")
        val repo = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")))
        repo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        fun remote(body: String) = object : VaultRemote {
            override fun fetch(sinceRev: Long?): VaultPull = BrokerClient.parseVaultPull(401, body)
            override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush = BrokerClient.parseVaultPush(401, body)
        }
        assertTrue(VaultSyncer(repo).pull("gw", remote(html)) is SyncResult.Failed)
        assertEquals(SyncResult.Unauthorized, VaultSyncer(repo).pull("gw", remote(BROKER_401)))
    }

    @Test
    fun n5_otherGatewayUnbindNamesTheGateway() {
        val reason = otherGatewayUnboundReason(listOf("家里 NAS"))
        assertTrue(reason, reason.contains("家里 NAS"))
        assertTrue(reason.contains("已上锁"))
    }

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
    }

    private companion object {
        const val UNBOUND_TOAST = "这台手机在网关上的授权已失效，已上锁"
        const val BROKER_401 = """{"status":"unauthorized","message":"device token revoked"}"""
    }
}
