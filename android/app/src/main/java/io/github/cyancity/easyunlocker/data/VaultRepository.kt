package io.github.cyancity.easyunlocker.data

import android.content.Context
import android.os.Environment
import io.github.cyancity.easyunlocker.crypto.BoxPayload
import io.github.cyancity.easyunlocker.crypto.IntakeKey
import io.github.cyancity.easyunlocker.crypto.KeystoreWrap
import io.github.cyancity.easyunlocker.crypto.PasswordWrap
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.crypto.VaultFile
import io.github.cyancity.easyunlocker.crypto.VaultKeyWrap
import java.io.File
import java.util.UUID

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
    }

    fun isUnlocked(): Boolean = key != null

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
        passwordWrap.clear()
        wrap.clear()
        return if (sealBiometric) sealBiometricWrap() else BiometricSealOutcome.NotAttempted
    }

    fun unlock(recoveryCode: String) {
        openWithDerived(unlockFromRecovery(recoveryCode))
    }

    fun unlockWithFingerprint() {
        if (wrap.hasWrap()) {
            openWithDerived(wrap.unwrap())
            return
        }
        error("还没有指纹封存，请用恢复码或解锁密码解锁一次")
    }

    fun hasPassword(): Boolean = passwordWrap.hasWrap()

    /** 设/改解锁密码：只重包内存里的 vault key，不重加密条目，所以要先解锁。 */
    @Synchronized
    fun setPassword(password: String) {
        val k = key ?: error("locked")
        require(password.isNotBlank()) { "密码不能为空" }
        require(password.length >= VaultAuthFlow.MIN_PASSWORD_LENGTH) {
            "解锁密码至少 ${VaultAuthFlow.MIN_PASSWORD_LENGTH} 位"
        }
        passwordWrap.wrap(k, password)
        passwordClearedHere = false
    }

    /** 清解锁密码同样要先解锁：锁屏上残留的弹层不能删掉密码包。 */
    @Synchronized
    fun clearPassword() {
        key ?: error("库已上锁，请先解锁")
        passwordWrap.clear()
        passwordClearedHere = true
    }

    fun passwordClearedExplicitly(): Boolean = passwordClearedHere

    fun unlockWithPassword(password: String) {
        val derived = try {
            passwordWrap.unwrap(password)
        } catch (e: Exception) {
            error("密码不对")
        }
        openWithDerived(derived)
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
    private fun openWithDerived(derived: ByteArray) {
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
        // 老库没有 vault_id：解锁时补一个并落盘，之后配对就能声明租户。
        if (decoded.vaultId.isBlank()) {
            decoded = decoded.copy(vaultId = UUID.randomUUID().toString())
            save(decoded)
        }
        cache = decoded
    }

    /** 租户锚点（库 UUID）；锁着时拿不到，返回空串由 Broker 归 default 租户。 */
    fun vaultId(): String = cache?.vaultId ?: ""

    /** 当前租户写入入口公钥；私钥派生后只在这支调用里短暂存在。 */
    @Synchronized
    fun intakePublicKey(): String {
        val k = key ?: error("locked")
        val keyCopy = k.copyOf()
        var pair: IntakeKey.Pair? = null
        try {
            pair = IntakeKey.derive(keyCopy, vaultId())
            return pair.publicBase64()
        } finally {
            keyCopy.fill(0)
            pair?.clear()
        }
    }

    /**
     * 解开 mode=put 密封载荷。返回的字节由调用方拥有并清零；
     * vault key 与 intake 私钥都不离开本方法。
     */
    @Synchronized
    fun openPutEnvelope(binding: String, envelope: String): ByteArray {
        val k = key ?: error("locked")
        val keyCopy = k.copyOf()
        var pair: IntakeKey.Pair? = null
        try {
            pair = IntakeKey.derive(keyCopy, vaultId())
            return BoxPayload.open(pair.privateKey, binding, envelope)
        } finally {
            keyCopy.fill(0)
            pair?.clear()
        }
    }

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
    fun add(name: String, secret: String, note: String = "", aliases: List<String> = emptyList(), extra: Map<String, String> = emptyMap()) {
        val vault = cache ?: error("locked")
        val trimmed = name.trim()
        require(trimmed.isNotBlank()) { "名称不能为空" }
        requireNotReserved(trimmed)
        val cleanAliases = aliases.map { it.trim() }.filter { it.isNotEmpty() }
        cleanAliases.forEach { requireNotReserved(it) }
        require(secret.isNotBlank() || note.isNotBlank()) { "密码和备注至少填一个" }
        val names = vault.items.flatMap { listOf(it.name) + it.aliases }.map { it.lowercase() }.toMutableSet()
        require(trimmed.lowercase() !in names) { "名称或别名重复" }
        val seen = mutableSetOf(trimmed.lowercase())
        cleanAliases.forEach {
            require(seen.add(it.lowercase())) { "名称或别名重复" }
            require(it.lowercase() !in names) { "名称或别名重复" }
        }
        val id = UUID.randomUUID().toString()
        val next = vault.copy(items = vault.items + VaultItem(id, trimmed, cleanAliases, secret, note, nextStamp(vault, id), extra = extra))
        save(next)
    }

    /** mode=put 新增判定与插入必须在同一把 repo 锁里，避免两个并发写入都误判为新增。 */
    @Synchronized
    fun addIfAbsent(name: String, secret: String, note: String = "", aliases: List<String> = emptyList(), extra: Map<String, String> = emptyMap()): VaultItem? {
        val vault = cache ?: error("locked")
        val lookup = name.trim().lowercase()
        val exists = vault.items.any { it.name.lowercase() == lookup || it.aliases.any { a -> a.lowercase() == lookup } }
        if (exists) return null
        add(name, secret, note, aliases, extra)
        return cache?.items?.firstOrNull { it.name.equals(name.trim(), ignoreCase = true) }
    }

    @Synchronized
    /** [extra] 不为空时连 extra 一起换（编辑页改用途）；null = extra 原样。 */
    fun update(id: String, name: String, secret: String, note: String = "", extra: ((Map<String, String>) -> Map<String, String>)? = null, aliases: List<String>? = null) {
        val vault = cache ?: error("locked")
        val trimmed = name.trim()
        require(trimmed.isNotBlank()) { "名称不能为空" }
        requireNotReserved(trimmed)
        require(secret.isNotBlank() || note.isNotBlank()) { "密码和备注至少填一个" }
        val taken = vault.items.filter { it.id != id }.flatMap { listOf(it.name) + it.aliases }.map { it.lowercase() }
        require(trimmed.lowercase() !in taken) { "名称或别名重复" }
        val cleanAliases = aliases?.map { it.trim() }?.filter { it.isNotEmpty() }
        cleanAliases?.forEach {
            requireNotReserved(it)
            require(it.lowercase() !in taken) { "名称或别名重复" }
        }
        cleanAliases?.let { list ->
            val seen = mutableSetOf(trimmed.lowercase())
            list.forEach { require(seen.add(it.lowercase())) { "名称或别名重复" } }
        }
        save(vault.copy(items = vault.items.map {
            if (it.id == id) {
                it.copy(name = trimmed, secret = secret, note = note, extra = extra?.invoke(it.extra) ?: it.extra, aliases = cleanAliases ?: it.aliases, updatedAt = nextStamp(vault, id))
            } else {
                it
            }
        }))
    }

    /** 只改条目 extra（用途、排序首字母这类桌面元数据），名字、值、别名不动；没变就不写盘。 */
    @Synchronized
    fun updateExtra(id: String, transform: (Map<String, String>) -> Map<String, String>) {
        val vault = cache ?: error("locked")
        val existing = vault.items.firstOrNull { it.id == id } ?: error("这条凭据已经不在了")
        val next = transform(existing.extra)
        if (next == existing.extra) return
        save(vault.copy(items = vault.items.map {
            if (it.id == id) it.copy(extra = next, updatedAt = nextStamp(vault, id)) else it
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

    /** 当前明文结构（不可变数据类）；只给 VaultSyncer 做乐观锁写入，UI 仍走具体 add/update。 */
    @Synchronized
    fun plaintextIfUnlocked(): VaultPlaintext? = if (key == null) null else cache

    /**
     * 用当前 vault key 加密一份候选明文但不落盘、不改缓存。
     * 乐观锁推送必须先拿远端确认；直接改本地再上传会在 409 时无法干净重放写入意图。
     */
    @Synchronized
    fun encodePayloadIfUnlocked(next: VaultPlaintext): String? {
        val k = key ?: return null
        val parsed = if (file.exists()) readFile() else VaultFile(salt = VaultCrypto.b64(ByteArray(16)), nonce = "", ciphertext = "")
        val salt = if (file.exists()) VaultCrypto.unb64(parsed.salt) else ByteArray(16).also { java.security.SecureRandom().nextBytes(it) }
        val plain = VaultCodec.encodePlain(next).toByteArray(Charsets.UTF_8)
        val (nonce, ct) = try {
            VaultCrypto.encryptVault(k, plain)
        } finally {
            plain.fill(0)
        }
        return VaultCodec.encodeFile(
            VaultCrypto.b64(salt),
            VaultCrypto.b64(nonce),
            VaultCrypto.b64(ct),
            parsed.ops.takeIf { file.exists() } ?: 3,
            parsed.memKiB.takeIf { file.exists() } ?: 64 * 1024,
        )
    }

    /**
     * 远端已接受 [encoded] 后采纳候选明文。返回 null = 已锁；false = 期间有别的本地写入，
     * 调用方要重新同步/合并，绝不能直接覆盖那份更新。
     */
    @Synchronized
    fun adoptEncodedIfUnlocked(expectedBase: VaultPlaintext, next: VaultPlaintext, encoded: String): Boolean? {
        if (key == null) return null
        if (cache != expectedBase) return false
        file.writeText(encoded)
        cache = next
        return true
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
}
