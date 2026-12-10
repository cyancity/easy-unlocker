package io.github.cyancity.easyunlocker.data

import org.json.JSONArray
import org.json.JSONObject
import java.io.OutputStreamWriter
import java.net.HttpURLConnection
import java.net.URL

class BrokerClient(
    var brokerUrl: String,
    var deviceToken: String,
) : VaultRemote {
    fun pair(pairingToken: String, name: String, vaultId: String = ""): String {
        val body = JSONObject().put("name", name).put("vault_id", vaultId).toString()
        val raw = request("POST", "/v1/device/pair", body, pairingToken)
        return JSONObject(raw).getString("device_token")
    }

    fun pending(): List<PendingRequest> {
        val raw = request("GET", "/v1/device/pending", null, deviceToken)
        return parsePendingJson(raw)
    }

    fun registerPushToken(pushToken: String) {
        if (pushToken.isBlank()) return
        request("POST", "/v1/device/push-token", JSONObject().put("token", pushToken).toString(), deviceToken)
    }

    fun decide(requestId: String, decision: String, payload: String?) {
        val body = JSONObject().put("decision", decision)
        if (!payload.isNullOrBlank()) body.put("payload", payload)
        request("POST", "/v1/decision/$requestId", body.toString(), deviceToken)
    }

    /**
     * 生成一次性配对码（10 分钟）。返回 码 to 过期时刻（epoch 毫秒）。
     * role：requester（默认，给 easyGet 取凭据）/ approver（桌面批准端，能批准也能发请求）。
     */
    fun createPairCode(role: String = "requester"): Pair<String, Long> {
        val raw = request("POST", "/v1/device/pair-code", JSONObject().put("role", role).toString(), deviceToken)
        val o = JSONObject(raw)
        val expiresAt = runCatching { java.time.Instant.parse(o.getString("expires_at")).toEpochMilli() }.getOrDefault(0L)
        return o.getString("code") to expiresAt
    }

    /**
     * 扫码配对：把桌面 QR 里的 session + 公钥交给 broker。
     * broker 在本租户下创建设备，令牌用桌面公钥密封后挂到 session 下等桌面来取。
     * role 默认 approver（桌面批准端）；想要桌面只取凭据可传 requester。
     */
    fun pairOffer(session: String, pub: String, name: String, role: String = "approver") {
        val body = JSONObject()
            .put("session", session)
            .put("pub", pub)
            .put("name", name)
            .put("role", role)
            .toString()
        request("POST", "/v1/pair/offer", body, deviceToken)
    }

    /** 已配对设备列表（不含令牌本体）。 */
    fun devices(): List<PairedDevice> {
        val raw = request("GET", "/v1/device/devices", null, deviceToken)
        val arr = JSONObject(raw).optJSONArray("devices") ?: JSONArray()
        return buildList {
            for (i in 0 until arr.length()) {
                val o = arr.getJSONObject(i)
                add(
                    PairedDevice(
                        id = o.optString("id"),
                        name = o.optString("name"),
                        createdAt = o.optString("created_at"),
                        lastUsedAt = if (o.isNull("last_used_at")) "" else o.optString("last_used_at"),
                        expiresAt = o.optString("expires_at"),
                        current = o.optBoolean("current"),
                        role = o.optString("role"),
                    )
                )
            }
        }
    }

    /** 撤销一台设备（可以是当前这台 = 登出）。 */
    fun revokeDevice(id: String) {
        request("POST", "/v1/device/revoke", JSONObject().put("id", id).toString(), deviceToken)
    }

    /** 给一台设备改名（同租户内，可以是当前这台）。 */
    fun renameDevice(id: String, name: String) {
        request("POST", "/v1/device/rename", JSONObject().put("id", id).put("name", name).toString(), deviceToken)
    }

    /** 拉本租户的整库密文；sinceRev 非空时版本没变的新 Broker 回 304。 */
    override fun fetch(sinceRev: Long?): VaultPull {
        val path = if (sinceRev != null) "/v1/vault?since_rev=$sinceRev" else "/v1/vault"
        val (code, text) = exchange("GET", path, null, deviceToken)
        return parseVaultPull(code, text)
    }

    /**
     * 把整库密文推到本租户：blob = vault.eu1 原文（已是密文 JSON），
     * wrap = password.wrap（密码包裹的 vault key，可选）。broker 只保管不解读。
     * expectedRev 只在 Broker 报过 rev 后才带：老 worker 见到不认识的字段会整个拒收。
     */
    override fun upload(blob: String, wrap: String, expectedRev: Long?): VaultPush {
        val body = JSONObject().put("blob", blob)
        if (wrap.isNotBlank()) body.put("wrap", wrap)
        if (expectedRev != null) body.put("expected_rev", expectedRev)
        val (code, text) = exchange("POST", "/v1/vault", body.toString(), deviceToken)
        return parseVaultPush(code, text)
    }

    /** 给当前设备续期 180 天，返回新的过期时间。 */
    fun renewDevice(): String {
        val raw = request("POST", "/v1/device/renew", "{}", deviceToken)
        return JSONObject(raw).optString("expires_at")
    }

    /** 生成或轮换本租户的推送加入链接，返回 (joinId, createdAt)。 */
    fun createJoinLink(rotate: Boolean = false): Pair<String, String> {
        val body = JSONObject().put("rotate", rotate).toString()
        val raw = request("POST", "/v1/device/join-link", body, deviceToken)
        val o = JSONObject(raw)
        return o.getString("join_id") to o.optString("created_at")
    }

    /** 作废本租户的推送加入链接。 */
    fun deleteJoinLink() {
        request("DELETE", "/v1/device/join-link", null, deviceToken)
    }

    /** 拉取本租户待处理的设备加入申请。 */
    fun joinRequests(): List<JoinRequest> {
        val raw = request("GET", "/v1/device/join-requests", null, deviceToken)
        val arr = JSONArray(raw)
        return buildList {
            for (i in 0 until arr.length()) {
                val o = arr.getJSONObject(i)
                add(
                    JoinRequest(
                        id = o.optString("id"),
                        session = o.optString("session"),
                        pub = o.optString("pub"),
                        brokerNonce = o.optString("broker_nonce"),
                        name = o.optString("name"),
                        remoteIp = o.optString("remote_ip"),
                        receivedAt = o.optString("received_at"),
                        expiresAt = o.optString("expires_at"),
                    )
                )
            }
        }
    }

    /** 批准或拒绝一条加入申请；批准时传回手机端核对过校验码的 pub。 */
    fun decideJoinRequest(id: String, decision: String, pub: String = "") {
        val body = JSONObject().put("decision", decision)
        if (pub.isNotBlank()) body.put("pub", pub)
        request("POST", "/v1/device/join-requests/$id", body.toString(), deviceToken)
    }

    companion object {
        internal fun parseVaultPull(code: Int, text: String): VaultPull = when (code) {
            304 -> VaultPull.NotModified
            404 -> VaultPull.Missing
            in 200..299 -> {
                val o = JSONObject(text)
                val blob = optStringStrict(o, "blob")
                require(blob.isNotBlank()) { "Broker 返回的库为空" }
                VaultPull.Fetched(blob, optStringStrict(o, "wrap"), parseRev(o))
            }
            else -> throw RuntimeException("Broker $code")
        }

        internal fun parseVaultPush(code: Int, text: String): VaultPush = when (code) {
            in 200..299 -> VaultPush.Stored(runCatching { parseRev(JSONObject(text)) }.getOrNull())
            409 -> VaultPush.Conflict(runCatching { parseRev(JSONObject(text)) }.getOrNull())
            else -> throw RuntimeException("Broker $code")
        }

        /** rev 是非负整数；老 Broker 不带这个字段，返回 null。 */
        private fun parseRev(o: JSONObject): Long? = when (val raw = o.opt("rev")) {
            is Int -> raw.toLong()
            is Long -> raw
            is Number -> raw.toDouble().takeIf { it % 1.0 == 0.0 }?.toLong()
            is String -> raw.toLongOrNull()
            else -> null
        }?.takeIf { it >= 0 }

        private fun optStringStrict(o: JSONObject, key: String): String =
            (o.opt(key) as? String).orEmpty()

        internal fun parsePendingJson(raw: String): List<PendingRequest> {
            val arr = JSONArray(raw)
            return buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    add(
                        PendingRequest(
                            request_id = optStringStrict(o, "request_id"),
                            item = optStringStrict(o, "item"),
                            mode = optStringStrict(o, "mode"),
                            purpose = optStringStrict(o, "purpose"),
                            ttl = o.optInt("ttl"),
                            target = optStringStrict(o, "target"),
                            requester = optStringStrict(o, "requester"),
                            expires_at = optStringStrict(o, "expires_at"),
                            state = optStringStrict(o, "state"),
                            seal_public_key = optStringStrict(o, "seal_public_key"),
                            delivery = optStringStrict(o, "delivery"),
                            field = optStringStrict(o, "field"),
                            public_key = optStringStrict(o, "public_key"),
                            ssh_user = optStringStrict(o, "ssh_user"),
                            cert_ttl = o.optInt("cert_ttl"),
                            items = parseBundleItems(o.optJSONArray("items")),
                            lease_ttl = BundleWire.clampLeaseTtl(o.optInt("lease_ttl")),
                        )
                    )
                }
            }
        }

        private fun parseBundleItems(arr: JSONArray?): List<BundleRequestItem> {
            if (arr == null) return emptyList()
            return buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    add(
                        BundleRequestItem(
                            env = optStringStrict(o, "env"),
                            item = optStringStrict(o, "item"),
                            field = optStringStrict(o, "field"),
                        )
                    )
                }
            }
        }
    }

    private fun request(method: String, path: String, body: String?, bearer: String): String {
        val (code, text) = exchange(method, path, body, bearer)
        if (code !in 200..299) throw RuntimeException("Broker $code $text")
        return text
    }

    private fun exchange(method: String, path: String, body: String?, bearer: String): Pair<Int, String> {
        val url = URL(brokerUrl.trimEnd('/') + path)
        val conn = (url.openConnection() as HttpURLConnection).apply {
            requestMethod = method
            connectTimeout = 15000
            readTimeout = 15000
            setRequestProperty("Authorization", "Bearer $bearer")
            if (body != null) {
                doOutput = true
                setRequestProperty("Content-Type", "application/json")
            }
        }
        if (body != null) {
            OutputStreamWriter(conn.outputStream, Charsets.UTF_8).use { it.write(body) }
        }
        val code = conn.responseCode
        val stream = if (code in 200..299) conn.inputStream else conn.errorStream
        val text = stream?.bufferedReader()?.use { it.readText() }.orEmpty()
        return code to text
    }
}
