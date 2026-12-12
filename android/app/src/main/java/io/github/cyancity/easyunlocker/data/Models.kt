package io.github.cyancity.easyunlocker.data

/** 一条凭据里可以作为「放出值」的两栏；审批时二选一。 */
object VaultField {
    const val PASSWORD = "password"
    const val NOTE = "note"

    /** 默认放出非空的那一栏（密码优先）。两栏都空时也返回密码，调用方会拦下并提示。 */
    fun defaultFor(secret: String, note: String): String = when {
        secret.isNotBlank() -> PASSWORD
        note.isNotBlank() -> NOTE
        else -> PASSWORD
    }

    /**
     * 请求方要的栏（CLI 的 --field）。空串 = 请求方没指定。
     *
     * 请求方指定了就以它为默认：值放在备注里的条目，不必每次都让用户手动切。
     * 但批准页上的「密码 / 备注」切换照旧可用——放错了栏用户看得见。
     */
    fun requestedOrDefault(requested: String, secret: String, note: String): String = when {
        requested == PASSWORD || requested == NOTE -> requested
        else -> defaultFor(secret, note)
    }
}

/** 请求方希望怎么拿到值；只用于给用户展示后果。 */
object Delivery {
    /** 写到 target 指定的文件，内容会留在那台机器上。空串（老 CLI）等价这个。 */
    const val FILE = "file"

    /** 只交给请求方进程（环境变量 / 匿名 fd），用完即焚，不落盘。 */
    const val EPHEMERAL = "ephemeral"
}

/** 第三期可吊销 2-of-2 租约模式常量，与 internal/protocol/lease.go 对齐。 */
object LeaseMode {
    const val REVOCABLE = "revocable"
    const val NO_DISK = "no_disk"
}

/** 批准端随 POST /v1/decision/{id} 下发的一条可吊销租约授权。 */
data class LeaseGrant(
    val id: String,
    val item: String,
    val vaultItem: String = "",
    val vaultItemId: String = "",
    val field: String = "",
    val requestedField: String = "",
    val ttl: Int,
)

/** GET /v1/leases 返回的活跃租约视图（永不含 broker_share）。 */
data class ActiveLease(
    val id: String,
    val deviceId: String,
    val deviceName: String = "",
    val item: String,
    val vaultItem: String = "",
    val vaultItemId: String = "",
    val field: String = "",
    val requestedField: String = "",
    val mode: String = LeaseMode.NO_DISK,
    val createdAt: String = "",
    val expiresAt: String = "",
    val lastUsedAt: String = "",
    val useCount: Int = 0,
) {
    fun remainingDays(nowMillis: Long = System.currentTimeMillis()): Int {
        val exp = runCatching { java.time.Instant.parse(expiresAt) }.getOrNull() ?: return 0
        val diff = exp.toEpochMilli() - nowMillis
        if (diff <= 0L) return 0
        return ((diff + 86_400_000L - 1L) / 86_400_000L).toInt().coerceAtLeast(1)
    }

    fun remainingLabel(nowMillis: Long = System.currentTimeMillis()): String {
        val exp = runCatching { java.time.Instant.parse(expiresAt) }.getOrNull() ?: return "已过期"
        val diffSec = (exp.toEpochMilli() - nowMillis) / 1000L
        if (diffSec <= 0L) return "已过期"
        return when {
            diffSec >= 86_400L -> "剩余 ${(diffSec + 86_399L) / 86_400L} 天"
            diffSec >= 3_600L -> "剩余 ${(diffSec + 3_599L) / 3_600L} 小时"
            diffSec >= 60L -> "剩余 ${(diffSec + 59L) / 60L} 分钟"
            else -> "剩余 ${diffSec} 秒"
        }
    }
}


/** POST /v1/audit/vault-write 的元数据；类型上就没有值、filename 或内容。 */
data class VaultWriteAudit(
    val requestId: String,
    val item: String,
    val field: String,
    val action: String,
    val vaultItemId: String,
    val vaultRev: Long,
    val requesterDeviceId: String = "",
    val requesterDeviceName: String = "",
    val writtenAt: String = "",
)

/** GET /v1/device/vault-write-events{,/{id}} 返回的新增入库审计事件。 */
data class VaultWriteEvent(
    val id: String,
    val requestId: String,
    val writerDeviceId: String = "",
    val writerDeviceName: String = "",
    val requesterDeviceId: String = "",
    val requesterDeviceName: String = "",
    val item: String,
    val field: String = "",
    val action: String = "",
    val vaultItemId: String = "",
    val vaultRev: Long = 0,
    val writtenAt: String = "",
    val createdAt: String = "",
)

