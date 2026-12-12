package io.github.cyancity.easyunlocker.data

import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.File
import java.io.IOException

class AutoLockTest {
    @get:Rule
    val tmp = TemporaryFolder()

    private class FakeKeyWrap : VaultKeyWrap {
        var wrapped: ByteArray? = null
        override fun hasWrap(): Boolean = wrapped != null
        override fun wrap(vaultKey: ByteArray) {
            wrapped = vaultKey.copyOf()
        }
        override fun unwrap(): ByteArray = wrapped?.copyOf() ?: error("no wrap")
    }

    private class FixedRemote(private val blob: String) : VaultRemote {
        override fun fetch(sinceRev: Long?): VaultPull = VaultPull.Fetched(blob, "", 2L)
        override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush = error("must not upload")
    }

    private fun repoAt(dir: File) = VaultRepository(dir, null, FakeKeyWrap(), PasswordWrap(File(dir, "password.wrap")))

    @Test
    fun defaultIsUntilAppClosedAndKeysRoundTrip() {
        assertEquals(AutoLockTimeout.NEVER, AutoLockTimeout.DEFAULT)
        // 没主动选过的老用户：SharedPreferences 里没有 auto_lock，升级后读到新默认。
        assertEquals(AutoLockTimeout.NEVER, AutoLockTimeout.fromKey(null))
        assertEquals(AutoLockTimeout.DEFAULT, AutoLockTimeout.fromKey("garbage"))
        // 主动选过的原样保留，包括旧默认 5 分钟。
        assertEquals(AutoLockTimeout.FIVE_MINUTES, AutoLockTimeout.fromKey("5m"))
        AutoLockTimeout.entries.forEach { assertEquals(it, AutoLockTimeout.fromKey(it.key)) }
        // 已存的 key 一个都不能改。
        assertEquals(
            listOf("immediate", "1m", "5m", "15m", "never"),
            AutoLockTimeout.entries.map { it.key },
        )
        assertEquals(
            listOf("立即", "1 分钟", "5 分钟", "15 分钟", "直到关闭 App"),
            AutoLockTimeout.entries.map { it.label },
        )
        assertEquals(AutoLockTimeout.entries.map { it.label }, AutoLockTimeout.entries.map { it.summary })
    }

    @Test
    fun eachTimedOptionLocksExactlyAtItsLimit() {
        val limits = mapOf(
            AutoLockTimeout.ONE_MINUTE to 60_000L,
            AutoLockTimeout.FIVE_MINUTES to 300_000L,
            AutoLockTimeout.FIFTEEN_MINUTES to 900_000L,
        )
        limits.forEach { (timeout, limit) ->
            val early = AutoLockTimer().apply { onBackground(10_000L) }
            assertEquals(timeout.name, limit, early.remaining(10_000L, timeout))
            assertFalse(timeout.name, early.isExpired(10_000L + limit - 1, timeout))
            assertFalse("回来时还没到时间，不用重新解锁", early.onForeground(10_000L + limit - 1, timeout))

            val late = AutoLockTimer().apply { onBackground(10_000L) }
            assertTrue(timeout.name, late.isExpired(10_000L + limit, timeout))
            assertTrue(timeout.name, late.onForeground(10_000L + limit, timeout))
        }
    }

    @Test
    fun immediateLocksTheMomentTheAppLeaves() {
        val timer = AutoLockTimer().apply { onBackground(5_000L) }
        assertEquals(0L, timer.remaining(5_000L, AutoLockTimeout.IMMEDIATE))
        assertTrue(timer.isExpired(5_000L, AutoLockTimeout.IMMEDIATE))
    }

    @Test
    fun neverKeepsUnlockedWhileTheProcessLives() {
        val timer = AutoLockTimer().apply { onBackground(0L) }
        val aYearLater = 365L * 24 * 3600 * 1000
        assertNull(timer.remaining(aYearLater, AutoLockTimeout.NEVER))
        assertFalse(timer.isExpired(aYearLater, AutoLockTimeout.NEVER))
        assertFalse(timer.onForeground(aYearLater, AutoLockTimeout.NEVER))
        assertEquals("关掉 App 才会上锁，已屏蔽截屏", AutoLockTimeout.NEVER.detailFooter)
    }

    @Test
    fun foregroundNeverCountsAsExpiredAndResetsTheClock() {
        val timer = AutoLockTimer()
        assertFalse(timer.isExpired(Long.MAX_VALUE, AutoLockTimeout.IMMEDIATE))
        timer.onBackground(0L)
        timer.onForeground(30_000L, AutoLockTimeout.ONE_MINUTE)
        assertFalse(timer.inBackground)
        assertFalse(timer.isExpired(10_000_000L, AutoLockTimeout.ONE_MINUTE))
        timer.onBackground(100_000L)
        assertFalse(timer.isExpired(159_999L, AutoLockTimeout.ONE_MINUTE))
    }

