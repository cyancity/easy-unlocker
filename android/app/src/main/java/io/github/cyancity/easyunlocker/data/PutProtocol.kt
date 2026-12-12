package io.github.cyancity.easyunlocker.data

import org.json.JSONObject
import org.json.JSONTokener
import java.math.BigInteger
import java.nio.ByteBuffer
import java.nio.charset.CodingErrorAction

/** Plaintext shape sealed to the tenant intake key for mode=put. Never log or place in UiState. */
data class PutPayload(
    val item: String,
    val aliases: List<String>,
    val category: String,
    val field: String,
    val value: String,
    val createdAt: Long,
    val filename: String,
    val contentType: String,
    val onConflict: String,
    val origin: String,
    /** Receipt public key bound into the sealed payload; approver requires it to equal the outer request seal_public_key. */
    val sealPublicKey: String = "",
) {
    val valueBytes: Int get() = value.toByteArray(Charsets.UTF_8).size

    fun preview(): PutPreview = PutPreview(
        item = item,
        aliases = aliases,
        category = category,
        field = field,
        valueBytes = valueBytes,
        filename = filename,
        contentType = contentType,
        onConflict = onConflict,
        origin = origin,
    )
}

/** Approval-card metadata. Deliberately no value and no plaintext prefix. */
data class PutPreview(
    val item: String,
    val aliases: List<String>,
    val category: String,
    val field: String,
    val valueBytes: Int,
    val filename: String,
    val contentType: String,
    val onConflict: String,
    val origin: String,
)

object PutProtocol {
    const val CONFLICT_FAIL = "fail"
    const val CONFLICT_SKIP = "skip"
    const val CONFLICT_OVERWRITE = "overwrite"
    const val ACTION_ADDED = "added"
    const val ACTION_UPDATED = "updated"
    const val ACTION_SKIPPED = "skipped"
    const val DECISION_KIND_PUT_RECEIPT = "put_receipt"
    const val MAX_PLAINTEXT_BYTES = 128 * 1024
    const val MAX_CLOCK_SKEW_SECONDS = 300L
    private const val MAX_SAFE_INTEGER = (1L shl 53) - 1
    private val CATEGORIES = setOf("login", "totp", "api", "token", "db", "key")
    private val KEYS = setOf("v", "kind", "item", "aliases", "category", "field", "value", "created_at", "filename", "content_type", "on_conflict", "origin", "seal_public_key")

    fun binding(requestKey: String): String = "easy-unlocker/v1/put/$requestKey"

    /** Strictly decode and validate the opened payload. Error text never includes the secret value. */
    fun decodePayload(raw: ByteArray): PutPayload {
        val text = strictUtf8(raw)
        val obj = try {
            val tokener = JSONTokener(text)
            val parsed = JSONObject(tokener)
            if (tokener.nextClean().code != 0) throw IllegalArgumentException("trailing data")
            parsed
        } catch (e: Exception) {
            throw IllegalArgumentException("payload is not a valid put JSON")
        }
        obj.keys().forEach { key -> if (key !in KEYS) throw IllegalArgumentException("payload has an unknown field") }
        // v2 binds seal_public_key into the sealed payload (Go PutPayloadVersion);
        // v1 payloads are rejected explicitly by version on every approver.
        if (strictInt(obj, "v") != 2L) throw IllegalArgumentException("unsupported put payload version")
        if (strictString(obj, "kind") != "put") throw IllegalArgumentException("unexpected put payload kind")
        val payload = PutPayload(
            item = strictString(obj, "item"),
            aliases = strictStringArray(obj, "aliases"),
            category = strictString(obj, "category"),
            field = strictString(obj, "field"),
            value = strictString(obj, "value"),
            createdAt = strictInt(obj, "created_at"),
            filename = optStrictString(obj, "filename"),
            contentType = optStrictString(obj, "content_type"),
            onConflict = strictString(obj, "on_conflict"),
            origin = optStrictString(obj, "origin"),
            sealPublicKey = optStrictString(obj, "seal_public_key"),
        )
        validate(payload)
        return payload
    }

    fun validate(p: PutPayload) {
        validateName(p.item, "item")
        require(p.aliases.size <= 8) { "too many aliases" }
        val seen = mutableListOf(p.item)
        p.aliases.forEachIndexed { index, alias ->
            validateName(alias, "alias")
            require(seen.none { it.equals(alias, ignoreCase = true) }) { "aliases[$index] duplicates item or alias" }
            seen += alias
        }
        require(p.category in CATEGORIES) { "category is invalid" }
        require(p.field == VaultField.PASSWORD || p.field == VaultField.NOTE) { "field is invalid" }
        require(p.value.isNotEmpty() && trimUnicodeWhitespace(p.value).isNotEmpty()) { "value is required" }
        require(!p.value.contains('\u0000')) { "value must not contain NUL" }
        require(p.valueBytes <= MAX_PLAINTEXT_BYTES) { "value is too large" }
        require(p.createdAt > 0 && p.createdAt <= MAX_SAFE_INTEGER) { "created_at is invalid" }
        validateNoControl(p.filename, "filename", 255)
        if (p.filename.isNotEmpty()) {
            require(p.filename != "." && p.filename != ".." && !p.filename.any { it == '/' || it == '\\' }) { "filename must be a plain base name" }
        }
        validateNoControl(p.contentType, "content_type", 128)
        require(p.onConflict == CONFLICT_FAIL || p.onConflict == CONFLICT_SKIP || p.onConflict == CONFLICT_OVERWRITE) { "on_conflict is invalid" }
        validateNoControl(p.origin, "origin", 128)
        validateNoControl(p.sealPublicKey, "seal_public_key", 128)
    }

