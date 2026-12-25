package io.github.cyancity.easyunlocker.data

import java.io.File
import java.io.RandomAccessFile

data class LegacyRecoveryStatus(
    val externalFiles: List<File> = emptyList(),
    val internalFiles: List<File> = emptyList(),
) {
    val hasLegacyFiles: Boolean get() = externalFiles.isNotEmpty() || internalFiles.isNotEmpty()
    val displayPaths: List<String> get() = (externalFiles + internalFiles).map { it.path }
}

data class RecoveryCleanupResult(
    val removedExternal: Boolean = false,
    val removedInternal: Boolean = false,
    val failedPaths: List<String> = emptyList(),
    /** 存在但不属于当前库（内容核对不通过）因而没有删除的文件路径。 */
    val foreignPaths: List<String> = emptyList(),
) {
    val removedAny: Boolean get() = removedExternal || removedInternal
}

/**
 * 逐一核对旧明文恢复码文件后的结果：
 * - [code] 是能解开当前库的那条恢复码（没有则为空串）；
 * - [verifiedPaths] 是内容匹配且能解当前库的文件；
 * - [foreignPaths] 是存在但解不开当前库、不属于当前库的文件。
 * toString 只给路径与数量，避免日志意外带出恢复码明文。
 */
class LegacyRecoveryVerificationResult internal constructor(
    val code: String,
    val verifiedPaths: List<String>,
    val foreignPaths: List<String>,
) {
    val hasLegacyFiles: Boolean get() = verifiedPaths.isNotEmpty() || foreignPaths.isNotEmpty()
    val hasVerifiedCode: Boolean get() = code.isNotEmpty()
    val hasForeignFiles: Boolean get() = foreignPaths.isNotEmpty()
    val allPaths: List<String> get() = verifiedPaths + foreignPaths

    override fun toString(): String =
        "LegacyRecoveryVerificationResult(verified=${verifiedPaths.size}, foreign=${foreignPaths.size})"
}

enum class LegacyRecoveryAccess {
    /** 已解锁、没密码也没可用系统锁屏：没有可用的验身方式，维持直接放行并显示无锁屏说明。 */
    ALLOW_DIRECT,
    /** 已解锁且已有密码：必须先验旧密码或强指纹（一次性凭证），不再因为“已解锁”就放行。 */
    REQUIRE_OLD_PASSWORD_OR_BIOMETRIC,
    /** 已解锁且没密码：必须先过系统锁屏（device credential）认证。 */
    REQUIRE_DEVICE_CREDENTIAL,
    /** 锁着且有密码/指纹：先解锁保险库再来。 */
    REQUIRE_VAULT_UNLOCK,
    /** 锁着且没密码没指纹：走本机认证（无锁屏设备维持带说明的放行）。 */
    REQUIRE_LOCAL_AUTH,
    /** 没密码时系统锁屏状态查询报错/不明：不放行，提示稍后再试。 */
    REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED,
}

/**
 * Two-phase migration helper for legacy plaintext recovery files and explicit user-initiated export.
 *
 * Startup only inspects legacy files without deleting them; deletion happens only after the user
 * explicitly views/exports and confirms retention.
 */
object RecoveryStorage {
    const val EXTERNAL_FILENAME = "easy-unlocker-recovery.txt"
    const val LEGACY_INTERNAL_FILENAME = "recovery.txt"

    /**
     * 查看旧恢复码该走哪道验身。系统锁屏状态按三态判断：只有系统明确回答「没设锁屏」
     * （NOT_SET_UP）才允许无认证直接放行；查询报错/不明（UNKNOWN）一律不放行。
     */
    fun evaluateLegacyAccess(
        isUnlocked: Boolean,
        hasPassword: Boolean,
        canFingerprint: Boolean,
        deviceCredentialStatus: DeviceCredentialStatus = DeviceCredentialStatus.AVAILABLE,
    ): LegacyRecoveryAccess = when {
        isUnlocked && hasPassword -> LegacyRecoveryAccess.REQUIRE_OLD_PASSWORD_OR_BIOMETRIC
        isUnlocked && deviceCredentialStatus == DeviceCredentialStatus.AVAILABLE ->
            LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL
        isUnlocked && deviceCredentialStatus == DeviceCredentialStatus.UNKNOWN ->
            LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED
        isUnlocked -> LegacyRecoveryAccess.ALLOW_DIRECT
        hasPassword || canFingerprint -> LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK
        deviceCredentialStatus == DeviceCredentialStatus.UNKNOWN ->
            LegacyRecoveryAccess.REQUIRE_DEVICE_CREDENTIAL_CHECK_FAILED
        deviceCredentialStatus == DeviceCredentialStatus.NOT_SET_UP -> LegacyRecoveryAccess.ALLOW_DIRECT
        else -> LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH
    }

