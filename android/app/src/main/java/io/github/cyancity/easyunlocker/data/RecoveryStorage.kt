package io.github.cyancity.easyunlocker.data

import java.io.File
import java.io.RandomAccessFile

data class RecoveryCleanupResult(
    val removedExternal: Boolean = false,
    val removedInternal: Boolean = false,
    val failedPaths: List<String> = emptyList(),
) {
    val removedAny: Boolean get() = removedExternal || removedInternal
}

/**
 * Legacy plaintext recovery file cleanup and explicit user-initiated export formatting.
 *
 * Recovery codes must never be written automatically to external Documents or internal plaintext files.
 */
object RecoveryStorage {
    const val EXTERNAL_FILENAME = "easy-unlocker-recovery.txt"
    const val LEGACY_INTERNAL_FILENAME = "recovery.txt"

    fun purgeLegacyPlaintextFiles(internalDir: File, externalDocsDir: File?): RecoveryCleanupResult {
        var removedExternal = false
        var removedInternal = false
        val failed = mutableListOf<String>()
        val visited = mutableSetOf<String>()

        fun wipeAndDelete(file: File): Boolean {
            if (!file.exists() || !file.isFile) return false
            val key = runCatching { file.canonicalPath }.getOrElse { file.absolutePath }
            if (!visited.add(key)) return false
            runCatching {
                val len = file.length().coerceAtLeast(64L).coerceAtMost(1024L * 1024L).toInt()
                RandomAccessFile(file, "rw").use { raf ->
                    raf.seek(0L)
                    raf.write(ByteArray(len))
                    raf.fd.sync()
                }
            }
            val deleted = runCatching { file.delete() }.getOrDefault(false)
            if (!deleted && file.exists()) {
                failed += file.name
                return false
            }
            return true
        }

        externalDocsDir?.let { dir ->
            if (wipeAndDelete(File(dir, EXTERNAL_FILENAME))) {
                removedExternal = true
            }
        }
        if (wipeAndDelete(File(internalDir, EXTERNAL_FILENAME))) {
            removedExternal = true
        }
        if (wipeAndDelete(File(internalDir, LEGACY_INTERNAL_FILENAME))) {
            removedInternal = true
        }
        return RecoveryCleanupResult(
            removedExternal = removedExternal,
            removedInternal = removedInternal,
            failedPaths = failed,
        )
    }

    fun formatExportContent(recoveryCode: String): String = recoveryCode.trim() + "\n"
}
