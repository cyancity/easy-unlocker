package io.github.cyancity.easyunlocker.crypto

import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/**
 * 用户自设的解锁密码 → Argon2id → AES-GCM 包裹 vault key，落 `password.wrap`。
 *
 * 与 KeystoreWrap（指纹/锁屏）并列的第二条解锁路径，相当于 Bitwarden 的主密码；
 * 恢复码仍是最终备份。密码只存 KDF 参数 + 包裹结果，不存本体；改密码只重包
 * vault key，不动 vault.eu1。换新库（create/importBytes）时旧 wrap 必须清掉，
 * 否则解出来的是上一个库的钥匙。
 */
class PasswordWrap(private val wrapFile: File) {
    /**
     * 单测注入点：造同目录临时文件。默认用随机名的普通文件；测试可换成抛错或只读目录里的文件，
     * 模拟临时文件写失败。
     */
    internal var createStagingFile: (File) -> File = { dir ->
        File.createTempFile(TMP_PREFIX, TMP_SUFFIX, dir)
    }

    /** 单测注入点：临时文件已 fsync、改名替换之前被调；测试可在这里模拟中途被杀/失败。 */
    internal var beforeReplaceForTest: (() -> Unit)? = null

    fun hasWrap(): Boolean = wrapFile.exists()

    /**
     * 计算新包并原子落盘（Argon2id 在调用线程跑，别持着仓库锁调）。
     * 新包先写同目录临时文件、fsync 后原子改名替换；失败清理临时文件，旧文件原样保留。
     */
    fun wrap(vaultKey: ByteArray, password: String) {
        writeContent(encrypt(vaultKey, password))
    }

    /**
     * 只算新包内容（Argon2id + AES-GCM 生成 v1 JSON 原文），完全不碰磁盘。
     * 返回内容与已发布版本字节格式一致：`v/kdf/salt/ops/memKiB/iv/ct`；派生密钥用完立即清零。
     */
    internal fun encrypt(vaultKey: ByteArray, password: String, ops: Int = OPS, memKiB: Int = MEM_KIB): String {
        val salt = ByteArray(16).also { SecureRandom().nextBytes(it) }
        val derived = derive(password, salt, ops, memKiB)
        return try {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(derived, "AES"))
            cipher.updateAAD(AAD)
            val iv = cipher.iv
            val ct = cipher.doFinal(vaultKey)
            JSONObject()
                .put("v", 1)
                .put("kdf", "argon2id")
                .put("salt", VaultCrypto.b64(salt))
                .put("ops", ops)
                .put("memKiB", memKiB)
                .put("iv", VaultCrypto.b64(iv))
                .put("ct", VaultCrypto.b64(ct))
                .toString()
        } finally {
            derived.fill(0)
        }
    }

    /**
     * 原子写入已算好的包内容：写同目录临时文件 → flush + fsync → 原子改名替换目标。
     * 任何一步失败都会清理临时文件并抛错，旧 password.wrap 保持原样不被截断。
     */
    internal fun writeContent(content: String) {
        val target = wrapFile.absoluteFile
        val dir = target.parentFile ?: throw IOException("password.wrap 没有所在目录")
        if (!dir.isDirectory && !dir.mkdirs()) throw IOException("无法创建目录：${dir.path}")
        // 顺手清掉上次进程被杀等原因残留的同前缀旧临时文件；只认自己造的名字，别的一概不碰。
        runCatching {
            dir.listFiles()?.forEach { f ->
                if (f.isFile && f.name.startsWith(TMP_PREFIX) && f.name.endsWith(TMP_SUFFIX)) runCatching { f.delete() }
            }
        }
        val tmp = createStagingFile(dir)
        if (tmp.absoluteFile.parentFile != dir) {
            runCatching { tmp.delete() }
            throw IOException("临时文件必须与 password.wrap 同目录")
        }
        val bytes = content.toByteArray(Charsets.UTF_8)
        var replaced = false
        try {
            FileOutputStream(tmp).use { out ->
                out.write(bytes)
                out.flush()
                out.fd.sync()
            }
            beforeReplaceForTest?.invoke()
            if (!tmp.renameTo(target)) throw IOException("写入 password.wrap 失败")
            replaced = true
            // 目录项本身也落盘（部分文件系统上改名后才写元数据）；失败不回头删已替换的新文件。
            runCatching {
                val fd = java.nio.channels.FileChannel.open(dir.toPath(), java.nio.file.StandardOpenOption.READ)
                fd.use { it.force(true) }
            }
        } finally {
            bytes.fill(0)
            if (!replaced) runCatching { tmp.delete() }
        }
    }

    /** 密码错 → AEADBadTagException（GCM mac 校验失败）。 */
    fun unwrap(password: String): ByteArray {
        val obj = JSONObject(wrapFile.readText())
        val derived = derive(
            password,
            VaultCrypto.unb64(obj.getString("salt")),
            obj.optInt("ops", OPS),
            obj.optInt("memKiB", MEM_KIB),
        )
        try {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(
                Cipher.DECRYPT_MODE,
                SecretKeySpec(derived, "AES"),
                GCMParameterSpec(128, VaultCrypto.unb64(obj.getString("iv"))),
            )
            cipher.updateAAD(AAD)
            return cipher.doFinal(VaultCrypto.unb64(obj.getString("ct")))
        } finally {
            derived.fill(0)
        }
    }

    fun clear() {
        wrapFile.delete()
    }

    /** 单测注入点：模拟旧密码包暂时删不掉（调用后文件仍在即可）。 */
    internal var clearAndVerifyHookForTest: (() -> Unit)? = null

    /** 清理旧密码包并确认文件真没了；删不掉返回 false，调用方保留导入标记下次重试。 */
    internal fun clearAndVerify(): Boolean {
        val hook = clearAndVerifyHookForTest
        if (hook != null) {
            runCatching { hook() }
        } else {
            runCatching { wrapFile.delete() }
        }
        return !wrapFile.exists()
    }

    /** wrap 文件原文（JSON 密文），同步给桌面端做本地解锁用；没有密码时给空串。 */
    fun wrapJson(): String = if (wrapFile.exists()) wrapFile.readText() else ""

    /** 当前 wrap 文件内容的 SHA-256 十六进制；文件不存在或读不到返回 null。用于写入前比对包是否被并发改过。 */
    internal fun contentDigest(): String? = runCatching {
        val md = java.security.MessageDigest.getInstance("SHA-256")
        if (!wrapFile.exists()) return null
        md.digest(wrapFile.readBytes()).joinToString("") { "%02x".format(it) }
    }.getOrNull()

    private fun derive(password: String, salt: ByteArray, ops: Int, memKiB: Int): ByteArray {
        val bytes = password.toByteArray(Charsets.UTF_8)
        return try {
            VaultCrypto.deriveKey(bytes, salt, ops, memKiB)
        } finally {
            bytes.fill(0)
        }
    }

    companion object {
        private const val TMP_PREFIX = "password.wrap."
        private const val TMP_SUFFIX = ".tmp"
        private const val OPS = 3
        private const val MEM_KIB = 64 * 1024
        private val AAD = "easy-unlocker-password-wrap".toByteArray(Charsets.UTF_8)
    }
}
