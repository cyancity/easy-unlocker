package io.github.cyancity.easyunlocker.data

import android.content.Context
import android.os.Environment
import io.github.cyancity.easyunlocker.crypto.KeystoreWrap
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultFile
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.nio.channels.FileChannel
import java.nio.file.StandardOpenOption
import java.security.MessageDigest
import java.util.UUID

/** 已解锁时原子读出的密文原文与换库令牌（同一把 repo 锁里取出，用于上传前比对代次）。 */
data class VaultExport(val blob: String, val wrap: String, val replaceToken: String)

const val VAULT_FILE_CORRUPTED = "密码库文件损坏"
const val RECOVERY_OR_CORRUPT_MESSAGE = "恢复码不对，或密码库文件已损坏"
const val IMPORT_RECOVERY_OR_CORRUPT_MESSAGE = "恢复码不对，或备份文件已损坏"
const val WRAP_UNLOCK_MISMATCH_MESSAGE = "这个密码或指纹打不开当前密码库，请改用恢复码解锁"
const val VAULT_ALREADY_EXISTS_MESSAGE = "密码库已存在，不能覆盖新建"
const val IMPORT_COMMITTED_MESSAGE = "已导入，请用新库的恢复码重新解锁"
const val CREATE_COMMITTED_MESSAGE = "已创建，请用新库的恢复码重新解锁"

/** 库文件空了、截断、坏 JSON 或解不开时使用；界面必须提示“密码库文件损坏”，不能提示“恢复码不对”。 */
class VaultFileCorruptedException : IllegalStateException(VAULT_FILE_CORRUPTED)

/** 新库已经改名落盘，但提交后的收尾步骤失败；此时内存已锁，提示用户用新库恢复码重新解锁。 */
open class VaultCommittedException(message: String, cause: Throwable? = null) : IllegalStateException(message, cause)

class VaultImportCommittedException(cause: Throwable? = null) :
    VaultCommittedException(IMPORT_COMMITTED_MESSAGE, cause)

enum class PasswordOsAuthKind {
    /** 强生物识别（BIOMETRIC_STRONG）：可用于首次设置、更换或清除解锁密码。 */
    STRONG_BIOMETRIC,
    /** 系统锁屏凭证（PIN/图案/锁屏密码）：仅允许用于无密码时的首次设置，绝不能用于更换或清除已有密码。 */
    DEVICE_CREDENTIAL,
}

/**
 * 由 [VaultRepository.issuePasswordOsAuthChallenge] 颁发的一次性认证挑战句柄。
 *
 * 绑定具体的 [repo] 实例、认证类型与 [epoch]（解锁代次）：
 * - 外部无法伪造构造；
 * - 中途任何一次锁库（哪怕随后重新解锁）都会递增 epoch，旧挑战立刻作废；
 * - 成功或取消后立即标记 consumed，不可重放。
 */
class PasswordOsAuthChallenge internal constructor(
    internal val repo: VaultRepository,
    internal val kind: PasswordOsAuthKind,
    internal val epoch: Long,
) {
    @Volatile
    internal var consumed: Boolean = false
}

/** 查看/清理旧明文恢复码前的验身方式；仅由仓库按当前库状态颁发。 */
enum class LegacyRecoveryVaultAuthKind {
    /** 已解锁且有密码：验旧密码。 */
    OLD_PASSWORD,
    /** 已解锁且有密码：验强指纹（BIOMETRIC_STRONG）。 */
    STRONG_BIOMETRIC,
    /** 已解锁且没密码：验系统锁屏凭证。 */
    DEVICE_CREDENTIAL,
    /** 锁着且没密码没指纹：本机认证（生物识别或系统锁屏；无锁屏设备走维持现状的提示路径）。 */
    LOCAL_AUTH,
}

/**
 * 由 [VaultRepository.issueLegacyRecoveryChallenge] 颁发的一次性凭证。
 * 绑定仓库实例、验身类型与 [epoch]（解锁代次）：外部伪造不了，成功/失败/取消即 consumed 不可重放，锁库作废。
 */
class LegacyRecoveryChallenge internal constructor(
    internal val repo: VaultRepository,
    internal val kind: LegacyRecoveryVaultAuthKind,
    internal val epoch: Long,
) {
    @Volatile
    internal var consumed: Boolean = false
}