/** GET /v1/device/disk-write-events{,/{id}} 返回的落盘审计事件。 */
data class DiskWriteEvent(
    val id: String,
    val requestId: String,
    val deviceId: String = "",
    val deviceName: String = "",
    val item: String,
    val path: String,
    val envKey: String = "",
    val status: String = "confirmed",
    val approvedAt: String = "",
    val writtenAt: String = "",
    val createdAt: String = "",
) {
    val isUnconfirmed: Boolean get() = status.trim().lowercase() == "unconfirmed"
}

/**
 * CLI 请求「列出条目名」用的保留条目名，与 `cli/items.go` 的 ReservedListItem 必须一致。
 *
 * 复用 mode=write 是刻意的：两个 Broker 都只认 sign|write，加新 mode 就要同时重部署
 * Go broker 与 CF worker。App 看到这个名字就走专用批准页，只回名字，不放任何值。
 */
object ReservedItem {
    const val LIST = "#items"
    const val BUNDLE = "#bundle"

    /** 网关送来的请求名是不是「要名单」。 */
    fun isListRequest(item: String): Boolean = item.trim() == LIST

    /** 网关送来的请求名是不是批量请求。 */
    fun isBundleRequest(item: String): Boolean = item.trim() == BUNDLE

    /** 保留名不许被条目占用，否则 CLI 再也请求不到名单或批量。 */
    fun isReserved(name: String): Boolean {
        val trimmed = name.trim()
        return trimmed.equals(LIST, ignoreCase = true) || trimmed.equals(BUNDLE, ignoreCase = true)
    }
}

data class BundleRequestItem(
    val env: String,
    val item: String,
    val field: String = "",
)

data class BundleRowState(
    val env: String,
    val item: String,
    val requestedField: String = "",
    val selectedItemId: String? = null,
    val selectedField: String = VaultField.PASSWORD,
    val checked: Boolean = true,
)

data class JoinRequest(
    val id: String,
    val session: String,
    val pub: String,
    val brokerNonce: String = "",
    val name: String,
    val remoteIp: String,
    val receivedAt: String,
    val expiresAt: String,
) {
    /** 本地计算 6 位校验码，与 CLI ComputeJoinSAS (eu-join/v2) 逐字节一致。 */
    fun sasCode(): String = BundleWire.computeJoinSas(session, pub, brokerNonce)

    fun remainingSeconds(nowMillis: Long = System.currentTimeMillis()): Int {
        val exp = runCatching { java.time.Instant.parse(expiresAt) }.getOrNull() ?: return 0
        return ((exp.toEpochMilli() - nowMillis) / 1000L).toInt().coerceAtLeast(0)
    }
}

data class VaultItem(
    val id: String,
    val name: String,
    val aliases: List<String> = emptyList(),
    /** 短值：token、密码。 */
    val secret: String,
    /** 长文本：SSH 私钥、整段 .env、说明。可空。 */
    val note: String = "",
    /** 最后修改时刻（epoch 毫秒）；0 = 老库或没盖戳的写入方。条目级合并按它取新。 */
    val updatedAt: Long = 0,
    /** 本端不认识的条目字段：键 → 原始 JSON 值文本。原样回写，别端加的字段不会被手机吞掉。 */
    val extra: Map<String, String> = emptyMap(),
)

data class VaultPlaintext(
    val items: List<VaultItem> = emptyList(),
    /** 租户锚点：库初始化时生成的 UUID。Broker 按它路由请求；导出/导入沿用，
     * 所以换机后新手机落在同一租户、把旧手机踢下线。 */
    val vaultId: String = "",
    /** 删除墓碑：条目 id → 删除时刻（epoch 毫秒）。没有它，合并时别端的旧副本会把删掉的条目带回来。 */
    val tombstones: Map<String, Long> = emptyMap(),
    /** 本端不认识的顶层字段：键 → 原始 JSON 值文本，原样回写。 */
    val extra: Map<String, String> = emptyMap(),
)

/** 待导入条目，含明文 secret/note；只允许停留在内存，不进 UiState。 */
data class ImportCandidate(
    val id: Int,
    val name: String,
    val aliases: List<String> = emptyList(),
    val secret: String,
    val note: String = "",
)

