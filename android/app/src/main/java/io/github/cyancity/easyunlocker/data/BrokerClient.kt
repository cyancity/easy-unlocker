package io.github.cyancity.easyunlocker.data

import org.json.JSONArray
import org.json.JSONObject
import java.io.OutputStreamWriter
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder

class BrokerClient(
    var brokerUrl: String,
    var deviceToken: String,
    private val connectTimeoutMs: Int = 15000,
    private val readTimeoutMs: Int = 15000,
) : PutApprovalRemote {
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

    fun decide(requestId: String, decision: String, payload: String?, leaseGrants: List<LeaseGrant> = emptyList()) {
        val body = buildDecisionBody(decision, payload, leaseGrants)
        request("POST", decisionPath(requestId), body, deviceToken)
    }

    override fun denyRequest(requestId: String) {
        decide(requestId, "deny", null)
    }

    /** mode=put 的密封入库回执；decision_kind 是能力证明，普通读取审批不能冒充。 */
    override fun decidePutReceipt(requestId: String, payload: String) {
        val body = JSONObject()
            .put("decision", "approve")
            .put("decision_kind", PutProtocol.DECISION_KIND_PUT_RECEIPT)
            .put("payload", payload)
            .toString()
        request("POST", decisionPath(requestId), body, deviceToken)
    }

    /** 当前租户已登记的写入入口公钥；404 = 还没登记。 */
    fun intakeKey(): String? {
        val (code, text) = exchange("GET", "/v1/vault/intake-key", null, deviceToken)
        return when (code) {
            404 -> null
            in 200..299 -> JSONObject(text).optString("intake_pub")
            else -> throw BrokerHttpException(code, text)
        }
    }

    /** 登记或显式轮换租户写入入口公钥；私钥只留在各批准端内存里。 */
    fun putIntakeKey(intakePub: String, replace: Boolean) {
        val body = JSONObject().put("intake_pub", intakePub)
        if (replace) body.put("replace", true)
        request("PUT", "/v1/vault/intake-key", body.toString(), deviceToken)
    }

    /** 新增入库后的元数据审计；绝不携带值、filename 或内容。 */
    override fun reportVaultWrite(audit: VaultWriteAudit) {
        val body = JSONObject()
            .put("request_id", audit.requestId)
            .put("item", audit.item)
            .put("field", audit.field)
            .put("action", audit.action)
            .put("vault_rev", audit.vaultRev)
        if (audit.vaultItemId.isNotBlank()) body.put("vault_item_id", audit.vaultItemId)
        if (audit.requesterDeviceId.isNotBlank()) body.put("requester_device_id", audit.requesterDeviceId)
        if (audit.requesterDeviceName.isNotBlank()) body.put("requester_device_name", audit.requesterDeviceName)
        if (audit.writtenAt.isNotBlank()) body.put("written_at", audit.writtenAt)
        request("POST", "/v1/audit/vault-write", body.toString(), deviceToken)
    }

    /** 拉取单条新增入库审计事件；非法 ID 不发网络请求，不存在返回 null。 */
    fun vaultWriteEvent(id: String): VaultWriteEvent? {
        if (!isValidEventId(id)) return null
        val (code, text) = exchange("GET", "/v1/device/vault-write-events/$id", null, deviceToken)
        return when (code) {
            404 -> null
            in 200..299 -> parseVaultWriteEventJson(text)
            else -> throw BrokerHttpException(code, text)
        }
    }

    /** 拉取近 7 天新增入库审计事件（倒序，最多 Broker 保留窗口）。 */
    fun vaultWriteEvents(): List<VaultWriteEvent> {
        val raw = request("GET", "/v1/device/vault-write-events", null, deviceToken)
        return parseVaultWriteEventsJson(raw)
    }

    /** 拉取本租户活跃租约列表（可按 deviceId 过滤），响应永不含 broker_share。 */
    override fun leases(deviceId: String?): List<ActiveLease> {
        val clean = deviceId?.trim().orEmpty()
        val path = if (clean.isNotEmpty()) {
            "/v1/leases?device_id=${URLEncoder.encode(clean, "UTF-8")}"
        } else {
            "/v1/leases"
        }
        val raw = request("GET", path, null, deviceToken)
        return parseLeasesJson(raw)
    }

    /** 一键吊销单条 / 整机 / 某条目 / 全部租约，返回被吊销条数。 */
    override fun revokeLease(
        id: String?,
        deviceId: String?,
        vaultItemId: String?,
        all: Boolean,
    ): Int {
        val body = buildLeaseRevokeBody(id = id, deviceId = deviceId, vaultItemId = vaultItemId, all = all)
        val raw = request("POST", "/v1/leases/revoke", body, deviceToken)
        return JSONObject(raw).optInt("revoked", 0)
    }

    /** 拉取近 7 天最多 50 条落盘审计事件（倒序）。 */
    fun diskWriteEvents(): List<DiskWriteEvent> {
        val raw = request("GET", "/v1/device/disk-write-events", null, deviceToken)
        return parseDiskWriteEventsJson(raw)
    }

    /** 拉取单条落盘审计事件详情；非法 ID 直接拦截不发网络请求，不存在返回 null。 */
    fun diskWriteEvent(id: String): DiskWriteEvent? {
        if (!isValidEventId(id)) return null
        val path = "/v1/device/disk-write-events/$id"
        val (code, text) = exchange("GET", path, null, deviceToken)
        return when (code) {
            404 -> null
            in 200..299 -> parseDiskWriteEventJson(text)
            else -> throw BrokerHttpException(code, text)
        }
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
        private val EVENT_ID_RE = Regex("^[A-Za-z0-9_-]{1,128}$")

        /** Broker 生成的 request_id 才允许拼进决策路径，绝不接受路径分隔符或空白。 */
        internal fun decisionPath(requestId: String): String {
            require(isValidEventId(requestId)) { "请求编号不合法" }
            return "/v1/decision/$requestId"
        }

        /** 严格白名单校验落盘事件 ID：仅允许 1..128 位 ASCII 字母/数字/_/-，拦截 . / .. / 斜杠 / 百分号 / 空白与控制字符。 */
        fun isValidEventId(id: String): Boolean = EVENT_ID_RE.matches(id)

        internal fun parseVaultPull(code: Int, text: String): VaultPull = when (code) {
            304 -> VaultPull.NotModified
            404 -> VaultPull.Missing
            in 200..299 -> {
                val o = JSONObject(text)
                val blob = optStringStrict(o, "blob")
                require(blob.isNotBlank()) { "Broker 返回的库为空" }
                VaultPull.Fetched(blob, optStringStrict(o, "wrap"), parseRev(o))
            }
            else -> throw BrokerHttpException(code, text)
        }

        internal fun parseVaultPush(code: Int, text: String): VaultPush = when (code) {
            in 200..299 -> VaultPush.Stored(runCatching { parseRev(JSONObject(text)) }.getOrNull())
            409 -> VaultPush.Conflict(runCatching { parseRev(JSONObject(text)) }.getOrNull())
            else -> throw BrokerHttpException(code, text)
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

        internal fun buildDecisionBody(
            decision: String,
            payload: String?,
            leaseGrants: List<LeaseGrant> = emptyList(),
        ): String {
            val body = JSONObject().put("decision", decision)
            if (!payload.isNullOrBlank()) body.put("payload", payload)
            if (leaseGrants.isNotEmpty()) {
                val arr = JSONArray()
                leaseGrants.forEach { g ->
                    val o = JSONObject()
                        .put("id", g.id)
                        .put("item", BundleWire.truncateUtf8Bytes(g.item, BundleWire.MAX_ITEM_NAME_BYTES))
                        .put("ttl", g.ttl)
                    if (g.vaultItem.isNotBlank()) {
                        o.put("vault_item", BundleWire.truncateUtf8Bytes(g.vaultItem, BundleWire.MAX_ITEM_NAME_BYTES))
                    }
                    if (g.vaultItemId.isNotBlank()) {
                        o.put("vault_item_id", BundleWire.truncateUtf8Bytes(g.vaultItemId, BundleWire.MAX_VAULT_ITEM_ID_BYTES))
                    }
                    if (g.field.isNotBlank()) o.put("field", g.field)
                    if (g.requestedField.isNotBlank()) o.put("requested_field", g.requestedField)
                    arr.put(o)
                }
                body.put("lease_grants", arr)
            }
            return body.toString()
        }

        internal fun buildLeaseRevokeBody(
            id: String? = null,
            deviceId: String? = null,
            vaultItemId: String? = null,
            all: Boolean = false,
        ): String {
            val idVal = id?.trim().orEmpty()
            val devVal = deviceId?.trim().orEmpty()
            val itemVal = vaultItemId?.trim().orEmpty()
            require(all || idVal.isNotEmpty() || devVal.isNotEmpty() || itemVal.isNotEmpty()) {
                "吊销租约至少需要一个筛选条件或 all=true"
            }
            val body = JSONObject()
            if (idVal.isNotEmpty()) body.put("id", idVal)
            if (devVal.isNotEmpty()) body.put("device_id", devVal)
            if (itemVal.isNotEmpty()) body.put("vault_item_id", itemVal)
            if (all) body.put("all", true)
            return body.toString()
        }

        internal fun parseLeasesJson(raw: String): List<ActiveLease> {
            val arr = JSONObject(raw).optJSONArray("leases") ?: JSONArray()
            return buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    val id = optStringStrict(o, "id")
                    if (id.isBlank()) continue
                    add(
                        ActiveLease(
                            id = id,
                            deviceId = optStringStrict(o, "device_id"),
                            deviceName = optStringStrict(o, "device_name"),
                            item = optStringStrict(o, "item"),
                            vaultItem = optStringStrict(o, "vault_item"),
                            vaultItemId = optStringStrict(o, "vault_item_id"),
                            field = optStringStrict(o, "field"),
                            requestedField = optStringStrict(o, "requested_field"),
                            mode = optStringStrict(o, "mode").ifBlank { LeaseMode.NO_DISK },
                            createdAt = optStringStrict(o, "created_at"),
                            expiresAt = optStringStrict(o, "expires_at"),
                            lastUsedAt = optStringStrict(o, "last_used_at"),
                            useCount = o.optInt("use_count", 0),
                        )
                    )
                }
            }
        }

        internal fun parseVaultWriteEventsJson(raw: String): List<VaultWriteEvent> {
            val arr = JSONObject(raw).optJSONArray("events") ?: JSONArray()
            return buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    parseVaultWriteEventObject(o)?.let { add(it) }
                }
            }
        }

        internal fun parseVaultWriteEventJson(raw: String): VaultWriteEvent? =
            parseVaultWriteEventObject(JSONObject(raw))

        private fun parseVaultWriteEventObject(o: JSONObject): VaultWriteEvent? {
            val id = optStringStrict(o, "id")
            if (!isValidEventId(id)) return null
            return VaultWriteEvent(
                id = id,
                requestId = optStringStrict(o, "request_id"),
                writerDeviceId = optStringStrict(o, "writer_device_id"),
                writerDeviceName = optStringStrict(o, "writer_device_name"),
                requesterDeviceId = optStringStrict(o, "requester_device_id"),
                requesterDeviceName = optStringStrict(o, "requester_device_name"),
                item = optStringStrict(o, "item"),
                field = optStringStrict(o, "field"),
                action = optStringStrict(o, "action"),
                vaultItemId = optStringStrict(o, "vault_item_id"),
                vaultRev = o.optLong("vault_rev", 0),
                writtenAt = optStringStrict(o, "written_at"),
                createdAt = optStringStrict(o, "created_at"),
            )
        }

        internal fun parseDiskWriteEventsJson(raw: String): List<DiskWriteEvent> {
            val arr = JSONObject(raw).optJSONArray("events") ?: JSONArray()
            return buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    parseDiskWriteEventObject(o)?.let { add(it) }
                }
            }
        }

        internal fun parseDiskWriteEventJson(raw: String): DiskWriteEvent? =
            parseDiskWriteEventObject(JSONObject(raw))

        private fun parseDiskWriteEventObject(o: JSONObject): DiskWriteEvent? {
            val id = optStringStrict(o, "id")
            if (id.isBlank()) return null
            return DiskWriteEvent(
                id = id,
                requestId = optStringStrict(o, "request_id"),
                deviceId = optStringStrict(o, "device_id"),
                deviceName = optStringStrict(o, "device_name"),
                item = optStringStrict(o, "item"),
                path = optStringStrict(o, "path"),
                envKey = optStringStrict(o, "env_key"),
                status = optStringStrict(o, "status").ifBlank { "confirmed" },
                approvedAt = optStringStrict(o, "approved_at"),
                writtenAt = optStringStrict(o, "written_at"),
                createdAt = optStringStrict(o, "created_at"),
            )
        }

        internal fun parsePendingJson(raw: String): List<PendingRequest> {
            val arr = JSONArray(raw)
            return buildList {
                for (i in 0 until arr.length()) {
                    val o = arr.optJSONObject(i) ?: continue
                    val leaseMode = optStringStrict(o, "lease_mode").trim().takeIf { it.isNotEmpty() }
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
                            lease_ttl = BundleWire.clampLeaseTtl(o.optInt("lease_ttl"), leaseMode),
                            leaseMode = leaseMode,
                            deviceId = optStringStrict(o, "device_id"),
                            deviceName = optStringStrict(o, "device_name"),
                            put_payload = optStringStrict(o, "put_payload"),
                            request_key = optStringStrict(o, "request_key"),
                            commandDisplay = optStringStrict(o, "command_display"),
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
        if (code !in 200..299) throw BrokerHttpException(code, text)
        return text
    }

    private fun exchange(method: String, path: String, body: String?, bearer: String): Pair<Int, String> {
        val url = URL(brokerUrl.trimEnd('/') + path)
        val conn = (url.openConnection() as HttpURLConnection).apply {
            requestMethod = method
            connectTimeout = connectTimeoutMs
            readTimeout = readTimeoutMs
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

/**
 * 网关回了非 2xx。unauthorized = 这台手机的令牌在网关上已失效（被撤销 / 过期）：
 * 必须是 401 且响应体是 Broker 自己的 JSON `{"status":"unauthorized"}`（Go 与 CF Worker 两套都这么回）。
 * 公共 Wi-Fi 认证页、代理回的 HTML 401 不算，免得误判成解绑把库锁了。
 */
class BrokerHttpException(val status: Int, body: String) : RuntimeException("Broker $status $body") {
    val unauthorized: Boolean = status == 401 && isBrokerUnauthorized(body)

    companion object {
        internal fun isBrokerUnauthorized(body: String): Boolean =
            runCatching { JSONObject(body).optString("status") == "unauthorized" }.getOrDefault(false)
    }
}
