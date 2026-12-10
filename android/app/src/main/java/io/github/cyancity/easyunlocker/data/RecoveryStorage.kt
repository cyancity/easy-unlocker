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
) {
    val removedAny: Boolean get() = removedExternal || removedInternal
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

    fun purgeLegacyPlaintextFiles(internalDir: File, externalDocsDir: File?): RecoveryCleanupResult {
        val status = inspectLegacyPlaintextFiles(internalDir, externalDocsDir)
        var removedExternal = false
        var removedInternal = false
        val failed = mutableListOf<String>()

        fun wipeAndDelete(file: File): Boolean {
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
            if (!deleted && file.exists()) {
                failed += file.path
                return false
            }
            return true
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