    @Test
    fun repeatedBackgroundDoesNotRestartTheCountdown() {
        val timer = AutoLockTimer().apply { onBackground(0L) }
        timer.onBackground(50_000L)
        assertTrue(timer.isExpired(60_000L, AutoLockTimeout.ONE_MINUTE))
    }

    @Test
    fun clockGoingBackwardsFailsClosed() {
        val timer = AutoLockTimer().apply { onBackground(100_000L) }
        assertTrue(timer.isExpired(50_000L, AutoLockTimeout.FIFTEEN_MINUTES))
    }

    @Test
    fun detailHintFollowsTheSetting() {
        assertEquals("切到后台立即上锁", AutoLockTimeout.IMMEDIATE.hint)
        assertEquals("切到后台 1 分钟后上锁", AutoLockTimeout.ONE_MINUTE.hint)
        assertEquals("切到后台 5 分钟后上锁", AutoLockTimeout.FIVE_MINUTES.hint)
        assertEquals("切到后台 15 分钟后上锁", AutoLockTimeout.FIFTEEN_MINUTES.hint)
        assertEquals("切到后台 5 分钟后上锁 · 已屏蔽截屏", AutoLockTimeout.FIVE_MINUTES.detailFooter)
    }

    @Test
    fun processRestartAlwaysNeedsUnlockEvenWithNever() {
        val dir = tmp.newFolder("vault")
        val running = repoAt(dir)
        running.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        running.add("github", "gh-1")
        assertTrue(running.isUnlocked())

        // 新进程 = 新的仓库对象和新的计时器：磁盘上只有密文，没有任何「还开着」的痕迹。
        val restarted = repoAt(dir)
        assertTrue(restarted.exists())
        assertFalse(restarted.isUnlocked())
        assertTrue(restarted.items().isEmpty())
        assertFalse(AutoLockTimer().inBackground)
        assertTrue(dir.listFiles().orEmpty().none { it.readBytes().toString(Charsets.UTF_8).contains("gh-1") })
    }

    @Test
    fun manualLockIgnoresOpenSheetsAndAutoLockWaitsForThem() {
        val dir = tmp.newFolder("vault")
        val repo = repoAt(dir)
        repo.create(VaultCrypto.newRecoveryCode(), sealBiometric = false)
        var now = 0L
        val auto = AutoLockController { now }.apply { timeout = AutoLockTimeout.ONE_MINUTE }
        auto.onStart()
        auto.hold()
        auto.onStop(changingConfigurations = false)

        // 自动上锁：弹层开着先不锁，后台松手时如果早已超时才补锁。
        now = 61_000L
        assertFalse(auto.check())
        assertTrue(auto.release())

        // 手动锁上：不管谁持着，当场放手并锁库。
        auto.hold()
        auto.hold()
        auto.clearHolds()
        assertFalse(auto.held)
        repo.lock()
        assertFalse(repo.isUnlocked())
        assertTrue(repo.items().isEmpty())
    }

    @Test
    fun remoteRekeyLocksOnceThenAllowsReunlock() {
        val code = VaultCrypto.newRecoveryCode()
        val phone = repoAt(tmp.newFolder("phone")).also { it.create(code, sealBiometric = false) }
        val rekeyed = repoAt(tmp.newFolder("desk")).also { it.create(VaultCrypto.newRecoveryCode(), sealBiometric = false) }
        val result = VaultSyncer(phone).pull("gw", FixedRemote(String(rekeyed.exportBytes(), Charsets.UTF_8)))
        assertEquals(SyncResult.Rejected, result)

        val latch = RemoteLockLatch()
        assertTrue("换密钥第一次出现：锁", latch.onSync("gw", result))
        phone.lock()
        assertFalse(phone.isUnlocked())

        phone.unlock(code)
        assertFalse("重新解锁后同一信号不再锁，否则库永远打不开", latch.onSync("gw", SyncResult.Rejected))
        assertFalse(latch.onSync("gw", SyncResult.UpToDate))
        assertTrue("恢复正常后再换一次密钥，照样锁", latch.onSync("gw", SyncResult.Rejected))
        assertFalse(latch.onSync("gw", SyncResult.Failed("offline")))
    }

    @Test
    fun remoteUnbindLocksOnceAndOnlyOn401() {
        val latch = RemoteLockLatch()
        assertFalse(latch.onPendingFetch("gw", IOException("offline")))
        assertFalse(latch.onPendingFetch("gw", BrokerHttpException(500, "boom")))
        val unauthorized = """{"status":"unauthorized"}"""
        assertTrue(latch.onPendingFetch("gw", BrokerHttpException(401, unauthorized)))
        assertFalse(latch.onPendingFetch("gw", BrokerHttpException(401, unauthorized)))
        assertTrue("另一台网关的解绑各算各的", latch.onPendingFetch("other", BrokerHttpException(401, unauthorized)))
        assertFalse(latch.onPendingFetch("gw", null))
        assertTrue(latch.onPendingFetch("gw", BrokerHttpException(401, unauthorized)))
    }
}