    /** Approval-side freshness check in addition to shape validation. */
    fun validateFreshness(p: PutPayload, nowUnixSeconds: Long) {
        validate(p)
        val delta = kotlin.math.abs(nowUnixSeconds - p.createdAt)
        require(delta <= MAX_CLOCK_SKEW_SECONDS) { "put payload is outside the freshness window" }
    }

    fun validateForRequest(p: PutPayload, outerItem: String) {
        validate(p)
        require(p.item == outerItem) { "put payload item does not match request item" }
    }

    fun encodeReceipt(item: String, field: String, action: String, vaultRev: Long): ByteArray {
        validateName(item, "item")
        require(action == ACTION_ADDED || action == ACTION_UPDATED || action == ACTION_SKIPPED) { "receipt action is invalid" }
        require(field == VaultField.PASSWORD || field == VaultField.NOTE) { "receipt field is invalid" }
        require(vaultRev >= 0 && vaultRev <= MAX_SAFE_INTEGER && (action == ACTION_SKIPPED || vaultRev > 0)) { "receipt vault_rev is invalid" }
        val obj = JSONObject()
            .put("v", 1)
            .put("kind", "put_receipt")
            .put("item", item)
            .put("field", field)
            .put("action", action)
        if (vaultRev > 0) obj.put("vault_rev", vaultRev)
        return obj.toString().toByteArray(Charsets.UTF_8)
    }

    private fun validateName(name: String, what: String) {
        require(trimSpaceOrFormat(name) == name && trimUnicodeWhitespace(name) == name && trimSpaceOrFormat(name).isNotEmpty()) { "$what is invalid" }
        require(name.toByteArray(Charsets.UTF_8).size <= 200) { "$what is too long" }
        require(!name.startsWith("#") && !ReservedItem.isReserved(name)) { "$what cannot be a reserved name" }
        require(!hasControlOrFormat(name)) { "$what contains control or format characters" }
    }

    private fun validateNoControl(value: String, what: String, maxBytes: Int) {
        require(value.toByteArray(Charsets.UTF_8).size <= maxBytes) { "$what is too long" }
        require(!hasControlOrFormat(value)) { "$what contains control or format characters" }
    }

    private fun hasControlOrFormat(value: String): Boolean {
        var i = 0
        while (i < value.length) {
            val ch = value[i]
            if (Character.isISOControl(ch) || Character.getType(ch.code) == Character.FORMAT.toInt()) return true
            // Reject unpaired surrogates: Go strings cannot carry them either.
            if (ch.isHighSurrogate()) {
                if (i + 1 >= value.length || !value[i + 1].isLowSurrogate()) return true
                i++
            } else if (ch.isLowSurrogate()) {
                return true
            }
            i++
        }
        return false
    }

    private fun isSpaceOrFormat(ch: Char): Boolean =
        Character.isWhitespace(ch) || Character.isSpaceChar(ch) || Character.isISOControl(ch) ||
            Character.getType(ch.code) == Character.FORMAT.toInt() || ch == '\u0085' || ch == '\ufeff'

    private fun trimSpaceOrFormat(value: String): String = value.trim { ch -> isSpaceOrFormat(ch) }

    private fun trimUnicodeWhitespace(value: String): String = value.trim { ch ->
        Character.isWhitespace(ch) || Character.isSpaceChar(ch) || ch == '\u0085'
    }

    private fun strictUtf8(raw: ByteArray): String {
        val decoder = Charsets.UTF_8.newDecoder()
            .onMalformedInput(CodingErrorAction.REPORT)
            .onUnmappableCharacter(CodingErrorAction.REPORT)
        return try {
            decoder.decode(ByteBuffer.wrap(raw)).toString()
        } catch (e: Exception) {
            throw IllegalArgumentException("payload must be valid UTF-8")
        }
    }

    private fun strictString(obj: JSONObject, key: String): String {
        val value = obj.opt(key) ?: throw IllegalArgumentException("$key is required")
        return value as? String ?: throw IllegalArgumentException("$key must be a string")
    }

    private fun optStrictString(obj: JSONObject, key: String): String {
        if (!obj.has(key) || obj.isNull(key)) return ""
        return strictString(obj, key)
    }

    private fun strictStringArray(obj: JSONObject, key: String): List<String> {
        if (!obj.has(key) || obj.isNull(key)) return emptyList()
        val arr = obj.optJSONArray(key) ?: throw IllegalArgumentException("$key must be an array")
        return buildList {
            for (i in 0 until arr.length()) {
                add(arr.opt(i) as? String ?: throw IllegalArgumentException("$key entries must be strings"))
            }
        }
    }

    /** Go encoding/json integer fields reject 1.0, 1e0, strings, booleans and null even when numerically integral. */
    private fun strictInt(obj: JSONObject, key: String): Long {
        val value = obj.opt(key) ?: throw IllegalArgumentException("$key is required")
        val n = when (value) {
            is Int -> value.toLong()
            is Long -> value
            is BigInteger -> runCatching { value.longValueExact() }.getOrNull()
            else -> null
        } ?: throw IllegalArgumentException("$key must be an integer")
        require(n in -MAX_SAFE_INTEGER..MAX_SAFE_INTEGER) { "$key must be an integer" }
        return n
    }
}
