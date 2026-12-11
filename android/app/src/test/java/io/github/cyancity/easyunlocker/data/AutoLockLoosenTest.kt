package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** 自动上锁「改宽松」的判断：只有往更久、往永不改才要先按指纹。 */
class AutoLockLoosenTest {
    @Test fun looserMeansLongerAndNeverIsLoosest() {
        assertTrue(AutoLockTimeout.ONE_MINUTE.isLooserThan(AutoLockTimeout.IMMEDIATE))
        assertTrue(AutoLockTimeout.FIFTEEN_MINUTES.isLooserThan(AutoLockTimeout.FIVE_MINUTES))
        assertTrue(AutoLockTimeout.NEVER.isLooserThan(AutoLockTimeout.FIFTEEN_MINUTES))
        assertFalse(AutoLockTimeout.IMMEDIATE.isLooserThan(AutoLockTimeout.NEVER))
        assertFalse(AutoLockTimeout.FIVE_MINUTES.isLooserThan(AutoLockTimeout.FIVE_MINUTES))
        assertFalse(AutoLockTimeout.NEVER.isLooserThan(AutoLockTimeout.NEVER))
    }
}