    /**
     * API 28-29 BiometricPrompt does not support BIOMETRIC_STRONG | DEVICE_CREDENTIAL;
     * use BIOMETRIC_WEAK | DEVICE_CREDENTIAL on API < 30 and BIOMETRIC_STRONG | DEVICE_CREDENTIAL on API 30+.
     */
    fun localAuthAuthenticatorsForSdk(
        sdkInt: Int,
        biometricStrong: Int,
        biometricWeak: Int,
        deviceCredential: Int,
    ): Int = if (sdkInt < 30) {
        biometricWeak or deviceCredential
    } else {
        biometricStrong or deviceCredential
    }

    fun inspectLegacyPlaintextFiles(internalDir: File, externalDocsDir: File?): LegacyRecoveryStatus {
        val visited = mutableSetOf<String>()
        val external = mutableListOf<File>()
        val internal = mutableListOf<File>()

        fun collect(file: File, target: MutableList<File>) {
            if (!file.exists() || !file.isFile) return
            val key = runCatching { file.canonicalPath }.getOrElse { file.absolutePath }
            if (visited.add(key)) target += file
        }

        externalDocsDir?.let { collect(File(it, EXTERNAL_FILENAME), external) }
        collect(File(internalDir, EXTERNAL_FILENAME), external)
        collect(File(internalDir, LEGACY_INTERNAL_FILENAME), internal)
        return LegacyRecoveryStatus(externalFiles = external, internalFiles = internal)
    }

    fun readLegacyPlaintextRecovery(internalDir: File, externalDocsDir: File?): String? {
        val status = inspectLegacyPlaintextFiles(internalDir, externalDocsDir)
        for (file in status.externalFiles + status.internalFiles) {
            val text = runCatching { file.readText().trim() }.getOrNull()
            if (!text.isNullOrEmpty()) return text
        }
        return null
    }

    /** 清零并删除单个旧明文恢复码文件；返回是否已删除（权限不足时文件留下并返回 false）。 */
    fun wipeAndDeleteLegacyFile(file: File): Boolean {
        if (!file.exists() || !file.isFile) return false
        runCatching {
            val len = file.length().coerceAtLeast(64L).coerceAtMost(1024L * 1024L).toInt()
            RandomAccessFile(file, "rw").use { raf ->
                raf.seek(0L)
                raf.write(ByteArray(len))
                raf.fd.sync()
            }
        }
        val deleted = runCatching { file.delete() }.getOrDefault(false)
        return deleted || !file.exists()
    }

    fun purgeLegacyPlaintextFiles(internalDir: File, externalDocsDir: File?): RecoveryCleanupResult {
        val status = inspectLegacyPlaintextFiles(internalDir, externalDocsDir)
        var removedExternal = false
        var removedInternal = false
        val failed = mutableListOf<String>()

        fun wipeAndDelete(file: File): Boolean {
            if (!file.exists() || !file.isFile) return false
            val deleted = wipeAndDeleteLegacyFile(file)
            if (!deleted && file.exists()) {
                failed += file.path
                return false
            }
            return deleted
        }

        status.externalFiles.forEach { if (wipeAndDelete(it)) removedExternal = true }
        status.internalFiles.forEach { if (wipeAndDelete(it)) removedInternal = true }
        return RecoveryCleanupResult(
            removedExternal = removedExternal,
            removedInternal = removedInternal,
            failedPaths = failed,
        )
    }

    fun formatExportContent(recoveryCode: String): String = recoveryCode.trim() + "\n"
}
