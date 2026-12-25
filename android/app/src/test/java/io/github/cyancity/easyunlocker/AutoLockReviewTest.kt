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
import io.github.cyancity.easyunlocker.data.BundleWire
import io.github.cyancity.easyunlocker.data.ClipGuard
import io.github.cyancity.easyunlocker.data.Delivery
import io.github.cyancity.easyunlocker.data.LeaseMode
import io.github.cyancity.easyunlocker.data.LockedUi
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
import org.junit.Assert.fail
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File

/** PR #48 安全审查 F1–F8 的回归测试：每条都复现审查报告里的探针场景。 */
class AutoLockReviewTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private var now = 1_000_000L

    private fun controller(timeout: AutoLockTimeout) =
        AutoLockController { now }.apply { this.timeout = timeout }

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
    }

    private fun lease30d(item: String = "OPENAI_API_KEY") = PendingRequest(
        request_id = "r-30d",
        item = item,
        mode = "write",
        delivery = Delivery.EPHEMERAL,
        lease_ttl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
        leaseMode = LeaseMode.REVOCABLE,
        deviceId = "dev-1",
        selectedLeaseTtl = BundleWire.MAX_REVOCABLE_LEASE_TTL_SECONDS,
    )

    // ---------- F1：30 天租约（单条与 #bundle）、覆盖条目每次强生物识别 ----------

    @Test
    fun f1_revocableLeaseApprovalRequiresStrongBiometricEveryTime() {
        listOf(lease30d(), lease30d(ReservedItem.BUNDLE)).forEach { req ->
            assertTrue(req.item, ApprovalPolicy.requiresBiometricConfirmation(req))
            assertNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_BIOMETRIC))
            assertNotNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_PASSWORD))
            assertNotNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_DEVICE_CREDENTIAL))
            assertNotNull(ApprovalPolicy.checkApprovalAllowed(req, ApprovalPolicy.VIA_NONE))
        }
        // 把时长选回「仅这次」就不签租约，照旧可以用密码。
        val once = lease30d().copy(selectedLeaseTtl = 0)
        assertFalse(ApprovalPolicy.requiresBiometricConfirmation(once))
        assertNull(ApprovalPolicy.checkApprovalAllowed(once, ApprovalPolicy.VIA_PASSWORD))
    }

    @Test
    fun f1_overwritingAnExistingItemRequiresStrongBiometric() {
        assertNotNull(ApprovalPolicy.checkItemSave(overwriting = true, via = ApprovalPolicy.VIA_NONE))
        assertNotNull(ApprovalPolicy.checkItemSave(overwriting = true, via = ApprovalPolicy.VIA_PASSWORD))
        assertNotNull(ApprovalPolicy.checkItemSave(overwriting = true, via = ApprovalPolicy.VIA_DEVICE_CREDENTIAL))
        assertNull(ApprovalPolicy.checkItemSave(overwriting = true, via = ApprovalPolicy.VIA_BIOMETRIC))
        assertNull(ApprovalPolicy.checkItemSave(overwriting = false, via = ApprovalPolicy.VIA_NONE))
    }

    // ---------- F2：「立即」档 + 弹层持锁，回前台不能清掉弹层；弹层也不能成永不上锁的后门 ----------

    @Test
    fun f2_immediateWithOpenSheetSurvivesAShortTripToThePasswordManager() {
        val auto = controller(AutoLockTimeout.IMMEDIATE)
        auto.onStart()
        auto.hold() // 新建条目弹层
        auto.onStop(changingConfigurations = false)
        assertFalse("后台到点被弹层挡住", auto.check())
        now += 3_000L
        assertFalse("3 秒后回来，表单还在", auto.onStart())
        assertTrue(auto.held)
    }

    @Test
    fun f2_heldSheetCannotKeepTheVaultOpenForever() {
        val auto = controller(AutoLockTimeout.ONE_MINUTE)
        auto.onStart()
        auto.hold()
        auto.onStop(changingConfigurations = false)
        now += 60_000L
        assertFalse(auto.check())
        assertEquals(AutoLockController.HOLD_GRACE_MS, auto.nextCheckIn())
        now += AutoLockController.HOLD_GRACE_MS
        assertTrue("超过宽限，弹层开着也锁", auto.check())
        assertFalse(auto.held)
    }

    // ---------- F3：锁屏上不许留弹层；锁着不能清密码 ----------

    @Test
    fun f3_lockedScreensDropSheetsAndClearPasswordNeedsUnlock() {
        assertFalse(LockedUi.allowsSheets(Screen.Unlock))
        assertFalse(LockedUi.allowsSheets(Screen.Setup))
        assertTrue(LockedUi.allowsSheets(Screen.Settings))
        assertTrue(LockedUi.allowsSheets(Screen.Pending))

        val dir = tmp.newFolder("vault")
        val repo = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")))
        repo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        repo.setInitialPasswordInOnboarding("long-enough-pass")
        repo.lock()
        try {
            repo.clearPasswordWithOldPassword("long-enough-pass")
            fail("锁着清密码必须被拒绝")
        } catch (_: IllegalStateException) {
        }
        assertTrue(repo.hasPassword())
        assertFalse(repo.passwordClearedExplicitly())
    }

    // ---------- F4：选文件不能永不上锁；多 Activity 交错、转屏不误锁 ----------

    @Test
    fun f4_filePickerGetsABoundedGraceNotAnEternity() {
        val auto = controller(AutoLockTimeout.IMMEDIATE)
        auto.onStart()
        auto.setPicking(true)
        auto.onStop(changingConfigurations = false)
        now += 30_000L
        assertFalse("正常选文件的时间内不锁", auto.check())
        now += 2 * 3600 * 1000L
        assertTrue("选择器里挂两小时回来必须锁", auto.onStart())
    }

    @Test
    fun f4_secondActivityAndRotationDoNotStartTheBackgroundClock() {
        val auto = controller(AutoLockTimeout.IMMEDIATE)
        auto.onStart() // #1
        auto.onStart() // 深链拉起 #2：新的先 onStart
        auto.onStop(changingConfigurations = false) // #1 后 onStop
        assertFalse(auto.inBackground)
        assertFalse(auto.check())
        auto.onStop(changingConfigurations = true) // 转屏
        assertFalse("转屏空档内不锁", auto.check())
        assertFalse(auto.onStart())
        auto.onStop(changingConfigurations = false) // 真退到后台
        assertTrue(auto.check())
    }

    // ---------- F5：锁库清剪贴板、清界面；401 在所有网关与同步路径上都算解绑 ----------

    @Test
    fun f5_lockWipesSensitiveClipboard() {
        val clip = ClipGuard()
        val gen = clip.onCopied()
        assertTrue("锁库时还没过 30 秒的敏感值要清掉", clip.onLock())
        assertFalse("清过了，30 秒定时器不再重复清", clip.onTimer(gen))
        assertFalse(clip.onLock())
    }

    @Test
    fun f5_lockScrubsEverythingThatNeedsAnUnlockedVault() {
        val open = UiState(
            screen = Screen.Settings,
            items = listOf(VaultItem(id = "1", name = "github", secret = "gh")),
            openItemId = "1",
            editingId = "1",
            pairCode = "123456",
            pairCodeExpiresAt = 99,
            pairCodeRole = "approver",
            joinLinkUrl = "https://gw/join/abc",
            vaultImportPrompt = true,
            leases = listOf(ActiveLease(id = "l1", deviceId = "d", item = "K")),
            legacyRecoveryCodeRevealed = "CODE",
        )
        val locked = scrubForLock(open)
        assertTrue(locked.items.isEmpty())
        assertNull(locked.openItemId)
        assertNull(locked.editingId)
        assertEquals("", locked.pairCode)
        assertEquals("", locked.pairCodeRole)
        assertEquals("", locked.joinLinkUrl)
        assertFalse(locked.vaultImportPrompt)
        assertTrue(locked.leases.isEmpty())
        assertEquals("", locked.legacyRecoveryCodeRevealed)
    }

    @Test
    fun f5_unauthorizedOnVaultSyncIsTreatedAsUnbind() {
        try {
            BrokerClient.parseVaultPull(401, UNAUTHORIZED_BODY)
            fail("401 必须抛出")
        } catch (e: BrokerHttpException) {
            assertTrue(e.unauthorized)
        }
        val dir = tmp.newFolder("phone")
        val repo = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")))
        repo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        val revoked = object : VaultRemote {
            override fun fetch(sinceRev: Long?): VaultPull = BrokerClient.parseVaultPull(401, UNAUTHORIZED_BODY)
            override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush = BrokerClient.parseVaultPush(401, UNAUTHORIZED_BODY)
        }
        val result = VaultSyncer(repo).pull("gw", revoked)
        assertEquals(SyncResult.Unauthorized, result)
        val latch = RemoteLockLatch()
        assertTrue(latch.onSync("gw", result))
        assertFalse("同一次解绑只锁一次", latch.onPendingFetch("gw", BrokerHttpException(401, UNAUTHORIZED_BODY)))
        assertTrue("其它网关的解绑同样锁", latch.onPendingFetch("other-gw", BrokerHttpException(401, UNAUTHORIZED_BODY)))
    }

    // ---------- F6：深睡里也有到点检查，不靠回前台 ----------

    @Test
    fun f6_backgroundCheckFiresOnRealElapsedTimeWithoutReturningToForeground() {
        val auto = controller(AutoLockTimeout.ONE_MINUTE)
        auto.onStart()
        auto.onStop(changingConfigurations = false)
        assertEquals(60_000L, auto.nextCheckIn())
        assertEquals("要约一个能在深睡里叫醒手机的闹钟", now + 60_000L, auto.wakeAt())
        now += 8 * 3600 * 1000L // 深睡 8 小时，闹钟把进程叫醒
        assertTrue(auto.check())
        assertNull(controller(AutoLockTimeout.NEVER).apply { onStart(); onStop(false) }.nextCheckIn())
    }

    // ---------- F7：点通知先按真实时间补锁，再决定去哪 ----------

    @Test
    fun f7_notificationEntryKnowsTheVaultIsOverdueBeforeOnStart() {
        val auto = controller(AutoLockTimeout.FIVE_MINUTES)
        auto.onStart()
        auto.onStop(changingConfigurations = false)
        now += 4 * 60_000L
        assertFalse(auto.dueNow())
        now += 2 * 60_000L
        assertTrue("onNewIntent 先于 onStart：此时就该知道已超时", auto.dueNow())
        assertTrue("dueNow 只是问，不改状态", auto.inBackground)
        auto.onStart()
        assertFalse(auto.dueNow())
    }

    // ---------- F8：配对码 / 加入链接走同一套敏感剪贴板 ----------

    @Test
    fun f8_newerCopyIsNotWipedByAnOlderTimerButLockStillWipesIt() {
        val clip = ClipGuard()
        val password = clip.onCopied()
        val pairCode = clip.onCopied()
        assertFalse("旧的 30 秒定时器不清后来复制的配对码", clip.onTimer(password))
        assertTrue("锁库照样清", clip.onLock())
        assertFalse(clip.onTimer(pairCode))
    }

    private companion object {
        const val UNAUTHORIZED_BODY = """{"status":"unauthorized"}"""
    }
}