class VaultRepository internal constructor(
    private val filesDir: File,
    private val externalDocsDir: File?,
    private val wrap: VaultKeyWrap,
    private val passwordWrap: PasswordWrap,
    private val now: () -> Long = System::currentTimeMillis,
) {
    constructor(context: Context) : this(
        filesDir = context.filesDir,
        externalDocsDir = context.getExternalFilesDir(Environment.DIRECTORY_DOCUMENTS),
        wrap = KeystoreWrap(File(context.filesDir, "vault.wrap")),
        passwordWrap = PasswordWrap(File(context.filesDir, "password.wrap")),
    )

    private val file get() = File(filesDir, "vault.eu1")
    // 主线程（UI）与 bg 线程都会读，加 volatile 保证可见性。
    @Volatile
    private var key: ByteArray? = null

    @Volatile
    private var cache: VaultPlaintext? = null

    /** 本次进程里用户主动清过解锁密码：同步时才把网关上的 password.wrap 也清掉。 */
    @Volatile
    private var passwordClearedHere = false

    /**
     * 新建或导入换库时换成新的随机令牌。VaultSyncer 看到令牌变了就丢掉旧版本号和
     * 「上次推过」缓存，下次同步先拉取核对，避免拿旧 rev 把网关上另一份库直接盖掉。
     * 导出时与密文在同一把锁里一起取出；解锁同一个库不变。
     */
    @Volatile
    private var vaultReplaceToken: String = UUID.randomUUID().toString()

    fun vaultReplaceToken(): String = vaultReplaceToken

    /** 解锁代次：每次锁库或重新开库都会递增，所有此前颁发的密码变更认证句柄立即作废。 */
    @Volatile
    private var unlockEpoch = 0L

    /** 仅在刚建库、刚用恢复码导入或刚用恢复码解锁无密码库时允许一次 onboarding 设密码；锁库/跳过/设完立即撤回。 */
    @Volatile
    private var onboardingPasswordAllowed = false

    private val markerFile: File get() = File(filesDir, IMPORT_MARKER_NAME)

    @Volatile
    private var recoveredImportCommittedFlag = false

    /** 当前内存里的钥匙是不是靠恢复码打开的；只用于判定「旧密码包钥匙与当前库不同」时允许重设密码。 */
    @Volatile
    private var unlockedViaRecovery = false

    /** 坏标记被隔离后无法确认旧密码包是否属于当前库：重设/清除密码前不外传密码包。 */
    @Volatile
    private var exportWrapBlocked = false

    init {
        cleanupStaleVaultAndMarkerTemps()
        recoverImportMarkerOnStartup()
    }

    fun exists(): Boolean = file.exists()

    /** 启动恢复时发现上次导入/新建已经提交：一次性返回 true，供 ViewModel 补网关待确认标记。 */
    @Synchronized
    fun consumeRecoveredImportCommitted(): Boolean {
        val value = recoveredImportCommittedFlag
        recoveredImportCommittedFlag = false
        return value
    }
    fun canFingerprint(): Boolean = wrap.hasWrap()

    /**
     * Ensures the Keystore wrap key exists before launching BiometricPrompt,
     * so the hardware authentication token timestamp is guaranteed >= key creation time.
     */
    fun prepareBiometricKey() {
        runCatching { wrap.prepareKey() }
    }

    /**
     * Explicitly seals the in-memory vault key into Keystore-backed vault.wrap.
     * Never swallows failures: returns Sealed only after wrapFile exists on disk.
     */
    @Synchronized
    fun sealBiometricWrap(): BiometricSealOutcome {
        val k = key ?: return BiometricSealOutcome.Failed(IllegalStateException("保险库已上锁，请先解锁"))
        return try {
            wrap.wrap(k)
            if (wrap.hasWrap()) {
                BiometricSealOutcome.Sealed
            } else {
                BiometricSealOutcome.Failed(IllegalStateException("指纹封存文件未写入"))
            }
        } catch (e: Throwable) {
            BiometricSealOutcome.Failed(e)
        }
    }

    fun inspectLegacyRecoveryFiles(): LegacyRecoveryStatus =
        RecoveryStorage.inspectLegacyPlaintextFiles(filesDir, externalDocsDir)

    /** 单测钩子：锁外计算新密码包（Argon2id）之前被调，用来复现算到一半取消/锁库。 */
    internal var wrapComputeGateForTest: (() -> Unit)? = null
    /** 单测钩子：新包已算好、回锁内提交之前被调（不持仓库锁），用来复现「算完还没提交时取消/锁库」。 */
    internal var preparedWrapGateForTest: (() -> Unit)? = null

    /** 单测钩子：造新库同目录临时文件；可抛错模拟临时文件建不出来。 */
    internal var createVaultStagingFileForTest: ((File) -> File)? = null
    /** 单测钩子：写新库临时文件（默认 write + flush + fd.sync）；可写一半抛错。 */
    internal var writeStagedVaultForTest: ((File, ByteArray) -> Unit)? = null
    /** 单测钩子：临时新库 fsync 完、校验/改名之前被调；可损坏临时文件模拟坏临时文件。 */
    internal var afterWriteStagedVaultForTest: ((File) -> Unit)? = null
    /** 单测钩子：新库临时文件校验通过后调；可抛错模拟改名失败前的错误。 */
    internal var beforeVaultReplaceForTest: (() -> Unit)? = null
    /** 单测钩子：替换新库（默认 tmp.renameTo(target)）；返回 false 模拟改名失败。 */
    internal var renameVaultForTest: ((File, File) -> Boolean)? = null
    /** 单测钩子：目录 fsync；可抛错，仓库按约定吞掉不影响已改名的库。 */
    internal var syncVaultDirectoryForTest: ((File) -> Unit)? = null
    /** 单测钩子：写导入标记（stage = pending / committed）之前被调；可抛错模拟标记写失败。 */
    internal var beforeImportMarkerWriteForTest: ((String) -> Unit)? = null
    /** 单测钩子：删导入标记（默认 file.delete）；返回 false 或删完仍存在都算删不掉。 */
    internal var deleteImportMarkerForTest: ((File) -> Boolean)? = null
    /** 单测钩子：读导入标记（默认 readText）；抛异常模拟读不出，返回坏内容模拟内容损坏。 */
    internal var readImportMarkerForTest: ((File) -> String)? = null
    /** 单测钩子：隔离坏标记（默认 markerFile.renameTo(target)）；返回 false 模拟隔离失败。 */
    internal var quarantineImportMarkerForTest: ((File, File) -> Boolean)? = null
    /** 单测钩子：打开/导入库实际解密之前被调；可抛 OutOfMemoryError 验证 OOM 不被报成文件损坏。 */
    internal var beforeVaultDecryptForTest: (() -> Unit)? = null

    private sealed interface MarkerLoad {
        data object Absent : MarkerLoad
        data class Valid(val marker: ImportMarker) : MarkerLoad
        /** 文件读得到但内容坏了：改名隔离。 */
        data class Corrupt(val error: Throwable) : MarkerLoad
        /** 文件读不出：可能是有效的 committed 标记，保留不动，下次再试。 */
        data class Unreadable(val error: Throwable) : MarkerLoad
    }

    /** 当前盘上 vault.eu1 的只读校验材料（一次性解析，多份旧文件逐份核对时复用）。 */
    private class RecoveryVerifyTarget(
        val salt: ByteArray,
        val ops: Int,
        val memKiB: Int,
        val nonce: ByteArray,
        val ciphertext: ByteArray,
    )

    private fun loadRecoveryVerifyTarget(): RecoveryVerifyTarget? {
        if (!file.exists()) return null
        val parsed = runCatching { readFile() }.getOrNull() ?: return null
        return runCatching {
            RecoveryVerifyTarget(
                salt = VaultCrypto.unb64(parsed.salt),
                ops = parsed.ops,
                memKiB = parsed.memKiB,
                nonce = VaultCrypto.unb64(parsed.nonce),
                ciphertext = VaultCrypto.unb64(parsed.ciphertext),
            )
        }.getOrNull()
    }

    /** 用当前库文件自己的盐和参数派生后实际解密；派生钥匙与明文用完清零，只读。 */
    private fun codeUnlocksVault(target: RecoveryVerifyTarget, code: String): Boolean {
        val recovery = try {
            VaultCrypto.normalizeRecovery(code)
        } catch (e: Exception) {
            return false
        }
        val derived = try {
            VaultCrypto.deriveKey(recovery, target.salt, target.ops, target.memKiB)
        } catch (e: Exception) {
            return false
        } finally {
            recovery.fill(0)
        }
        return try {
            val plain = VaultCrypto.decryptVault(derived, target.nonce, target.ciphertext)
            plain.fill(0)
            true
        } catch (e: Exception) {
            false
        } finally {
            derived.fill(0)
        }
    }

    /**
     * 只读校验：这份恢复码能不能解开当前盘上的 vault.eu1（用库文件自己的盐、参数派生后实际解密）。
     * 用于核对旧恢复码确实属于当前库，不写任何文件、不改库状态；
     * 库文件不存在、格式不对或解不开都返回 false。Argon2id 耗时，别在主线程调。派生钥匙与明文用完清零。
     */
    fun verifyRecoveryCodeForCurrentVault(code: String): Boolean {
        val target = loadRecoveryVerifyTarget() ?: return false
        return codeUnlocksVault(target, code)
    }

    /**
     * 颁发查看旧明文恢复码用的一次性验身凭证。类型必须与当前库状态匹配，伪造不了也跨不过锁库：
     * - OLD_PASSWORD / STRONG_BIOMETRIC：已解锁且有密码；
     * - DEVICE_CREDENTIAL：已解锁且没密码；
     * - LOCAL_AUTH：锁着且没密码没指纹。
     */
    @Synchronized
    fun issueLegacyRecoveryChallenge(kind: LegacyRecoveryVaultAuthKind): LegacyRecoveryChallenge {
        val unlocked = key != null
        val hasPassword = passwordWrap.hasWrap()
        val allowed = when (kind) {
            LegacyRecoveryVaultAuthKind.OLD_PASSWORD,
            LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC -> unlocked && hasPassword
            LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL -> unlocked && !hasPassword
            LegacyRecoveryVaultAuthKind.LOCAL_AUTH -> !unlocked && !hasPassword && !wrap.hasWrap()
        }
        check(allowed) { "当前状态不能使用这种验证方式" }
        return LegacyRecoveryChallenge(repo = this, kind = kind, epoch = unlockEpoch)
    }

    private fun requireLegacyChallengeLocked(challenge: LegacyRecoveryChallenge, kind: LegacyRecoveryVaultAuthKind) {
        check(challenge.repo === this && !challenge.consumed && challenge.epoch == unlockEpoch) {
            "身份验证已失效，请重新验证"
        }
        check(challenge.kind == kind) { "当前状态不能使用这种验证方式" }
    }

    /**
     * 验旧密码消费一次性凭证（用于已解锁时查看旧恢复码）。Argon2id 在锁外跑；
     * 凭证在本次尝试开始时就标记 consumed，输错也作废不可重放。返回 true 才算验过。
     */
    fun verifyLegacyRecoveryWithOldPassword(challenge: LegacyRecoveryChallenge, oldPassword: String): Boolean {
        val startEpoch = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            requireLegacyChallengeLocked(challenge, LegacyRecoveryVaultAuthKind.OLD_PASSWORD)
            check(passwordWrap.hasWrap()) { "当前未设置解锁密码" }
            challenge.consumed = true
            unlockEpoch
        }
        if (oldPassword.isEmpty()) return false
        val unwrapped = try {
            passwordWrap.unwrap(oldPassword)
        } catch (e: Exception) {
            return false
        }
        return try {
            synchronized(this) {
                val k = key ?: return false
                if (unlockEpoch != startEpoch) return false
                java.security.MessageDigest.isEqual(unwrapped, k)
            }
        } finally {
            unwrapped.fill(0)
        }
    }

    /**
     * 消费系统认证（强指纹 / 系统锁屏 / 锁着时的本机认证）换来的一次性凭证。
     * 不信任外部 via 字符串：解锁代次、仓库实例与认证类型都在这里核对，且必须与当前库状态一致。
     * 锁着且没密码没指纹的老路径在系统没有可用认证时会以 [systemAuthPassed] = false 走“维持现状”；
     * 其余类型必须系统认证真的通过。无论成败凭证都立即作废。
     */
    @Synchronized
    fun consumeLegacyRecoveryChallenge(
        challenge: LegacyRecoveryChallenge,
        kind: LegacyRecoveryVaultAuthKind,
        systemAuthPassed: Boolean = true,
    ): Boolean {
        requireLegacyChallengeLocked(challenge, kind)
        challenge.consumed = true
        val unlocked = key != null
        val hasPassword = passwordWrap.hasWrap()
        val stateOk = when (kind) {
            LegacyRecoveryVaultAuthKind.OLD_PASSWORD,
            LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC -> unlocked && hasPassword
            LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL -> unlocked && !hasPassword
            LegacyRecoveryVaultAuthKind.LOCAL_AUTH -> !unlocked && !hasPassword && !wrap.hasWrap()
        }
        if (!stateOk) return false
        return when (kind) {
            LegacyRecoveryVaultAuthKind.OLD_PASSWORD,
            LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC,
            LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL -> systemAuthPassed
            LegacyRecoveryVaultAuthKind.LOCAL_AUTH -> true
        }
    }

    /**
     * 读出旧明文恢复码并逐一核对是否属于当前库，所有查看入口（旧密码/强指纹/系统锁屏/无锁屏直接放行）
     * 都只经这个方法拿恢复码：
     * - 每份文件（external 与 internal）都单独用当前库文件自己的盐和参数实际解密验证，不能只看第一份；
     * - 返回能解开当前库的那条恢复码，以及核对通过和核对不通过（不属于当前库）的文件路径；
     * - 打开/导出旧恢复码前必须用这个结果判断，解不开的文件不许显示也不许删除；
     * - 只读不写盘，不碰库状态；派生钥匙与明文用完清零。Argon2id 耗时，别在主线程调。
     */
    fun readVerifiedLegacyRecoveryForCurrentVault(): LegacyRecoveryVerificationResult {
        val status = inspectLegacyRecoveryFiles()
        if (!status.hasLegacyFiles) return LegacyRecoveryVerificationResult("", emptyList(), emptyList())
        val target = loadRecoveryVerifyTarget()
        val verifiedPaths = mutableListOf<String>()
        val foreignPaths = mutableListOf<String>()
        var verifiedCode = ""
        for (f in status.externalFiles + status.internalFiles) {
            val code = runCatching { f.readText().trim() }.getOrNull().orEmpty()
            val belongs = target != null && code.isNotEmpty() && codeUnlocksVault(target, code)
            if (belongs) {
                verifiedPaths += f.path
                if (verifiedCode.isEmpty()) verifiedCode = code
            } else {
                foreignPaths += f.path
            }
        }
        return LegacyRecoveryVerificationResult(verifiedCode, verifiedPaths, foreignPaths)
    }

    /** 仅在已通过验身与归属核对后由仓库自身给出属于当前库的旧恢复码；仓库外请走验证流程。 */
    internal fun readLegacyRecoveryAfterVerifiedAccess(): String? =
        readVerifiedLegacyRecoveryForCurrentVault().code.takeIf { it.isNotEmpty() }

    /**
     * 只读核对：盘上任一旧明文恢复码文件里是否有能解开当前 vault.eu1 的恢复码。
     * 明文不离开仓库、不写任何文件。
     */
    fun legacyRecoveryBelongsToCurrentVault(): Boolean =
        readVerifiedLegacyRecoveryForCurrentVault().hasVerifiedCode

    /**
     * 按文件逐一核对后删除旧明文恢复码：只有内容匹配且真能解开当前库的文件才清零删除；
     * 不属于当前库的文件原样保留并列入 [RecoveryCleanupResult.foreignPaths]。
     */
    fun deleteLegacyRecoveryFiles(): RecoveryCleanupResult {
        val status = inspectLegacyRecoveryFiles()
        val target = loadRecoveryVerifyTarget()
        var removedExternal = false
        var removedInternal = false
        val failed = mutableListOf<String>()
        val foreign = mutableListOf<String>()

        fun handle(file: File, external: Boolean) {
            val code = runCatching { file.readText().trim() }.getOrNull().orEmpty()
            val belongs = target != null && code.isNotEmpty() && codeUnlocksVault(target, code)
            if (!belongs) {
                foreign += file.path
                return
            }
            if (RecoveryStorage.wipeAndDeleteLegacyFile(file)) {
                if (external) removedExternal = true else removedInternal = true
            } else if (file.exists()) {
                failed += file.path
            }
        }

        status.externalFiles.forEach { handle(it, external = true) }
        status.internalFiles.forEach { handle(it, external = false) }
        return RecoveryCleanupResult(
            removedExternal = removedExternal,
            removedInternal = removedInternal,
            failedPaths = failed,
            foreignPaths = foreign,
        )
    }

    @Synchronized
    fun lock() {
        key?.fill(0)
        key = null
        cache = null
        unlockEpoch++
        onboardingPasswordAllowed = false
        unlockedViaRecovery = false
    }

    /** 持锁时的当前钥匙副本、解锁代次与 password.wrap 内容摘要：锁外算新包用，算完再回锁内核对。 */
    private data class PasswordCommitStart(
        val epoch: Long,
        val keyCopy: ByteArray,
        val wrapDigest: String?,
        val unlockedViaRecovery: Boolean,
    )

    @Synchronized
    private fun beginPasswordCommit(): PasswordCommitStart {
        val k = key ?: error("库已上锁，请先解锁")
        return PasswordCommitStart(unlockEpoch, k.copyOf(), passwordWrap.contentDigest(), unlockedViaRecovery)
    }

    /**
     * 锁外算好新包后回锁内提交：当前仍解锁、解锁代次未变、当前钥匙仍是同一把、password.wrap 没被并发改过，
     * 且 [shouldCommit] 仍成立，才把已算好的 v1 JSON 原子写入。任一校验失败都不写盘，旧 password.wrap 原样保留。
     */
    private fun commitPreparedWrapLocked(
        start: PasswordCommitStart,
        preparedContent: String,
        shouldCommit: () -> Boolean,
    ): Boolean {
        val k = key ?: error("库已上锁，请先解锁")
        check(unlockEpoch == start.epoch) { "库已上锁，请重新验证" }
        check(java.security.MessageDigest.isEqual(k, start.keyCopy)) { "库已上锁，请重新验证" }
        check(passwordWrap.contentDigest() == start.wrapDigest) { "密码包已被其他操作更新，请重试" }
        if (!shouldCommit()) return false
        passwordWrap.writeContent(preparedContent)
        passwordClearedHere = false
        onboardingPasswordAllowed = false
        exportWrapBlocked = false
        clearQuarantinedMarkers()
        return true
    }

    fun isUnlocked(): Boolean = key != null

    @Synchronized
    fun revokeOnboardingPasswordGrant() {
        onboardingPasswordAllowed = false
    }

    @Synchronized
    fun create(recoveryCode: String, sealBiometric: Boolean = true): BiometricSealOutcome {
        if (file.exists()) throw IllegalStateException(VAULT_ALREADY_EXISTS_MESSAGE)
        finalizeImportMarkerBeforeSave()
        val salt = ByteArray(16).also { java.security.SecureRandom().nextBytes(it) }
        val recovery = VaultCrypto.normalizeRecovery(recoveryCode)
        val derived = try {
            VaultCrypto.deriveKey(recovery, salt, 3, 64 * 1024)
        } finally {
            recovery.fill(0)
        }
        val fresh = VaultPlaintext(vaultId = UUID.randomUUID().toString())
        val newBytes = encodeVaultBytes(derived, salt, 3, 64 * 1024, fresh)
        val old = captureOldDigests()
        val marker = ImportMarker(
            state = MARKER_STATE_PENDING,
            oldVaultSha = old.vaultSha,
            newVaultSha = sha256Hex(newBytes),
            oldPasswordWrapSha = old.passwordWrapSha,
            oldWrapSha = old.vaultWrapSha,
        )
        val staged = try {
            stageVaultBytes(newBytes)
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        commitReplacement(staged, derived, fresh, marker, CREATE_COMMITTED_MESSAGE)
        try {
            onSaved?.invoke()
        } catch (e: Throwable) {
            lock()
            throw VaultCommittedException(CREATE_COMMITTED_MESSAGE, e)
        }
        return if (sealBiometric) sealBiometricWrap() else BiometricSealOutcome.NotAttempted
    }

    fun unlock(recoveryCode: String) {
        finalizeImportMarkerForAccess()
        val derived = unlockFromRecovery(recoveryCode)
        openWithDerived(
            derived,
            allowOnboardingIfNoPassword = true,
            wrongKeyMessage = RECOVERY_OR_CORRUPT_MESSAGE,
            unlockedViaRecovery = true,
        )
    }

    fun unlockWithFingerprint() {
        val hadWrap = wrap.hasWrap()
        finalizeImportMarkerForAccess()
        if (wrap.hasWrap()) {
            val derived = try {
                wrap.unwrap()
            } catch (e: Exception) {
                throw IllegalArgumentException(WRAP_UNLOCK_MISMATCH_MESSAGE)
            }
            openWithDerived(
                derived,
                allowOnboardingIfNoPassword = false,
                wrongKeyMessage = WRAP_UNLOCK_MISMATCH_MESSAGE,
            )
            return
        }
        if (hadWrap) throw IllegalArgumentException(WRAP_UNLOCK_MISMATCH_MESSAGE)
        error("还没有指纹封存，请用恢复码或解锁密码解锁一次")
    }

    fun hasPassword(): Boolean = passwordWrap.hasWrap()

    private fun validateNewPassword(password: String) {
        require(password.isNotBlank()) { "密码不能为空" }
        require(password.length >= VaultAuthFlow.MIN_PASSWORD_LENGTH) {
            "解锁密码至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位"
        }
    }

    /**
     * 仅限建库、恢复码导入或恢复码解锁无密码库后的引导流程设置首个解锁密码。
     * 离开引导或中途锁库即失效；已有密码时直接拒绝。
     */
    fun setInitialPasswordInOnboarding(
        password: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val start = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(onboardingPasswordAllowed && !passwordWrap.hasWrap()) {
                "当前状态不能直接设置解锁密码，请先完成身份验证"
            }
            validateNewPassword(password)
            beginPasswordCommit()
        }
        try {
            wrapComputeGateForTest?.invoke()
            // 锁外只算新包（Argon2id + AES-GCM），不碰磁盘。
            val prepared = passwordWrap.encrypt(start.keyCopy, password)
            preparedWrapGateForTest?.invoke()
            return synchronized(this) {
                check(onboardingPasswordAllowed && !passwordWrap.hasWrap()) {
                    "当前状态不能直接设置解锁密码，请先完成身份验证"
                }
                commitPreparedWrapLocked(start, prepared, shouldCommit)
            }
        } finally {
            start.keyCopy.fill(0)
        }
    }

    /**
     * 颁发一次性系统认证（强指纹 / 首次设置系统锁屏）挑战。
     * 系统锁屏仅允许用于尚未设过密码的首次设置，绝不能用于更换或清除已有密码。
     */
    @Synchronized
    fun issuePasswordOsAuthChallenge(kind: PasswordOsAuthKind): PasswordOsAuthChallenge {
        key ?: error("库已上锁，请先解锁")
        if (kind == PasswordOsAuthKind.DEVICE_CREDENTIAL) {
            check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
        }
        return PasswordOsAuthChallenge(repo = this, kind = kind, epoch = unlockEpoch)
    }

    /**
     * 验旧密码后更换解锁密码。Argon2id 在锁外跑，随后在 repo 锁内校验解出的钥匙与当前解锁代次，
     * 通过且 [shouldCommit] 仍成立时立即写入新 password.wrap；验错或中途锁库绝不写盘。
     */
    fun changePasswordWithOldPassword(
        oldPassword: String,
        newPassword: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val start = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(passwordWrap.hasWrap()) { "当前未设置解锁密码" }
            beginPasswordCommit()
        }
        try {
            if (oldPassword.isEmpty()) throw IllegalArgumentException(WRONG_OLD_PASSWORD)
            validateNewPassword(newPassword)
            // 验旧密码的 unwrap 在锁外跑。
            val unwrapped = try {
                passwordWrap.unwrap(oldPassword)
            } catch (e: Exception) {
                throw IllegalArgumentException(WRONG_OLD_PASSWORD)
            }
            try {
                val sameKey = java.security.MessageDigest.isEqual(unwrapped, start.keyCopy)
                // 导入换库后旧密码包清不掉、或坏标记留包时，旧密码可能仍能解开旧包，
                // 但解出的钥匙不属于已用恢复码打开的当前库：验明旧密码后允许重设为当前库的密码包。
                if (!sameKey && !start.unlockedViaRecovery) {
                    throw IllegalArgumentException(WRONG_OLD_PASSWORD)
                }
            } finally {
                unwrapped.fill(0)
            }
            // 新包（Argon2id + AES-GCM）同样在锁外算好，不持锁跑 KDF、不碰磁盘。
            wrapComputeGateForTest?.invoke()
            val prepared = passwordWrap.encrypt(start.keyCopy, newPassword)
            preparedWrapGateForTest?.invoke()
            return synchronized(this) {
                check(passwordWrap.hasWrap()) { "当前未设置解锁密码" }
                commitPreparedWrapLocked(start, prepared, shouldCommit)
            }
        } finally {
            start.keyCopy.fill(0)
        }
    }

    /** 验旧密码后清除解锁密码；验错或中途锁库绝不清盘。 */
    fun clearPasswordWithOldPassword(
        oldPassword: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val startEpoch = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(passwordWrap.hasWrap()) { "当前未设置解锁密码" }
            unlockEpoch
        }
        if (oldPassword.isEmpty()) throw IllegalArgumentException(WRONG_OLD_PASSWORD)
        val unwrapped = try {
            passwordWrap.unwrap(oldPassword)
        } catch (e: Exception) {
            throw IllegalArgumentException(WRONG_OLD_PASSWORD)
        }
        return try {
            synchronized(this) {
                val k = key ?: error("库已上锁，请先解锁")
                check(unlockEpoch == startEpoch) { "库已上锁，请重新验证" }
                if (!passwordWrap.hasWrap() || !java.security.MessageDigest.isEqual(unwrapped, k)) {
                    throw IllegalArgumentException(WRONG_OLD_PASSWORD)
                }
                if (!shouldCommit()) return false
                passwordWrap.clear()
                passwordClearedHere = true
                onboardingPasswordAllowed = false
                exportWrapBlocked = false
                clearQuarantinedMarkers()
                true
            }
        } finally {
            unwrapped.fill(0)
        }
    }

    /**
     * 验恢复码后首次设置解锁密码：只允许尚未设密码的库（无指纹/无锁屏设备首次设密的出口）。
     * 已有解锁密码时必须先验旧密码或强指纹，恢复码不能当万能钥匙绕过；中途锁库或恢复码错误绝不写盘。
     */
    fun changePasswordWithRecoveryCode(
        recoveryCode: String,
        newPassword: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val start = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
            beginPasswordCommit()
        }
        try {
            if (recoveryCode.isBlank()) throw IllegalArgumentException(WRONG_RECOVERY_CODE)
            validateNewPassword(newPassword)
            // 恢复码派生也在锁外跑。
            val derived = try {
                unlockFromRecovery(recoveryCode)
            } catch (e: Exception) {
                throw IllegalArgumentException(WRONG_RECOVERY_CODE)
            }
            try {
                if (!java.security.MessageDigest.isEqual(derived, start.keyCopy)) {
                    throw IllegalArgumentException(WRONG_RECOVERY_CODE)
                }
            } finally {
                derived.fill(0)
            }
            wrapComputeGateForTest?.invoke()
            val prepared = passwordWrap.encrypt(start.keyCopy, newPassword)
            preparedWrapGateForTest?.invoke()
            return synchronized(this) {
                check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
                commitPreparedWrapLocked(start, prepared, shouldCommit)
            }
        } finally {
            start.keyCopy.fill(0)
        }
    }

    /**
     * 消费一次性系统认证挑战并设置/更换密码。
     * - [PasswordOsAuthKind.STRONG_BIOMETRIC]：可用于首次设置或更换已有密码；
     * - [PasswordOsAuthKind.DEVICE_CREDENTIAL]：仅允许当前无密码时的首次设置。
     */
    fun changePasswordWithOsAuth(
        challenge: PasswordOsAuthChallenge,
        newPassword: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val start = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(challenge.repo === this && !challenge.consumed && challenge.epoch == unlockEpoch) {
                "身份验证已失效，请重新验证"
            }
            if (challenge.kind == PasswordOsAuthKind.DEVICE_CREDENTIAL) {
                check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
            }
            validateNewPassword(newPassword)
            challenge.consumed = true
            beginPasswordCommit()
        }
        try {
            wrapComputeGateForTest?.invoke()
            val prepared = passwordWrap.encrypt(start.keyCopy, newPassword)
            preparedWrapGateForTest?.invoke()
            return synchronized(this) {
                if (challenge.kind == PasswordOsAuthKind.DEVICE_CREDENTIAL) {
                    check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
                }
                commitPreparedWrapLocked(start, prepared, shouldCommit)
            }
        } finally {
            start.keyCopy.fill(0)
        }
    }

    /** 消费一次性强指纹认证挑战并清除密码（绝不接受系统锁屏凭证）。 */
    @Synchronized
    fun clearPasswordWithOsAuth(
        challenge: PasswordOsAuthChallenge,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        check(key != null) { "库已上锁，请先解锁" }
        check(challenge.kind == PasswordOsAuthKind.STRONG_BIOMETRIC) {
            "清除解锁密码需要旧密码或强指纹验证"
        }
        check(challenge.repo === this && !challenge.consumed && challenge.epoch == unlockEpoch) {
            "身份验证已失效，请重新验证"
        }
        challenge.consumed = true
        if (!shouldCommit()) return false
        passwordWrap.clear()
        passwordClearedHere = true
        onboardingPasswordAllowed = false
        exportWrapBlocked = false
        clearQuarantinedMarkers()
        return true
    }

    fun passwordClearedExplicitly(): Boolean = passwordClearedHere

    fun unlockWithPassword(password: String) {
        val hadWrap = passwordWrap.hasWrap()
        finalizeImportMarkerForAccess()
        if (!passwordWrap.hasWrap()) {
            if (hadWrap) throw IllegalArgumentException(WRAP_UNLOCK_MISMATCH_MESSAGE)
            error("密码不对")
        }
        val derived = try {
            passwordWrap.unwrap(password)
        } catch (e: Exception) {
            if (!passwordWrap.hasWrap()) throw IllegalArgumentException(WRAP_UNLOCK_MISMATCH_MESSAGE)
            error("密码不对")
        }
        openWithDerived(
            derived,
            allowOnboardingIfNoPassword = false,
            wrongKeyMessage = WRAP_UNLOCK_MISMATCH_MESSAGE,
        )
    }

    /**
     * 批准时的密码兜底：库里已有 vault key（已解锁），拿密码解一层 wrap 比对即可。
     * 常数时间比较，防侧信道；密码错返回 false 而不是抛错——批准页不该崩。
     */
    fun verifyPassword(password: String): Boolean {
        val k = key ?: return false
        if (!passwordWrap.hasWrap()) return false
        val unwrapped = try {
            passwordWrap.unwrap(password)
        } catch (e: Exception) {
            return false
        }
        val ok = java.security.MessageDigest.isEqual(unwrapped, k)
        unwrapped.fill(0)
        return ok
    }

    private fun unlockFromRecovery(recoveryCode: String): ByteArray {
        val parsed = readFile()
        val recovery = VaultCrypto.normalizeRecovery(recoveryCode)
        return try {
            VaultCrypto.deriveKey(recovery, VaultCrypto.unb64(parsed.salt), parsed.ops, parsed.memKiB)
        } finally {
            recovery.fill(0)
        }
    }

    @Synchronized
    private fun openWithDerived(
        derived: ByteArray,
        allowOnboardingIfNoPassword: Boolean,
        wrongKeyMessage: String? = null,
        unlockedViaRecovery: Boolean = false,
    ) {
        val parsed = try {
            readFile()
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        val nonce = try {
            VaultCrypto.unb64(parsed.nonce)
        } catch (e: Exception) {
            derived.fill(0)
            throw VaultFileCorruptedException()
        } catch (e: Error) {
            derived.fill(0)
            throw e
        }
        val ciphertext = try {
            VaultCrypto.unb64(parsed.ciphertext)
        } catch (e: Exception) {
            derived.fill(0)
            throw VaultFileCorruptedException()
        } catch (e: Error) {
            derived.fill(0)
            throw e
        }
        val plain = try {
            beforeVaultDecryptForTest?.invoke()
            VaultCrypto.decryptVault(derived, nonce, ciphertext)
        } catch (e: Exception) {
            derived.fill(0)
            if (wrongKeyMessage != null) throw IllegalArgumentException(wrongKeyMessage)
            throw VaultFileCorruptedException()
        } catch (e: Error) {
            derived.fill(0)
            throw e
        }
        var decoded = try {
            VaultCodec.decodePlain(String(plain, Charsets.UTF_8))
        } catch (e: Exception) {
            derived.fill(0)
            throw VaultFileCorruptedException()
        } catch (e: Error) {
            derived.fill(0)
            throw e
        } finally {
            plain.fill(0)
        }
        key?.fill(0)
        key = derived
        unlockEpoch++
        this.unlockedViaRecovery = unlockedViaRecovery
        onboardingPasswordAllowed = allowOnboardingIfNoPassword && !passwordWrap.hasWrap()
        // 老库没有 vault_id：解锁时补一个并落盘，之后配对就能声明租户。
        // 补写失败不挡本次打开，条目不丢；内存里先带上新 id，下次解锁或保存再补写。
        if (decoded.vaultId.isBlank()) {
            decoded = decoded.copy(vaultId = UUID.randomUUID().toString())
            try {
                save(decoded)
            } catch (e: Exception) {
                // 落盘失败留待下次 unlock/save 重试，仍用内存里的完整条目打开。
            }
        }
        cache = decoded
    }

    /** 租户锚点（库 UUID）；锁着时拿不到，返回空串由 Broker 归 default 租户。 */
    fun vaultId(): String = cache?.vaultId ?: ""

    @Synchronized
    fun items(): List<VaultItem> = cache?.items ?: emptyList()

    /**
     * 批量导入：名称（忽略大小写）冲突的整条跳过，别名冲突的只丢那个别名。
     *
     * 例外：**同名且库里备注为空**时，把导入项的备注补上（其余字段不动）。
     * 老版本导入只收密码栏、丢掉 notes，靠这条不用删条目重导就能把备注补回来。
     */
    @Synchronized
    fun importEntries(entries: List<ImportCandidate>): ImportMergeResult {
        val vault = cache ?: error("locked")
        val taken = vault.items.flatMap { listOf(it.name) + it.aliases }.map { it.lowercase() }.toMutableSet()
        val byName = vault.items.associateBy { it.name.lowercase() }
        // 同一个用户名落在多条候选上时语义不唯一（BW 里很常见），整批都不记别名，交给人工手选。
        val shared = mutableSetOf<String>()
        val seen = mutableSetOf<String>()
        entries.forEach { entry ->
            entry.aliases.map { it.trim().lowercase() }.filter { it.isNotEmpty() }.forEach {
                if (!seen.add(it)) shared += it
            }
        }
        val next = vault.items.toMutableList()
        var imported = 0
        var skippedName = 0
        var droppedAliases = 0
        var backfilled = 0
        entries.forEach { entry ->
            val name = entry.name.trim()
            // 保留名与空名一样整条跳过：导入是批量动作，不该因为一条坏名字中断整批。
            if (name.isEmpty() || ReservedItem.isReserved(name) || (entry.secret.isBlank() && entry.note.isBlank())) {
                skippedName++
                return@forEach
            }
            val existing = byName[name.lowercase()]
            if (existing != null) {
                if (existing.note.isBlank() && entry.note.isNotBlank()) {
                    val at = next.indexOfFirst { it.id == existing.id }
                    if (at >= 0) {
                        next[at] = existing.copy(note = entry.note, updatedAt = nextStamp(vault, existing.id))
                        backfilled++
                        return@forEach
                    }
                }
                skippedName++
                return@forEach
            }
            if (name.lowercase() in taken) {
                skippedName++
                return@forEach
            }
            val wanted = entry.aliases.map { it.trim() }
                .filter { it.isNotEmpty() && it.lowercase() != name.lowercase() && !ReservedItem.isReserved(it) }
            val kept = wanted.filter { it.lowercase() !in shared && it.lowercase() !in taken }
            droppedAliases += wanted.size - kept.size
            val id = UUID.randomUUID().toString()
            next += VaultItem(id, name, kept, entry.secret, entry.note, nextStamp(vault, id))
            taken += name.lowercase()
            kept.forEach { taken += it.lowercase() }
            imported++
        }
        if (imported > 0 || backfilled > 0) save(vault.copy(items = next))
        return ImportMergeResult(imported, skippedName, droppedAliases, backfilled)
    }

    /** 本地写入的时间戳严格晚于该条目已有的修改与删除时刻：手机时钟偏慢也不会被合并回滚或复活。 */
    private fun nextStamp(vault: VaultPlaintext, id: String): Long {
        val edited = vault.items.firstOrNull { it.id == id }?.updatedAt ?: -1L
        val deleted = vault.tombstones[id] ?: -1L
        return maxOf(now(), edited + 1, deleted + 1)
    }

    /** 保留名（#items）不许被条目占用，否则 CLI 再也请求不到名单。 */
    private fun requireNotReserved(name: String) {
        require(!ReservedItem.isReserved(name)) { "$name 是保留名，不能用作条目名或别名" }
    }

    @Synchronized
    fun add(name: String, secret: String, note: String = "", aliases: List<String> = emptyList()) {
        val vault = cache ?: error("locked")
        val trimmed = name.trim()
        require(trimmed.isNotBlank()) { "名称不能为空" }
        requireNotReserved(trimmed)
        aliases.forEach { requireNotReserved(it) }
        require(secret.isNotBlank() || note.isNotBlank()) { "密码和备注至少填一个" }
        val names = vault.items.flatMap { listOf(it.name) + it.aliases }.map { it.lowercase() }.toMutableSet()
        require(trimmed.lowercase() !in names) { "名称或别名重复" }
        aliases.forEach { require(it.lowercase() !in names) { "名称或别名重复" } }
        val id = UUID.randomUUID().toString()
        val next = vault.copy(items = vault.items + VaultItem(id, trimmed, aliases.map { it.trim() }.filter { it.isNotEmpty() }, secret, note, nextStamp(vault, id)))
        save(next)
    }

    @Synchronized
    fun update(id: String, name: String, secret: String, note: String = "") {
        val vault = cache ?: error("locked")
        val trimmed = name.trim()
        require(trimmed.isNotBlank()) { "名称不能为空" }
        requireNotReserved(trimmed)
        require(secret.isNotBlank() || note.isNotBlank()) { "密码和备注至少填一个" }
        val taken = vault.items.filter { it.id != id }.flatMap { listOf(it.name) + it.aliases }.map { it.lowercase() }
        require(trimmed.lowercase() !in taken) { "名称或别名重复" }
        save(vault.copy(items = vault.items.map {
            if (it.id == id) it.copy(name = trimmed, secret = secret, note = note, updatedAt = nextStamp(vault, id)) else it
        }))
    }

    @Synchronized
    fun delete(id: String) {
        val vault = cache ?: error("locked")
        val existing = vault.items.firstOrNull { it.id == id } ?: return
        val deletedAt = maxOf(now(), existing.updatedAt)
        save(vault.copy(items = vault.items.filterNot { it.id == id }, tombstones = vault.tombstones + (id to deletedAt)))
    }

    @Synchronized
    fun addAlias(id: String, alias: String) {
        val trimmed = alias.trim()
        if (trimmed.isEmpty()) return
        requireNotReserved(trimmed)
        val vault = cache ?: error("locked")
        val taken = vault.items.flatMap { listOf(it.name) + it.aliases }.map { it.lowercase() }
        require(trimmed.lowercase() !in taken) { "名称或别名重复" }
        save(vault.copy(items = vault.items.map {
            if (it.id == id) it.copy(aliases = it.aliases + trimmed, updatedAt = nextStamp(vault, id)) else it
        }))
    }

    fun matchOrNull(requestName: String): VaultItem? {
        val key = requestName.lowercase()
        val hits = items().filter { it.name.lowercase() == key || it.aliases.any { a -> a.lowercase() == key } }
        return hits.singleOrNull()
    }

    @Synchronized
    fun exportBytes(): ByteArray {
        if (!file.exists()) throw VaultFileCorruptedException()
        val raw = try {
            file.readBytes()
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        val parsed = parseVaultFileOrThrow(String(raw, Charsets.UTF_8))
        // 锁着时保留旧行为（只做结构校验）；解锁态还必须能用当前钥匙实际解开。
        key?.let { validateDecryptWithKey(it, parsed) }
        return raw
    }

    /** 已解锁时原子读出 (vault.eu1, password.wrap) 密文原文；锁着或没有库返回 null，锁库后绝不外传。 */
    @Synchronized
    fun exportIfUnlocked(): VaultExport? {
        val k = key ?: return null
        finalizeImportMarkerForAccess()
        if (!file.exists()) return null
        val raw = try {
            file.readText()
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        val parsed = parseVaultFileOrThrow(raw)
        validateDecryptWithKey(k, parsed)
        return VaultExport(raw, passwordWrapForExport(), vaultReplaceToken)
    }

    fun exportPayloadIfUnlocked(): Pair<String, String>? =
        exportIfUnlocked()?.let { it.blob to it.wrap }

    /**
     * 把远端密文库按条目合并进本地。全程在 repo 锁内：lock() 会等它做完再清钥匙和缓存，
     * 锁着时直接拒绝、不写库。远端解不开、格式不合法、库 id 不符一律拒收，本地原样不动。
     * 合并落盘不触发 onSaved：要不要上传由 VaultSyncer 自己决定，避免回环。
     */
    @Synchronized
    fun mergeRemote(blob: String): RemoteMerge {
        val k = key ?: return RemoteMerge.Locked
        val local = cache ?: return RemoteMerge.Locked
        finalizeImportMarkerForAccess()
        val token = vaultReplaceToken
        val remote = try {
            decryptBlob(k, blob)
        } catch (e: Exception) {
            return RemoteMerge.Rejected(token)
        }
        if (remote.vaultId.isNotBlank() && local.vaultId.isNotBlank() && remote.vaultId != local.vaultId) {
            return RemoteMerge.Rejected(token)
        }
        val merged = VaultMerger.merge(local, remote)
        val localChanged = !VaultMerger.sameContent(merged.result, local)
        if (localChanged) save(merged.result, notifySaved = false)
        val snapshotRaw = try {
            file.readText()
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        // 本地快照不合格必须抛错（VaultSync 归为 Failed），不能返回 Rejected 被当成网关库解不开/可覆盖。
        val snapshotParsed = parseVaultFileOrThrow(snapshotRaw)
        validateDecryptWithKey(k, snapshotParsed)
        return RemoteMerge.Merged(
            stats = merged.stats,
            localChanged = localChanged,
            remoteBehind = !VaultMerger.sameContent(merged.result, remote),
            snapshot = snapshotRaw to passwordWrapForExport(),
            replaceToken = token,
        )
    }

    private fun decryptBlob(k: ByteArray, blob: String): VaultPlaintext {
        val parsed = VaultCodec.parseFile(blob)
        val plain = VaultCrypto.decryptVault(k, VaultCrypto.unb64(parsed.nonce), VaultCrypto.unb64(parsed.ciphertext))
        try {
            return VaultCodec.decodePlain(String(plain, Charsets.UTF_8), strict = true)
        } finally {
            plain.fill(0)
        }
    }

    /** password.wrap 原文（密文 JSON），桌面端同步解锁用；没设密码或导入标记未收尾时给空串。 */
    fun passwordWrapJson(): String = passwordWrapForExport()

    /** 导入标记没清完、或坏标记被隔离后无法确认密码包归属时，绝不把本机密码包带出去。 */
    private fun passwordWrapForExport(): String =
        if (markerFile.exists() || exportWrapBlocked || hasQuarantinedMarker()) "" else passwordWrap.wrapJson()

    /**
     * 每次落盘完成后的回调（静默 vault 同步挂在上面）。
     * 约束：在 repo 锁内、写库线程上被调；回调里只能另起线程，不许回头调 @Synchronized 方法。
     */
    var onSaved: (() -> Unit)? = null

    @Synchronized
    fun importBytes(raw: ByteArray, recoveryCode: String) {
        finalizeImportMarkerBeforeSave()
        val rawText = String(raw, Charsets.UTF_8)
        val parsed = parseVaultFileOrThrow(rawText)
        val recovery = VaultCrypto.normalizeRecovery(recoveryCode)
        val derived = try {
            VaultCrypto.deriveKey(recovery, VaultCrypto.unb64(parsed.salt), parsed.ops, parsed.memKiB)
        } finally {
            recovery.fill(0)
        }
        val nonce = try {
            VaultCrypto.unb64(parsed.nonce)
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        val ciphertext = try {
            VaultCrypto.unb64(parsed.ciphertext)
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        val plain = try {
            beforeVaultDecryptForTest?.invoke()
            VaultCrypto.decryptVault(derived, nonce, ciphertext)
        } catch (e: Exception) {
            derived.fill(0)
            throw IllegalArgumentException(IMPORT_RECOVERY_OR_CORRUPT_MESSAGE)
        } catch (e: Error) {
            derived.fill(0)
            throw e
        }
        val decoded = try {
            VaultCodec.decodePlain(String(plain, Charsets.UTF_8))
        } catch (e: Exception) {
            derived.fill(0)
            throw IllegalArgumentException(IMPORT_RECOVERY_OR_CORRUPT_MESSAGE)
        } catch (e: Error) {
            derived.fill(0)
            throw e
        } finally {
            plain.fill(0)
        }
        // 解密校验通过后才覆盖原库并作废旧密码包和旧指纹封存，避免输错恢复码毁掉原库。
        val newBytes = raw.copyOf()
        val old = captureOldDigests()
        val marker = ImportMarker(
            state = MARKER_STATE_PENDING,
            oldVaultSha = old.vaultSha,
            newVaultSha = sha256Hex(newBytes),
            oldPasswordWrapSha = old.passwordWrapSha,
            oldWrapSha = old.vaultWrapSha,
        )
        val staged = try {
            stageVaultBytes(newBytes)
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        commitReplacement(staged, derived, decoded, marker, IMPORT_COMMITTED_MESSAGE)
        try {
            if (decoded.vaultId.isBlank()) {
                val withId = decoded.copy(vaultId = UUID.randomUUID().toString())
                save(withId)
            } else {
                onSaved?.invoke()
            }
        } catch (e: VaultCommittedException) {
            throw e
        } catch (e: Throwable) {
            // 改名提交后的任何失败：内存已切新库或已锁，提示固定为“已导入，请用新库的恢复码重新解锁”。
            lock()
            throw VaultImportCommittedException(e)
        }
    }

    /**
     * 新建/导入共用：新库临时文件已写好；写 pending 标记 -> 原子改名替换 -> 标记改 committed ->
     * 只按旧哈希清旧认证包 -> 都处理完再删标记。改名成功后任何致命错误都会锁库，绝不留旧钥匙。
     */
    private fun commitReplacement(
        staged: File,
        newKey: ByteArray,
        decoded: VaultPlaintext,
        pendingMarker: ImportMarker,
        committedMessage: String,
    ) {
        var renamed = false
        try {
            writeImportMarker(pendingMarker, MARKER_STATE_PENDING)
            if (!replaceStagedVault(staged)) {
                // 改名失败：当场删标记；删不掉就留给下次保存前按 old 收尾（只删标记、保留旧包）。
                tryDeleteImportMarker()
                throw IOException("写入密码库失败")
            }
            renamed = true
            key?.fill(0)
            key = newKey
            cache = decoded
            vaultReplaceToken = UUID.randomUUID().toString()
            unlockEpoch++
            onboardingPasswordAllowed = true
            writeImportMarker(pendingMarker.copy(state = MARKER_STATE_COMMITTED), MARKER_STATE_COMMITTED)
            val cleaned = cleanupOldImportAuth(pendingMarker)
            if (cleaned) {
                // 删标记失败不抛错：保留 committed 标记，下次启动/保存前只按旧包哈希继续清，不误删新密码包。
                if (tryDeleteImportMarker()) {
                    exportWrapBlocked = false
                    clearQuarantinedMarkers()
                }
            }
        } catch (e: Throwable) {
            if (!renamed) {
                newKey.fill(0)
                runCatching { staged.delete() }
                throw e
            }
            // 改名成功后不再保留旧钥匙；新库已经落盘，统一锁库并给出明确提示。
            lock()
            newKey.fill(0)
            if (e is VaultCommittedException) throw e
            throw VaultCommittedException(committedMessage, e)
        }
    }

    @Synchronized
    private fun save(next: VaultPlaintext, notifySaved: Boolean = true) {
        val k = key ?: error("locked")
        // 标记还没收尾时先收尾；收尾没成功就报错，库文件不动，不能绕过标记继续改写库。
        finalizeImportMarkerBeforeSave()
        if (!file.exists()) throw IllegalStateException("密码库文件不存在，无法保存")
        val raw = try {
            file.readText()
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        val parsed = parseVaultFileOrThrow(raw)
        // 写前必须能用当前内存钥匙实际解开盘上的库；不匹配/损坏绝不新建、不换盐。
        validateDecryptWithKey(k, parsed)
        val salt = VaultCrypto.unb64(parsed.salt)
        persist(k, salt, parsed.ops, parsed.memKiB, next, notifySaved = false)
        cache = next
        if (notifySaved) onSaved?.invoke()
    }

    private fun persist(derived: ByteArray, salt: ByteArray, ops: Int, mem: Int, vault: VaultPlaintext, notifySaved: Boolean = true) {
        val bytes = encodeVaultBytes(derived, salt, ops, mem, vault)
        writeVaultBytesAtomic(bytes)
        if (notifySaved) onSaved?.invoke()
    }

    private fun encodeVaultBytes(
        derived: ByteArray,
        salt: ByteArray,
        ops: Int,
        mem: Int,
        vault: VaultPlaintext,
    ): ByteArray {
        val plain = VaultCodec.encodePlain(vault).toByteArray(Charsets.UTF_8)
        val (nonce, ct) = try {
            VaultCrypto.encryptVault(derived, plain)
        } finally {
            plain.fill(0)
        }
        return VaultCodec.encodeFile(
            VaultCrypto.b64(salt),
            VaultCrypto.b64(nonce),
            VaultCrypto.b64(ct),
            ops,
            mem,
        ).toByteArray(Charsets.UTF_8)
    }

    private fun readFile(): VaultFile {
        if (!file.exists()) throw VaultFileCorruptedException()
        val raw = try {
            file.readText()
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        return parseVaultFileOrThrow(raw)
    }

    private fun parseVaultFileOrThrow(raw: String): VaultFile {
        if (raw.isBlank()) throw VaultFileCorruptedException()
        val parsed = try {
            VaultCodec.parseFile(raw)
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        if (parsed.salt.isBlank() || parsed.nonce.isBlank() || parsed.ciphertext.isBlank() ||
            parsed.ops <= 0 || parsed.memKiB <= 0
        ) {
            throw VaultFileCorruptedException()
        }
        val salt = try {
            VaultCrypto.unb64(parsed.salt)
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        val nonce = try {
            VaultCrypto.unb64(parsed.nonce)
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        val ciphertext = try {
            VaultCrypto.unb64(parsed.ciphertext)
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        if (salt.isEmpty() || nonce.isEmpty() || ciphertext.size <= 16) throw VaultFileCorruptedException()
        return parsed
    }

    private fun validateDecryptWithKey(k: ByteArray, parsed: VaultFile) {
        val plain = try {
            VaultCrypto.decryptVault(
                k,
                VaultCrypto.unb64(parsed.nonce),
                VaultCrypto.unb64(parsed.ciphertext),
            )
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        }
        try {
            // 本地库兼容老数据，宽松解码即可；只要 GCM 能验证密文属于当前钥匙且明文是合法库。
            VaultCodec.decodePlain(String(plain, Charsets.UTF_8), strict = false)
        } catch (e: Exception) {
            throw VaultFileCorruptedException()
        } finally {
            plain.fill(0)
        }
    }

    private data class OldAuthDigests(
        val vaultSha: String,
        val passwordWrapSha: String,
        val vaultWrapSha: String,
    )

    private data class ImportMarker(
        val state: String,
        val oldVaultSha: String,
        val newVaultSha: String,
        val oldPasswordWrapSha: String,
        val oldWrapSha: String,
    ) {
        fun toJson(): String = JSONObject()
            .put("v", 1)
            .put("state", state)
            .put("oldVaultSha", oldVaultSha)
            .put("newVaultSha", newVaultSha)
            .put("oldPasswordWrapSha", oldPasswordWrapSha)
            .put("oldWrapSha", oldWrapSha)
            .toString()

        companion object {
            fun parse(raw: String): ImportMarker {
                val obj = JSONObject(raw)
                val marker = ImportMarker(
                    state = obj.getString("state"),
                    oldVaultSha = obj.getString("oldVaultSha"),
                    newVaultSha = obj.getString("newVaultSha"),
                    oldPasswordWrapSha = obj.getString("oldPasswordWrapSha"),
                    oldWrapSha = obj.getString("oldWrapSha"),
                )
                require(marker.state == MARKER_STATE_PENDING || marker.state == MARKER_STATE_COMMITTED)
                return marker
            }
        }
    }

    private fun captureOldDigests(): OldAuthDigests = OldAuthDigests(
        vaultSha = currentVaultSha(),
        passwordWrapSha = passwordWrapDigestForMarker(),
        vaultWrapSha = vaultWrapDigestForMarker(),
    )

    private fun currentVaultSha(): String = vaultFileSha() ?: NONE_SHA

    private fun vaultFileSha(): String? {
        if (!file.exists()) return null
        return runCatching { sha256Hex(file.readBytes()) }.getOrNull()
    }

    private fun passwordWrapDigestForMarker(): String =
        passwordWrap.contentDigest() ?: if (passwordWrap.hasWrap()) PRESENT_SHA else NONE_SHA

    private fun vaultWrapDigestForMarker(): String =
        wrap.contentDigest() ?: if (wrap.hasWrap()) PRESENT_SHA else NONE_SHA

    private fun sha256Hex(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    /**
     * 只删哈希仍等于标记旧哈希的旧密码包/指纹包；文件已不存在或已被新密码/指纹换掉都不动。
     * 返回 true 表示旧包都已处理完（可以删标记），false 表示还有旧包删不掉（保留标记下次重试）。
     */
    private fun cleanupOldImportAuth(marker: ImportMarker): Boolean {
        if (marker.oldVaultSha == marker.newVaultSha && marker.oldVaultSha != NONE_SHA) {
            // 导入的就是当前同一份库，旧密码包/指纹包仍然有效，保留不删。
            return true
        }
        var ok = true
        if (marker.oldPasswordWrapSha != NONE_SHA) {
            val current = passwordWrapDigestForMarker()
            if (current == marker.oldPasswordWrapSha) {
                val cleared = runCatching { passwordWrap.clearAndVerify() }.getOrDefault(false)
                if (!cleared) ok = false
            }
        }
        if (marker.oldWrapSha != NONE_SHA) {
            val current = vaultWrapDigestForMarker()
            if (current == marker.oldWrapSha) {
                val cleared = runCatching { wrap.clearAndVerify() }.getOrDefault(false)
                if (!cleared) ok = false
            }
        }
        return ok
    }

    private fun loadImportMarkerState(): MarkerLoad {
        if (!markerFile.exists()) return MarkerLoad.Absent
        val raw = try {
            readImportMarkerForTest?.invoke(markerFile) ?: markerFile.readText()
        } catch (e: Exception) {
            return MarkerLoad.Unreadable(e)
        }
        return try {
            MarkerLoad.Valid(ImportMarker.parse(raw))
        } catch (e: Exception) {
            MarkerLoad.Corrupt(e)
        }
    }

    /** 内容损坏的标记改名隔离，不删除证据；隔离后无法确认旧包归属，先抑制密码包外传。 */
    private fun quarantineCorruptImportMarker(): Boolean {
        exportWrapBlocked = true
        if (!markerFile.exists()) return true
        val dir = markerFile.absoluteFile.parentFile ?: filesDir
        val target = File(dir, "$IMPORT_MARKER_QUARANTINE_PREFIX${System.currentTimeMillis()}.bad")
        val moved = runCatching {
            val hook = quarantineImportMarkerForTest
            if (hook != null) hook(markerFile, target) else markerFile.renameTo(target)
        }.getOrDefault(false)
        if (moved && !markerFile.exists()) {
            syncDirBestEffort(dir)
            return true
        }
        return false
    }

    private fun hasQuarantinedMarker(): Boolean =
        filesDir.listFiles().orEmpty().any { it.isFile && it.name.startsWith(IMPORT_MARKER_QUARANTINE_PREFIX) }

    private fun clearQuarantinedMarkers() {
        runCatching {
            filesDir.listFiles().orEmpty().forEach { f ->
                if (f.isFile && f.name.startsWith(IMPORT_MARKER_QUARANTINE_PREFIX)) runCatching { f.delete() }
            }
        }
    }

    private fun writeImportMarker(marker: ImportMarker, stage: String) {
        beforeImportMarkerWriteForTest?.invoke(stage)
        val target = markerFile.absoluteFile
        val dir = target.parentFile ?: throw IOException("导入标记没有所在目录")
        if (!dir.isDirectory && !dir.mkdirs()) throw IOException("无法创建目录：${dir.path}")
        cleanupStaleWithPrefix(dir, MARKER_TMP_PREFIX)
        val bytes = marker.toJson().toByteArray(Charsets.UTF_8)
        val tmp = File.createTempFile(MARKER_TMP_PREFIX, TMP_SUFFIX, dir)
        if (tmp.absoluteFile.parentFile != dir) {
            runCatching { tmp.delete() }
            throw IOException("临时文件必须与导入标记同目录")
        }
        var replaced = false
        try {
            FileOutputStream(tmp).use { out ->
                out.write(bytes)
                out.flush()
                out.fd.sync()
            }
            val actual = tmp.readBytes()
            if (!actual.contentEquals(bytes)) throw IOException("导入标记校验失败")
            if (!tmp.renameTo(target)) throw IOException("写入导入标记失败")
            replaced = true
            syncDirBestEffort(dir)
        } finally {
            if (!replaced) runCatching { tmp.delete() }
        }
    }

    private fun tryDeleteImportMarker(): Boolean {
        val m = markerFile
        if (!m.exists()) return true
        val hook = deleteImportMarkerForTest
        if (hook != null) {
            runCatching { hook(m) }
        } else {
            runCatching { m.delete() }
        }
        if (m.exists()) return false
        syncDirBestEffort(m.absoluteFile.parentFile ?: filesDir)
        return true
    }

    /** 解锁/导出/同步前尽力收尾一次残留标记；失败绝不挡住恢复码解锁或同步。 */
    @Synchronized
    private fun finalizeImportMarkerForAccess() {
        try {
            when (val state = loadImportMarkerState()) {
                MarkerLoad.Absent -> Unit
                is MarkerLoad.Corrupt -> { quarantineCorruptImportMarker() }
                is MarkerLoad.Unreadable -> Unit
                is MarkerLoad.Valid -> finalizeValidMarkerForAccess(state.marker)
            }
        } catch (e: Exception) {
            // 收尾失败留到下次启动/保存前重试，不挡解锁与同步。
        }
    }

    private fun finalizeValidMarkerForAccess(marker: ImportMarker) {
        when (marker.state) {
            MARKER_STATE_COMMITTED -> {
                if (cleanupOldImportAuth(marker)) tryDeleteImportMarker()
            }
            MARKER_STATE_PENDING -> {
                val current = currentVaultSha()
                if (current == marker.newVaultSha) {
                    // 改名已成功，只是没来得及写 committed；补写失败也按已提交继续清旧包。
                    runCatching {
                        writeImportMarker(marker.copy(state = MARKER_STATE_COMMITTED), MARKER_STATE_COMMITTED)
                    }
                    if (cleanupOldImportAuth(marker)) tryDeleteImportMarker()
                } else {
                    // old 原样保留旧包；新旧都对不上也不动凭证，都只删标记。
                    tryDeleteImportMarker()
                }
            }
        }
    }

    /** save()/create()/importBytes() 写盘前先把残留标记收尾；坏标记两种都放行保存、不自动清包。 */
    private fun finalizeImportMarkerBeforeSave() {
        when (val state = loadImportMarkerState()) {
            MarkerLoad.Absent -> return
            is MarkerLoad.Corrupt -> { quarantineCorruptImportMarker() }
            is MarkerLoad.Unreadable -> Unit
            is MarkerLoad.Valid -> finalizeValidMarkerBeforeSave(state.marker)
        }
    }

    private fun finalizeValidMarkerBeforeSave(marker: ImportMarker) {
        when (marker.state) {
            MARKER_STATE_COMMITTED -> finalizeCommittedMarker(marker)
            MARKER_STATE_PENDING -> {
                val current = currentVaultSha()
                when (current) {
                    marker.newVaultSha -> {
                        // 改名成功但没来得及改写 committed：按已提交收尾；补写失败也继续清旧包。
                        runCatching {
                            writeImportMarker(marker.copy(state = MARKER_STATE_COMMITTED), MARKER_STATE_COMMITTED)
                        }
                        finalizeCommittedMarker(marker)
                    }
                    marker.oldVaultSha -> {
                        // 改名没成功：保留旧密码/指纹包，只删标记；删不掉就报错不写库。
                        if (!tryDeleteImportMarker()) throw IllegalStateException("导入收尾未完成，请稍后重试")
                    }
                    else -> {
                        // 新旧哈希都对不上：不碰任何密码/指纹包，只删标记；删不掉就报错不写库。
                        if (!tryDeleteImportMarker()) throw IllegalStateException("导入收尾未完成，请稍后重试")
                    }
                }
            }
            else -> {
                if (!tryDeleteImportMarker()) throw IllegalStateException("导入收尾未完成，请稍后重试")
            }
        }
    }

    private fun finalizeCommittedMarker(marker: ImportMarker) {
        if (!cleanupOldImportAuth(marker)) {
            throw IllegalStateException("旧解锁凭证尚未清理完，请稍后重试")
        }
        if (!tryDeleteImportMarker()) {
            throw IllegalStateException("导入收尾未完成，请稍后重试")
        }
    }

    /** 启动恢复：只根据标记和当前盘上哈希做幂等清理，绝不碰正在使用的新密码/指纹包。 */
    private fun recoverImportMarkerOnStartup() {
        val state = loadImportMarkerState()
        when (state) {
            MarkerLoad.Absent -> return
            is MarkerLoad.Corrupt -> {
                // 内容坏了改名隔离，不动密码包/指纹包。
                quarantineCorruptImportMarker()
                return
            }
            is MarkerLoad.Unreadable -> {
                // 读不出可能只是临时 IO 错误，保留标记下次再试，不删也不清包。
                return
            }
            is MarkerLoad.Valid -> Unit
        }
        val marker = state.marker
        val current = currentVaultSha()
        when {
            marker.state == MARKER_STATE_COMMITTED -> {
                recoveredImportCommittedFlag = true
                if (cleanupOldImportAuth(marker)) {
                    tryDeleteImportMarker()
                }
            }
            marker.state == MARKER_STATE_PENDING && current == marker.newVaultSha -> {
                recoveredImportCommittedFlag = true
                // 改名与 committed 改写之间被杀：先把标记补成 committed，再按旧包哈希清。
                runCatching { writeImportMarker(marker.copy(state = MARKER_STATE_COMMITTED), MARKER_STATE_COMMITTED) }
                if (cleanupOldImportAuth(marker)) {
                    tryDeleteImportMarker()
                }
            }
            marker.state == MARKER_STATE_PENDING && current == marker.oldVaultSha -> {
                // 改名没成功：旧库和旧认证都保留，只删标记。
                tryDeleteImportMarker()
            }
            else -> {
                // 新旧哈希都对不上：删标记，不动密码包/指纹包，交给解锁/保存时实解校验兜底。
                tryDeleteImportMarker()
            }
        }
    }

    private fun stageVaultBytes(bytes: ByteArray): File {
        val target = file.absoluteFile
        val dir = target.parentFile ?: throw IOException("密码库没有所在目录")
        if (!dir.isDirectory && !dir.mkdirs()) throw IOException("无法创建目录：${dir.path}")
        cleanupStaleWithPrefix(dir, VAULT_TMP_PREFIX)
        val tmp = (createVaultStagingFileForTest ?: { d ->
            File.createTempFile(VAULT_TMP_PREFIX, TMP_SUFFIX, d)
        })(dir)
        if (tmp.absoluteFile.parentFile != dir) {
            runCatching { tmp.delete() }
            throw IOException("临时文件必须与 vault.eu1 同目录")
        }
        var ready = false
        try {
            val hook = writeStagedVaultForTest
            if (hook != null) {
                hook(tmp, bytes)
            } else {
                FileOutputStream(tmp).use { out ->
                    out.write(bytes)
                    out.flush()
                    out.fd.sync()
                }
            }
            afterWriteStagedVaultForTest?.invoke(tmp)
            val actual = tmp.readBytes()
            if (!actual.contentEquals(bytes)) throw IOException("临时库文件校验失败")
            beforeVaultReplaceForTest?.invoke()
            ready = true
            return tmp
        } finally {
            if (!ready) runCatching { tmp.delete() }
        }
    }

    private fun replaceStagedVault(tmp: File): Boolean {
        val target = file.absoluteFile
        val dir = target.parentFile ?: return false
        if (!dir.isDirectory && !dir.mkdirs()) return false
        val renamed = runCatching {
            val hook = renameVaultForTest
            if (hook != null) hook(tmp, target) else tmp.renameTo(target)
        }.getOrDefault(false)
        if (!renamed) return false
        syncDirBestEffort(dir)
        return true
    }

    private fun writeVaultBytesAtomic(bytes: ByteArray) {
        val tmp = stageVaultBytes(bytes)
        var replaced = false
        try {
            if (!replaceStagedVault(tmp)) throw IOException("写入密码库失败")
            replaced = true
        } finally {
            if (!replaced) runCatching { tmp.delete() }
        }
    }

    private fun syncDirBestEffort(dir: File) {
        runCatching {
            val hook = syncVaultDirectoryForTest
            if (hook != null) {
                hook(dir)
            } else {
                FileChannel.open(dir.toPath(), StandardOpenOption.READ).use { it.force(true) }
            }
        }
    }

    private fun cleanupStaleVaultAndMarkerTemps() {
        runCatching {
            filesDir.listFiles()?.forEach { f ->
                if (!f.isFile) return@forEach
                val ownTemp = (f.name.startsWith(VAULT_TMP_PREFIX) && f.name.endsWith(TMP_SUFFIX)) ||
                    (f.name.startsWith(MARKER_TMP_PREFIX) && f.name.endsWith(TMP_SUFFIX))
                if (ownTemp) runCatching { f.delete() }
            }
        }
    }

    private fun cleanupStaleWithPrefix(dir: File, prefix: String) {
        runCatching {
            dir.listFiles()?.forEach { f ->
                if (f.isFile && f.name.startsWith(prefix) && f.name.endsWith(TMP_SUFFIX)) {
                    runCatching { f.delete() }
                }
            }
        }
    }

    companion object {
        const val WRONG_OLD_PASSWORD = "旧密码不对，请再试一次"
        const val WRONG_RECOVERY_CODE = "恢复码不对，请检查后重试"
        private const val IMPORT_MARKER_NAME = "vault.import.pending"
        private const val VAULT_TMP_PREFIX = "vault.eu1."
        private const val MARKER_TMP_PREFIX = "vault.import.pending."
        private const val IMPORT_MARKER_QUARANTINE_PREFIX = "vault.import.pending.quarantine-"
        private const val TMP_SUFFIX = ".tmp"
        private const val MARKER_STATE_PENDING = "pending"
        private const val MARKER_STATE_COMMITTED = "committed"
        private const val NONE_SHA = "none"
        private const val PRESENT_SHA = "present"
    }
}
