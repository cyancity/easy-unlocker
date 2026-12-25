package io.github.cyancity.easyunlocker.data

import android.content.Context
import android.os.Environment
import io.github.cyancity.easyunlocker.crypto.KeystoreWrap
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultFile
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import java.io.File
import java.util.UUID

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

    /** 解锁代次：每次锁库或重新开库都会递增，所有此前颁发的密码变更认证句柄立即作废。 */
    @Volatile
    private var unlockEpoch = 0L

    /** 仅在刚建库、刚用恢复码导入或刚用恢复码解锁无密码库时允许一次 onboarding 设密码；锁库/跳过/设完立即撤回。 */
    @Volatile
    private var onboardingPasswordAllowed = false

    fun exists(): Boolean = file.exists()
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

    fun readLegacyRecoveryForMigration(): String? =
        RecoveryStorage.readLegacyPlaintextRecovery(filesDir, externalDocsDir)

    fun deleteLegacyRecoveryFiles(): RecoveryCleanupResult =
        RecoveryStorage.purgeLegacyPlaintextFiles(filesDir, externalDocsDir)

    @Synchronized
    fun lock() {
        key?.fill(0)
        key = null
        cache = null
        unlockEpoch++
        onboardingPasswordAllowed = false
    }

    fun isUnlocked(): Boolean = key != null

    @Synchronized
    fun revokeOnboardingPasswordGrant() {
        onboardingPasswordAllowed = false
    }

    @Synchronized
    fun create(recoveryCode: String, sealBiometric: Boolean = true): BiometricSealOutcome {
        val salt = ByteArray(16).also { java.security.SecureRandom().nextBytes(it) }
        val recovery = VaultCrypto.normalizeRecovery(recoveryCode)
        val derived = try {
            VaultCrypto.deriveKey(recovery, salt, 3, 64 * 1024)
        } finally {
            recovery.fill(0)
        }
        val fresh = VaultPlaintext(vaultId = UUID.randomUUID().toString())
        try {
            persist(derived, salt, 3, 64 * 1024, fresh)
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        key?.fill(0)
        key = derived
        cache = fresh
        unlockEpoch++
        onboardingPasswordAllowed = true
        passwordWrap.clear()
        wrap.clear()
        return if (sealBiometric) sealBiometricWrap() else BiometricSealOutcome.NotAttempted
    }

    fun unlock(recoveryCode: String) {
        val derived = unlockFromRecovery(recoveryCode)
        openWithDerived(derived, allowOnboardingIfNoPassword = true)
    }

    fun unlockWithFingerprint() {
        if (wrap.hasWrap()) {
            openWithDerived(wrap.unwrap(), allowOnboardingIfNoPassword = false)
            return
        }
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
    @Synchronized
    fun setInitialPasswordInOnboarding(
        password: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val k = key ?: error("库已上锁，请先解锁")
        check(onboardingPasswordAllowed && !passwordWrap.hasWrap()) {
            "当前状态不能直接设置解锁密码，请先完成身份验证"
        }
        validateNewPassword(password)
        if (!shouldCommit()) return false
        passwordWrap.wrap(k, password)
        passwordClearedHere = false
        onboardingPasswordAllowed = false
        return true
    }

    /**
     * 颁发一次性系统认证（强指纹 / 首次设置系统锁屏）挑战。
     * 系统锁屏仅允许用于尚未设过密码的首次设置，绝不能用于更换或清除已有密码。
     */
    @Synchronized
    fun issuePasswordOsAuthChallenge(kind: PasswordOsAuthKind): PasswordOsAuthChallenge {
        key ?: error("库已上锁，请先解锁")
        if (kind == PasswordOsAuthKind.DEVICE_CREDENTIAL) {
            check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码、强指纹或恢复码验证" }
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
        val startEpoch = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(passwordWrap.hasWrap()) { "当前未设置解锁密码" }
            unlockEpoch
        }
        if (oldPassword.isEmpty()) throw IllegalArgumentException(WRONG_OLD_PASSWORD)
        validateNewPassword(newPassword)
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
                passwordWrap.wrap(k, newPassword)
                passwordClearedHere = false
                onboardingPasswordAllowed = false
                true
            }
        } finally {
            unwrapped.fill(0)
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
        val startEpoch = synchronized(this) {
            key ?: error("库已上锁，请先解锁")
            check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
            unlockEpoch
        }
        if (recoveryCode.isBlank()) throw IllegalArgumentException(WRONG_RECOVERY_CODE)
        validateNewPassword(newPassword)
        val derived = try {
            unlockFromRecovery(recoveryCode)
        } catch (e: Exception) {
            throw IllegalArgumentException(WRONG_RECOVERY_CODE)
        }
        return try {
            synchronized(this) {
                val k = key ?: error("库已上锁，请先解锁")
                check(unlockEpoch == startEpoch) { "库已上锁，请重新验证" }
                check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码或强指纹验证" }
                if (!java.security.MessageDigest.isEqual(derived, k)) {
                    throw IllegalArgumentException(WRONG_RECOVERY_CODE)
                }
                if (!shouldCommit()) return false
                passwordWrap.wrap(k, newPassword)
                passwordClearedHere = false
                onboardingPasswordAllowed = false
                true
            }
        } finally {
            derived.fill(0)
        }
    }

    /**
     * 消费一次性系统认证挑战并设置/更换密码。
     * - [PasswordOsAuthKind.STRONG_BIOMETRIC]：可用于首次设置或更换已有密码；
     * - [PasswordOsAuthKind.DEVICE_CREDENTIAL]：仅允许当前无密码时的首次设置。
     */
    @Synchronized
    fun changePasswordWithOsAuth(
        challenge: PasswordOsAuthChallenge,
        newPassword: String,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        val k = key ?: error("库已上锁，请先解锁")
        check(challenge.repo === this && !challenge.consumed && challenge.epoch == unlockEpoch) {
            "身份验证已失效，请重新验证"
        }
        if (challenge.kind == PasswordOsAuthKind.DEVICE_CREDENTIAL) {
            check(!passwordWrap.hasWrap()) { "已有解锁密码，请使用旧密码、强指纹或恢复码验证" }
        }
        validateNewPassword(newPassword)
        challenge.consumed = true
        if (!shouldCommit()) return false
        passwordWrap.wrap(k, newPassword)
        passwordClearedHere = false
        onboardingPasswordAllowed = false
        return true
    }

    /** 消费一次性强指纹认证挑战并清除密码（绝不接受系统锁屏凭证）。 */
    @Synchronized
    fun clearPasswordWithOsAuth(
        challenge: PasswordOsAuthChallenge,
        shouldCommit: () -> Boolean = { true },
    ): Boolean {
        check(key != null) { "库已上锁，请先解锁" }
        check(challenge.kind == PasswordOsAuthKind.STRONG_BIOMETRIC) {
            "清除解锁密码需要旧密码、强指纹或恢复码验证"
        }
        check(challenge.repo === this && !challenge.consumed && challenge.epoch == unlockEpoch) {
            "身份验证已失效，请重新验证"
        }
        challenge.consumed = true
        if (!shouldCommit()) return false
        passwordWrap.clear()
        passwordClearedHere = true
        onboardingPasswordAllowed = false
        return true
    }

    fun passwordClearedExplicitly(): Boolean = passwordClearedHere

    fun unlockWithPassword(password: String) {
        val derived = try {
            passwordWrap.unwrap(password)
        } catch (e: Exception) {
            error("密码不对")
        }
        openWithDerived(derived, allowOnboardingIfNoPassword = false)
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
    private fun openWithDerived(derived: ByteArray, allowOnboardingIfNoPassword: Boolean) {
        val parsed = readFile()
        val plain = try {
            VaultCrypto.decryptVault(derived, VaultCrypto.unb64(parsed.nonce), VaultCrypto.unb64(parsed.ciphertext))
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        var decoded = try {
            VaultCodec.decodePlain(String(plain, Charsets.UTF_8))
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        } finally {
            plain.fill(0)
        }
        key?.fill(0)
        key = derived
        unlockEpoch++
        onboardingPasswordAllowed = allowOnboardingIfNoPassword && !passwordWrap.hasWrap()
        // 老库没有 vault_id：解锁时补一个并落盘，之后配对就能声明租户。
        if (decoded.vaultId.isBlank()) {
            decoded = decoded.copy(vaultId = UUID.randomUUID().toString())
            save(decoded)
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
    fun exportBytes(): ByteArray = file.readBytes()

    /** 已解锁时原子读出 (vault.eu1, password.wrap) 密文原文；锁着或没有库返回 null，锁库后绝不外传。 */
    @Synchronized
    fun exportPayloadIfUnlocked(): Pair<String, String>? {
        if (key == null || !file.exists()) return null
        return file.readText() to passwordWrap.wrapJson()
    }

    /**
     * 把远端密文库按条目合并进本地。全程在 repo 锁内：lock() 会等它做完再清钥匙和缓存，
     * 锁着时直接拒绝、不写库。远端解不开、格式不合法、库 id 不符一律拒收，本地原样不动。
     * 合并落盘不触发 onSaved：要不要上传由 VaultSyncer 自己决定，避免回环。
     */
    @Synchronized
    fun mergeRemote(blob: String): RemoteMerge {
        val k = key ?: return RemoteMerge.Locked
        val local = cache ?: return RemoteMerge.Locked
        val remote = try {
            decryptBlob(k, blob)
        } catch (e: Exception) {
            return RemoteMerge.Rejected
        }
        if (remote.vaultId.isNotBlank() && local.vaultId.isNotBlank() && remote.vaultId != local.vaultId) {
            return RemoteMerge.Rejected
        }
        val merged = VaultMerger.merge(local, remote)
        val localChanged = !VaultMerger.sameContent(merged.result, local)
        if (localChanged) save(merged.result, notifySaved = false)
        return RemoteMerge.Merged(
            stats = merged.stats,
            localChanged = localChanged,
            remoteBehind = !VaultMerger.sameContent(merged.result, remote),
            snapshot = file.readText() to passwordWrap.wrapJson(),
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

    /** password.wrap 原文（密文 JSON），桌面端同步解锁用；没设密码时给空串。 */
    fun passwordWrapJson(): String = passwordWrap.wrapJson()

    /**
     * 每次落盘完成后的回调（静默 vault 同步挂在上面）。
     * 约束：在 repo 锁内、写库线程上被调；回调里只能另起线程，不许回头调 @Synchronized 方法。
     */
    var onSaved: (() -> Unit)? = null

    @Synchronized
    fun importBytes(raw: ByteArray, recoveryCode: String) {
        val parsed = VaultCodec.parseFile(String(raw, Charsets.UTF_8))
        val recovery = VaultCrypto.normalizeRecovery(recoveryCode)
        val derived = try {
            VaultCrypto.deriveKey(recovery, VaultCrypto.unb64(parsed.salt), parsed.ops, parsed.memKiB)
        } finally {
            recovery.fill(0)
        }
        val plain = try {
            VaultCrypto.decryptVault(derived, VaultCrypto.unb64(parsed.nonce), VaultCrypto.unb64(parsed.ciphertext))
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        val decoded = try {
            VaultCodec.decodePlain(String(plain, Charsets.UTF_8))
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        } finally {
            plain.fill(0)
        }
        // 解密校验通过后才覆盖原库并作废旧密码包和旧指纹封存，避免输错恢复码毁掉原库。
        try {
            file.writeBytes(raw)
        } catch (e: Throwable) {
            derived.fill(0)
            throw e
        }
        passwordWrap.clear()
        wrap.clear()
        key?.fill(0)
        key = derived
        unlockEpoch++
        onboardingPasswordAllowed = true
        if (decoded.vaultId.isBlank()) {
            val withId = decoded.copy(vaultId = UUID.randomUUID().toString())
            save(withId)
        } else {
            cache = decoded
            onSaved?.invoke()
        }
    }

    @Synchronized
    private fun save(next: VaultPlaintext, notifySaved: Boolean = true) {
        val k = key ?: error("locked")
        val parsed = if (file.exists()) readFile() else VaultFile(salt = VaultCrypto.b64(ByteArray(16)), nonce = "", ciphertext = "")
        val salt = if (file.exists()) VaultCrypto.unb64(parsed.salt) else ByteArray(16).also { java.security.SecureRandom().nextBytes(it) }
        persist(k, salt, parsed.ops.takeIf { file.exists() } ?: 3, parsed.memKiB.takeIf { file.exists() } ?: 64 * 1024, next, notifySaved)
        cache = next
    }

    private fun persist(derived: ByteArray, salt: ByteArray, ops: Int, mem: Int, vault: VaultPlaintext, notifySaved: Boolean = true) {
        val plain = VaultCodec.encodePlain(vault).toByteArray(Charsets.UTF_8)
        val (nonce, ct) = try {
            VaultCrypto.encryptVault(derived, plain)
        } finally {
            plain.fill(0)
        }
        file.writeText(VaultCodec.encodeFile(VaultCrypto.b64(salt), VaultCrypto.b64(nonce), VaultCrypto.b64(ct), ops, mem))
        if (notifySaved) onSaved?.invoke()
    }

    private fun readFile(): VaultFile = VaultCodec.parseFile(file.readText())

    companion object {
        const val WRONG_OLD_PASSWORD = "旧密码不对，请再试一次"
        const val WRONG_RECOVERY_CODE = "恢复码不对，请检查后重试"
    }
}