/** 勾选页展示用，不含 secret。 */
data class ImportOption(
    val id: Int,
    val name: String,
    val username: String,
)

data class ImportMergeResult(
    val imported: Int,
    val skippedName: Int,
    val droppedAliases: Int,
    /** 名称已存在、库里备注为空而导入项有备注：只补备注，不动其它字段。 */
    val backfilled: Int = 0,
)

/** 已配对的设备（不含令牌本体；令牌只在自己设备上）。 */
data class PairedDevice(
    val id: String,
    val name: String,
    val createdAt: String,
    val lastUsedAt: String,
    val expiresAt: String,
    val current: Boolean,
    /** requester = 只能取凭据；approver = 也能批准（桌面端走这个）。老记录空 = approver。 */
    val role: String = "",
)

data class PendingRequest(
    val request_id: String = "",
    val item: String = "",
    val mode: String = "",
    val purpose: String = "",
    val ttl: Int = 0,
    val target: String = "",
    val requester: String = "",
    val expires_at: String = "",
    val state: String = "",
    val seal_public_key: String = "",
    val delivery: String = "",
    /** 请求方要的栏（password / note）；空 = 请求方没指定，批准端自己定。 */
    val field: String = "",
    /** sign 请求才有：要被签进证书的 SSH 公钥（authorized_keys 行）。 */
    val public_key: String = "",
    /** sign 请求才有：证书 principal（要登录的用户名）。 */
    val ssh_user: String = "",
    /** sign 请求才有：证书有效期（秒）；0 = 用默认 300。 */
    val cert_ttl: Int = 0,
    /** 批量请求（#bundle）携带的条目映射。 */
    val items: List<BundleRequestItem> = emptyList(),
    /** 请求方申请的租约时长（秒）；0 = 仅这次。 */
    val lease_ttl: Int = 0,
    /** 租约模式：revocable = 第三期 2-of-2 可吊销租约（最高 30 天，仅不落盘）。 */
    val leaseMode: String? = null,
    /** 发起方设备 ID（来自已配对 requester 令牌；全局 pairing token 为空）。 */
    val deviceId: String = "",
    /** 发起方设备名。 */
    val deviceName: String = "",
    /** mode=put：密封给租户 intake key 的写入载荷；Broker 只转发。 */
    val put_payload: String = "",
    /** mode=put：客户端幂等键，同时也是密封载荷的绑定。 */
    val request_key: String = "",
    /** MCP exec：请求方声明的完整命令展示文本，批准前须原样展示。 */
    val commandDisplay: String = "",
    /** 本地解析出的 put 元数据；绝不含 value 或明文前缀。 */
    val putPreview: PutPreview? = null,
    val selectedItemId: String? = null,
    /** 本地选择：这次放出密码（password）还是备注（note）。不来自网关。 */
    val selectedField: String? = null,
    /** 本地状态：批量请求每行的勾选、匹配条目与字段选择。 */
    val bundleRows: List<BundleRowState> = emptyList(),
    /** 本地选择：最终批准的租约时长（秒，<= lease_ttl）。 */
    val selectedLeaseTtl: Int = 0,
    /** 本地记录：这条请求第一次出现在列表里的时刻（epoch 毫秒，算审批耗时用）。 */
    val firstSeenAt: Long = 0,
) {
    /** 审批卡片上的命令行（近似还原当时那条 CLI；命令本体不会上传）。 */
    val commandLine: String
        get() = when {
            commandDisplay.isNotBlank() -> commandDisplay
            ReservedItem.isListRequest(item) -> "easyGet list --refresh"
            ReservedItem.isBundleRequest(item) -> "easyGet run -- … (${items.size} items)"
            mode == "sign" -> "easyGet ssh $item"
            mode == "put" -> "easyGet put $item"
            delivery.trim().lowercase() == Delivery.EPHEMERAL -> "easyGet env $item --exec"
            else -> "easyGet env $item --write-to $target"
        }

    fun remainingSeconds(nowMillis: Long = System.currentTimeMillis()): Int {
        if (expires_at.isNotBlank()) {
            val exp = runCatching { java.time.Instant.parse(expires_at) }.getOrNull()
            if (exp != null) {
                return ((exp.toEpochMilli() - nowMillis) / 1000L).toInt().coerceAtLeast(0)
            }
        }
        return ttl.coerceAtLeast(0)
    }
}
