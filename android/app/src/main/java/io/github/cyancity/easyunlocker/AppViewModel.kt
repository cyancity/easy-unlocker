package io.github.cyancity.easyunlocker

import android.app.Application
import android.os.Handler
import android.os.Looper
import androidx.lifecycle.AndroidViewModel
import io.github.cyancity.easyunlocker.crypto.BoxPayload
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.crypto.SshCert
import io.github.cyancity.easyunlocker.crypto.VaultCrypto
import io.github.cyancity.easyunlocker.data.ActiveLease
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.ApprovalValidation
import io.github.cyancity.easyunlocker.data.AutoLockChanger
import io.github.cyancity.easyunlocker.data.AutoLockProof
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.BiometricCheck
import io.github.cyancity.easyunlocker.data.BiometricSealOutcome
import io.github.cyancity.easyunlocker.data.BitwardenAdapter
import io.github.cyancity.easyunlocker.data.BrokerClient
import io.github.cyancity.easyunlocker.data.DeviceCredentialStatus
import io.github.cyancity.easyunlocker.data.BundleGrantInput
import io.github.cyancity.easyunlocker.data.BundleRowState
import io.github.cyancity.easyunlocker.data.BundleWire
import io.github.cyancity.easyunlocker.data.DiskWriteEvent
import io.github.cyancity.easyunlocker.data.HistoryEntry
import io.github.cyancity.easyunlocker.data.HistoryStore
import io.github.cyancity.easyunlocker.data.ImportCandidate
import io.github.cyancity.easyunlocker.data.ImportMergeResult
import io.github.cyancity.easyunlocker.data.ImportOption
import io.github.cyancity.easyunlocker.data.ItemListWire
import io.github.cyancity.easyunlocker.data.JoinRequest
import io.github.cyancity.easyunlocker.data.LegacyRecoveryAccess
import io.github.cyancity.easyunlocker.data.LegacyRecoveryChallenge
import io.github.cyancity.easyunlocker.data.LegacyRecoveryVaultAuthKind
import io.github.cyancity.easyunlocker.data.LegacyRecoveryVerificationResult
import io.github.cyancity.easyunlocker.data.OnboardingSource
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PairingStore
import io.github.cyancity.easyunlocker.data.PasswordOsAuthChallenge
import io.github.cyancity.easyunlocker.data.PasswordOsAuthKind
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.PendingSelection
import io.github.cyancity.easyunlocker.data.PostAuthDecision
import io.github.cyancity.easyunlocker.data.PostAuthDestination
import io.github.cyancity.easyunlocker.data.RecoveryStorage
import io.github.cyancity.easyunlocker.data.ReservedItem
import io.github.cyancity.easyunlocker.data.SyncResult
import io.github.cyancity.easyunlocker.data.UnlockMethod
import io.github.cyancity.easyunlocker.data.VaultAuthFlow
import io.github.cyancity.easyunlocker.data.VaultCommittedException
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.data.VaultItem
import io.github.cyancity.easyunlocker.data.VaultRepository
import io.github.cyancity.easyunlocker.data.VaultRemote
import io.github.cyancity.easyunlocker.data.VaultReplaceMarkers
import io.github.cyancity.easyunlocker.data.VaultSyncer
import io.github.cyancity.easyunlocker.data.deviceDate
import io.github.cyancity.easyunlocker.data.migratePending
import io.github.cyancity.easyunlocker.data.normalizeGatewayUrl
import org.json.JSONObject
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.UUID
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

enum class Screen {
    Setup, SetupSecurity, Unlock, Vault, Item, Edit, Pair, Pairings, Settings, Pending, Approved,
    History, HistoryDetail, Import, Devices, Scan, Leases, DiskWrites, DiskWriteDetail,
}

/** 改密或删条目后，提示用户一键吊销该条目关联的活跃租约。 */
data class ItemLeasePrompt(
    val vaultItemId: String,
    val itemName: String,
    val actionLabel: String,
    val activeCount: Int,
)

/** 吊销失败时保留关联租约提示弹窗以便重试，仅在成功且要求关闭时清空。 */
internal fun nextItemLeasePromptAfterRevoke(
    current: ItemLeasePrompt?,
    clearPrompt: Boolean,
    succeeded: Boolean,
): ItemLeasePrompt? = if (clearPrompt && succeeded) null else current

/** 别的网关上有几条待批准。只报数量——批准必须在收到请求的那台网关上做，所以按钮是「切过去」。 */
data class OtherPending(val pairingId: String, val count: Int)

/** 其它网关的待批准多久查一次。它们只是角标，没必要跟当前网关一样 3 秒一轮。 */
private const val OTHER_POLL_INTERVAL_MS = 10_000L
private const val UNBOUND_REASON = "这台手机在网关上的授权已失效，已上锁"

/** 别的网关把这台手机解绑了：库是同一份所以也锁，但要说清是哪台，免得以为是当前网关出事。 */
internal fun otherGatewayUnboundReason(names: List<String>): String =
    if (names.isEmpty()) UNBOUND_REASON else "这台手机在网关「${names.joinToString("、")}」上的授权已失效，已上锁"

/** 同步器按「网关 id + 地址」区分网关；换库待确认标记也按这个 key 一网关一条。 */
internal fun pairingRemoteKey(pairing: Pairing): String = pairing.id + "|" + pairing.url

/**
 * 锁库时界面上要清掉的东西：条目、正在编辑的表单、一次性配对码、加入链接、租约与落盘记录、
 * 待输恢复码的导入提示。三条锁库路径（手动 / 自动 / 远端）都走这里，不各清各的。
 */
internal fun scrubForLock(s: UiState): UiState = s.copy(
    items = emptyList(),
    vaultSync = "",
    openItemId = null,
    editingId = null,
    formError = "",
    loading = false,
    itemLeasePrompt = null,
    openDiskWriteEvent = null,
    pairCode = "",
    pairCodeExpiresAt = 0,
    pairCodeRole = "",
    joinLinkUrl = "",
    vaultImportPrompt = false,
    vaultOverwritePrompt = false,
    vaultOverwriteAvailable = false,
    leases = emptyList(),
    diskWriteEvents = emptyList(),
    legacyRecoverySheetOpen = false,
    legacyRecoveryCodeRevealed = "",
    legacyRecoveryForeignPaths = emptyList(),
    legacyRecoveryAuthPromptOpen = false,
    legacyRecoveryAuthError = "",
    legacyRecoveryAuthBusy = false,
    legacyRecoveryCanBiometric = false,
    legacyRecoveryChecking = false,
    autoLockPasswordTarget = null,
    autoLockPasswordError = "",
    passwordSheetOpen = false,
    passwordSheetError = "",
    passwordSheetBusy = false,
)

/**
 * 飞行中的回调落地时库已锁过（或锁着）：界面留在锁屏，scrubForLock 清掉的东西不许写回来，
 * 刚弹出的上锁提示也不被空 toast 盖掉；其余（配对表、加载态、错误提示）照常落地。
 */
internal fun landAfterLock(current: UiState, next: UiState, stillUnlocked: Boolean): UiState {
    if (stillUnlocked) return next
    return scrubForLock(next).copy(
        screen = current.screen,
        toast = next.toast.ifBlank { current.toast },
        importOptions = current.importOptions,
        importSelected = current.importSelected,
    )
}

data class UiState(
    val screen: Screen = Screen.Unlock,
    val recoveryPreview: String = "",
    val message: String = "",
    val toast: String = "",
    val formError: String = "",
    val items: List<VaultItem> = emptyList(),
    val pending: List<PendingRequest> = emptyList(),
    val selectedPending: PendingRequest? = null,
    val joinRequests: List<JoinRequest> = emptyList(),
    val joinLinkUrl: String = "",
    val focusJoinRequestId: String = "",
    val rememberAlias: Boolean = true,
    val openItemId: String? = null,
    val editingId: String? = null,
    val lastApprovedItem: String = "",
    val lastApprovedRequester: String = "",
    val pairings: List<Pairing> = emptyList(),
    val activePairingId: String = "",
    val canFingerprint: Boolean = false,
    val hasPassword: Boolean = false,
    val biometricSealError: String = "",
    val biometricSealRequestId: Int = 0,
    val onboardingSource: OnboardingSource = OnboardingSource.CREATE,
    val legacyRecoveryFiles: List<String> = emptyList(),
    /** 盘上存在但不属于当前库（内容解不开当前库）的旧恢复码文件路径；只提示，不删除。 */
    val legacyRecoveryForeignPaths: List<String> = emptyList(),
    val legacyRecoveryDeleteFailedPaths: List<String> = emptyList(),
    val legacyRecoverySheetOpen: Boolean = false,
    val legacyRecoveryCodeRevealed: String = "",
    val legacyRecoveryNoLockscreenNote: Boolean = false,
    /** 已解锁且有密码时，查看旧恢复码前的验身弹层；旧密码明文只活在弹层里，不进 state。 */
    val legacyRecoveryAuthPromptOpen: Boolean = false,
    val legacyRecoveryAuthError: String = "",
    val legacyRecoveryAuthBusy: Boolean = false,
    val legacyRecoveryCanBiometric: Boolean = false,
    /** 正在后台核对旧明文恢复码是否属于当前库（没密码没锁屏直接放行前）。 */
    val legacyRecoveryChecking: Boolean = false,
    val incoming: Boolean = false,
    val fromNotification: Boolean = false,
    val loading: Boolean = false,
    val offline: Boolean = false,
    val lastSync: String = "",
    /** 网关密文库的同步状态（给用户看的一句话）；空 = 本次还没同步过。 */
    val vaultSync: String = "",
    val timedOut: Boolean = false,
    val haptics: Boolean = true,
    val sound: Boolean = true,
    val lastExportAt: String = "",
    /** 已选好备份文件、等输恢复码；备份字节在 VM 里，不进 state。 */
    val vaultImportPrompt: Boolean = false,
    /** 导入/新建的另一份库和网关上的对不上，等用户确认是否覆盖网关。 */
    val vaultOverwritePrompt: Boolean = false,
    /** 同步状态处的手动「覆盖网关」入口：当前网关有待确认的换库标记时显示。 */
    val vaultOverwriteAvailable: Boolean = false,
    val autoCloseSeconds: Int = 3,
    val autoLock: AutoLockTimeout = AutoLockTimeout.DEFAULT,
    /**
     * 放宽自动上锁要输解锁密码时，等着的目标档位；null = 没开框。
     * 只放档位，密码不进 state。
     */
    val autoLockPasswordTarget: AutoLockTimeout? = null,
    /**
     * 密码框里常驻的错误字（空 = 不显示）。密码本身不进 state，只放这句提示。
     * 不能用 Toast：弹层盖着，主机的端到端验收里四帧都看不到。
     */
    val autoLockPasswordError: String = "",
    /** 设置页「解锁密码」弹层开关与状态；只放 UI 提示，密码与恢复码明文绝不进 state。 */
    val passwordSheetOpen: Boolean = false,
    val passwordSheetError: String = "",
    val passwordSheetBusy: Boolean = false,
    val passwordSheetCanBiometric: Boolean = false,
    val passwordSheetCanDeviceCredential: Boolean = false,
    val history: List<HistoryEntry> = emptyList(),
    val openHistoryId: String? = null,
    val importOptions: List<ImportOption> = emptyList(),
    val importSelected: Set<Int> = emptySet(),
    val importNotice: String = "",
    val lastImportAt: String = "",
    val devicesByPairing: Map<String, List<PairedDevice>> = emptyMap(),
    val devicesErrorByPairing: Map<String, String> = emptyMap(),
    val devicesLoading: Boolean = false,
    val otherPending: List<OtherPending> = emptyList(),
    val pairCode: String = "",
    val pairCodeExpiresAt: Long = 0,
    /** 这张配对码换出来的角色：requester（取凭据）/ approver（桌面批准端）。 */
    val pairCodeRole: String = "",
    /** 每 +1 表示「把过期的推送通知收掉」；MainActivity 监听它调 Notifications.clearApprovalNotifications。 */
    val clearNotifications: Int = 0,
    val leases: List<ActiveLease> = emptyList(),
    val leasesLoading: Boolean = false,
    val leasesError: String = "",
    val diskWriteEvents: List<DiskWriteEvent> = emptyList(),
    val diskWritesLoading: Boolean = false,
    val diskWritesError: String = "",
    val openDiskWriteEventId: String = "",
    val openDiskWriteEvent: DiskWriteEvent? = null,
    val pendingDiskWriteEventId: String = "",
    val pendingOpenDiskWrites: Boolean = false,
    val itemLeasePrompt: ItemLeasePrompt? = null,
) {
    /** 当前网关；空 = 未配对。UI 只关心这个，不关心列表本身。 */
    val activePairing: Pairing? get() = pairings.firstOrNull { it.id == activePairingId }
    /** 当前网关的设备。按网关存，所以换网关时它立刻跟着换，不会留着上一台的。 */
    val devices: List<PairedDevice> get() = devicesByPairing[activePairingId].orEmpty()
    /** 当前网关 + 其它网关的待批准总数：底部 tab 上的角标。 */
    val pendingBadge: Int get() = pending.size + joinRequests.size + otherPending.sumOf { it.count }
    val brokerUrl: String get() = activePairing?.url.orEmpty()
    val deviceName: String get() = activePairing?.name.orEmpty()
    val paired: Boolean get() = activePairing != null
}

class AppViewModel(app: Application) : AndroidViewModel(app) {
    private val repo = VaultSession.repo(app)
    private val prefs = Prefs(app)
    private val historyStore = HistoryStore(app)
    private val pairingStore = PairingStore(app)
    private val replaceMarkers: VaultReplaceMarkers = PrefsVaultReplaceMarkers(app)
    private val syncer = VaultSyncer(repo, replaceMarkers)
    private val main = Handler(Looper.getMainLooper())
    /**
     * 这台手机能不能用强指纹：放宽自动上锁与密码变更时决定是否走强指纹。
     * 和指纹弹层（MainActivity）问的是同一个判断；单测里换掉它。
     */
    internal var usableBiometric: () -> Boolean = { BiometricCheck.strongAvailable(getApplication()) }
    /** 这台手机有没有开启系统锁屏/生物识别：仅用于「尚未设密码且无强指纹」时的首次设密码验身。 */
    internal var usableDeviceCredential: () -> Boolean = { BiometricCheck.deviceCredentialAvailable(getApplication()) }
    /** 系统锁屏/生物识别的三态查询：旧恢复码的「没密码没锁屏直接放行」只认明确没设锁屏（NOT_SET_UP）。 */
    internal var deviceCredentialStatus: () -> DeviceCredentialStatus = { BiometricCheck.deviceCredentialStatus(getApplication()) }
    /** 单测钩子：精准拦截放宽自动上锁后台校验时机，复现验证途中取消/锁库/换档位。 */
    internal var autoLockVerifyGateForTest: (() -> Unit)? = null
    /** 单测钩子：观察是否触发了静默推库（验收旧密码验错不推送）。 */
    internal var pushVaultOverrideForTest: (() -> Unit)? = null
    /** 单测钩子：拦截 approveRequestWithPassword 的密码校验时机，复现验证途中锁库。 */
    internal var approvePasswordGateForTest: (() -> Unit)? = null
    /** 单测钩子：密码写盘已有结果、回主线程提示之前被调，复现写成功后、提示前取消/锁库。 */
    internal var passwordWriteDoneGateForTest: (() -> Unit)? = null
    private val _state = MutableStateFlow(initial())
    val state = _state.asStateFlow()
    private val autoLockChange = AutoLockChanger(
        current = { _state.value.autoLock },
        hasBiometric = { usableBiometric() },
        // 解锁页那条校验：密码解一层 password.wrap，和内存里的库钥匙常数时间比对。
        verifyPassword = { repo.verifyPassword(it) },
    )
    private val autoLockPasswordReqSeq = AtomicLong(0L)
    private val passwordSheetReqSeq = AtomicLong(0L)
    private val passwordOsAuthSeq = AtomicLong(0L)
    private val pendingPasswordOsAuthLock = Any()
    private var pendingPasswordOsAuth: PendingPasswordOsAuth? = null
    private val legacyRecoveryReqSeq = AtomicLong(0L)
    private val legacyRecoveryAuthSeq = AtomicLong(0L)
    private val pendingLegacyAuthLock = Any()
    private var pendingLegacyRecoveryAuth: PendingLegacyRecoveryAuth? = null

    private data class PendingLegacyRecoveryAuth(
        val id: Long,
        val challenge: LegacyRecoveryChallenge,
        val kind: LegacyRecoveryVaultAuthKind,
        val lockGen: Int,
        val seq: Long,
    )

    private sealed interface PasswordOsAction {
        data class Set(val newPassword: String) : PasswordOsAction
        data object Clear : PasswordOsAction
    }

    private data class PendingPasswordOsAuth(
        val id: Long,
        val challenge: PasswordOsAuthChallenge,
        val action: PasswordOsAction,
        val lockGen: Int,
        val sheetSeq: Long,
    )
    private var watching = false
    /** 已经为哪台网关拉过设备表：设置页那行不该等到点进设备页才有内容，但也不必每次 onStart 都拉。 */
    private var devicesLoadedFor = ""
    /** 其它网关的待批准轮询：比主循环慢一档，且同一时刻只允许一个在跑。 */
    private var lastOtherPollAt = 0L
    private var otherPolling = false

    /** 最近一次拿到的 FCM 令牌：加新网关时也要给它注册一份。 */
    private var pushToken: String = ""

    /** 待导入条目（含明文密码）。只活在内存里，绝不进 UiState / 日志 / 文件。 */
    private var pendingImport: List<ImportCandidate> = emptyList()

    /** 弹层记下的确认对象：网关、当时换库令牌、当时待确认标记；点确认时对不上就作废。 */
    private data class VaultOverwriteRequest(
        val remoteKey: String,
        val replaceToken: String,
        val markerToken: String,
    )
    private var pendingOverwriteRequest: VaultOverwriteRequest? = null
    private var sealRequestSeq = 0
    private val lockGen = AtomicInteger(0)

    /** 交给 VaultSession 的回调；同一个实例才能在 onCleared 时只摘自己的。 */
    private val onVaultLocked: () -> Unit = { applyLocked() }
    private val onVaultSaved: () -> Unit = { pushVaultQuiet() }

    init {
        // 库每次落盘都把密文推一份到当前网关：broker 只保管 blob，桌面端拿它+恢复码/密码本地解开。
        repo.onSaved = onVaultSaved
        VaultSession.attach(onVaultLocked)
        VaultSession.autoLock.timeout = _state.value.autoLock
        // 上次进程导入/新建已经改名提交但没来得及记网关待确认：补记，避免静默跳过覆盖确认。
        if (repo.consumeRecoveredImportCommitted()) {
            markAllGatewaysPending()
            val activeKey = _state.value.activePairing?.let(::pairingRemoteKey)
            _state.value = _state.value.copy(
                vaultOverwriteAvailable = activeKey != null && replaceMarkers.pendingToken(activeKey) != null,
            )
        }
    }

    /**
     * Activity 建好、通知意图也处理完以后调一次：进程里库还开着（上次批准后自动关了页面、
     * 还没到上锁时间）就直接回到库里，不用再解锁；已超时就锁。放在这里而不是 init，免得和通知入口各开一次库。
     */
    fun resumeSession() {
        if (!repo.isUnlocked() || _state.value.screen != Screen.Unlock) return
        if (VaultSession.autoLock.dueNow()) lockNow() else openVault()
    }

    private val watch = object : Runnable {
        override fun run() {
            if (!watching) return
            silentRefresh()
            val now = System.currentTimeMillis()
            if (now - lastOtherPollAt >= OTHER_POLL_INTERVAL_MS) {
                lastOtherPollAt = now
                pollOtherGateways()
            }
            val wait = if (_state.value.pending.isNotEmpty()) 1000L else 3000L
            main.postDelayed(this, wait)
        }
    }

    fun startWatching() {
        if (_state.value.activePairing != null && !watching) {
            watching = true
            // 回前台先查一次别的网关，否则最多要等一个轮询间隔才知道那边有请求
            lastOtherPollAt = 0L
            main.post(watch)
        }
        if (repo.isUnlocked()) syncVault()
        loadDevicesIfStale()
    }

    fun stopWatching() {
        watching = false
        main.removeCallbacks(watch)
    }

    /** FCM 令牌是设备级的：每台配对的网关都要注册一份，谁都能推你。 */
    fun registerPushToken(token: String) {
        if (token.isBlank()) return
        pushToken = token
        val targets = _state.value.pairings.filter { it.deviceToken.isNotBlank() }
        if (targets.isEmpty()) return
        bg {
            targets.forEach { pairing ->
                runCatching { BrokerClient(pairing.url, pairing.deviceToken).registerPushToken(token) }
            }
        }
    }

    /** 请求已经没意义了（批过 / 过期 / 撤销）：让 MainActivity 把通知栏里那条也收掉。 */
    private fun dropStaleNotifications() {
        _state.value = _state.value.copy(clearNotifications = _state.value.clearNotifications + 1)
    }

    /** 没填名字时拿 host 当网关名。 */
    private fun gatewayLabel(url: String): String =
        url.removePrefix("https://").removePrefix("http://").trimEnd('/').ifBlank { "网关" }

    /** 当前网关的客户端；没配对返回 null。 */
    private fun client(): BrokerClient? =
        _state.value.activePairing?.let { BrokerClient(it.url, it.deviceToken) }

    private fun loadPairings(): List<Pairing> {
        val stored = pairingStore.load()
        if (stored.isNotEmpty()) {
            val active = prefs.activePairingId
            if (stored.none { it.id == active }) prefs.activePairingId = stored.first().id
            pruneReplaceMarkers(stored)
            return stored
        }
        // 一次性迁移：单网关时代留下的三个字段
        val legacyToken = prefs.deviceToken
        val legacyUrl = prefs.brokerUrl
        if (legacyToken.isBlank() || legacyUrl.isBlank()) return emptyList()
        val migrated = Pairing(
            id = UUID.randomUUID().toString(),
            name = prefs.deviceName.ifBlank { gatewayLabel(legacyUrl) },
            url = legacyUrl,
            deviceToken = legacyToken,
            createdAt = System.currentTimeMillis(),
        )
        pairingStore.save(listOf(migrated))
        prefs.activePairingId = migrated.id
        prefs.clearLegacyPairing()
        pruneReplaceMarkers(listOf(migrated))
        return listOf(migrated)
    }

    /** 清掉已删除或改过地址的网关留下的换库待确认标记；有效网关的标记原样保留。 */
    private fun pruneReplaceMarkers(pairings: List<Pairing>) {
        val valid = pairings.map(::pairingRemoteKey).toSet()
        replaceMarkers.pendingKeys().filterNot { it in valid }.forEach(replaceMarkers::clearPending)
    }

    /** 换库后所有已配网关都记一条待确认标记；同一换库令牌重复记不会重置「已自动弹过」。 */
    private fun markAllGatewaysPending() {
        val token = repo.vaultReplaceToken()
        _state.value.pairings.forEach { replaceMarkers.markPending(pairingRemoteKey(it), token) }
    }

    private fun bg(block: () -> Unit) {
        Thread {
            try {
                block()
            } catch (e: Exception) {
                main.post {
                    // 不在这里 releaseVault：持锁计数是进程级的，只能由调过 holdVault 的代码配对释放。
                    _state.value = _state.value.copy(
                        message = e.message ?: "失败",
                        toast = e.message ?: "失败",
                        loading = false,
                        // 解锁前按标记收尾可能清掉旧密码包/指纹包，失败提示里也要把界面状态刷新成真实情况。
                        hasPassword = repo.hasPassword(),
                        canFingerprint = repo.canFingerprint(),
                    )
                }
            }
        }.start()
    }

    private fun initial(): UiState {
        val legacy = repo.inspectLegacyRecoveryFiles()
        val screen = when {
            !repo.exists() -> Screen.Setup
            else -> Screen.Unlock
        }
        val pairings = loadPairings()
        val activeId = prefs.activePairingId
        val activeKey = pairings.firstOrNull { it.id == activeId }?.let(::pairingRemoteKey)
        return UiState(
            screen = screen,
            recoveryPreview = if (screen == Screen.Setup) VaultCrypto.newRecoveryCode() else "",
            pairings = pairings,
            activePairingId = activeId,
            vaultOverwriteAvailable = activeKey != null && replaceMarkers.pendingToken(activeKey) != null,
            canFingerprint = repo.canFingerprint(),
            hasPassword = repo.hasPassword(),
            legacyRecoveryFiles = legacy.displayPaths,
            haptics = prefs.haptics,
            sound = prefs.sound,
            lastExportAt = prefs.lastExportAt,
            autoCloseSeconds = prefs.autoCloseSeconds,
            autoLock = prefs.autoLock,
            history = historyStore.load(),
            lastImportAt = prefs.lastImportAt,
        )
    }

    private fun clearPendingLegacyRecoveryAuth(onlyIfId: Long? = null) {
        synchronized(pendingLegacyAuthLock) {
            val cur = pendingLegacyRecoveryAuth ?: return
            if (onlyIfId != null && cur.id != onlyIfId) return
            cur.challenge.consumed = true
            pendingLegacyRecoveryAuth = null
        }
    }

    /** 横幅点击时该走哪道验身：已解锁也要验，不再因为“解锁了”就直接放行旧恢复码。 */
    fun legacyRecoveryAccess(): LegacyRecoveryAccess = RecoveryStorage.evaluateLegacyAccess(
        isUnlocked = repo.isUnlocked(),
        hasPassword = repo.hasPassword(),
        canFingerprint = repo.canFingerprint(),
        deviceCredentialStatus = deviceCredentialStatus(),
    )

    /** 给界面用的当前系统锁屏三态（锁着没密码没指纹时的本机认证分支）。 */
    internal fun deviceCredentialStatusNow(): DeviceCredentialStatus = deviceCredentialStatus()

    /** 已解锁且有密码：打开“验证旧密码 / 强指纹”小弹层。核对中不重复打开。 */
    fun promptLegacyRecoveryAuth() {
        if (_state.value.legacyRecoveryChecking) return
        if (!repo.isUnlocked() || !repo.hasPassword()) return
        clearPendingLegacyRecoveryAuth()
        legacyRecoveryReqSeq.incrementAndGet()
        _state.value = _state.value.copy(
            legacyRecoveryAuthPromptOpen = true,
            legacyRecoveryAuthError = "",
            legacyRecoveryAuthBusy = false,
            legacyRecoveryCanBiometric = usableBiometric(),
        )
    }

    /** 关闭验身小弹层，作废飞行中的凭证。 */
    fun closeLegacyRecoveryAuthPrompt() {
        clearPendingLegacyRecoveryAuth()
        legacyRecoveryReqSeq.incrementAndGet()
        if (!_state.value.legacyRecoveryAuthPromptOpen && _state.value.legacyRecoveryAuthError.isBlank() && !_state.value.legacyRecoveryAuthBusy && !_state.value.legacyRecoveryChecking) return
        _state.value = _state.value.copy(
            legacyRecoveryAuthPromptOpen = false,
            legacyRecoveryAuthError = "",
            legacyRecoveryAuthBusy = false,
            legacyRecoveryChecking = false,
        )
    }

    fun clearLegacyRecoveryAuthError() {
        if (_state.value.legacyRecoveryAuthError.isBlank()) return
        _state.value = _state.value.copy(legacyRecoveryAuthError = "")
    }

    private fun failLegacyAuth(message: String) {
        if (_state.value.legacyRecoveryAuthPromptOpen) {
            _state.value = _state.value.copy(
                legacyRecoveryAuthError = message,
                legacyRecoveryAuthBusy = false,
                legacyRecoveryChecking = false,
            )
        } else {
            _state.value = _state.value.copy(legacyRecoveryChecking = false, toast = message)
        }
    }

    /** 旧恢复码验身类型与当前库状态是否仍匹配（后台核对回来、落地前再核一次）。 */
    private fun legacyRecoveryStateMatches(kind: LegacyRecoveryVaultAuthKind): Boolean = when (kind) {
        LegacyRecoveryVaultAuthKind.OLD_PASSWORD,
        LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC -> repo.isUnlocked() && repo.hasPassword()
        LegacyRecoveryVaultAuthKind.DEVICE_CREDENTIAL -> repo.isUnlocked() && !repo.hasPassword()
        LegacyRecoveryVaultAuthKind.LOCAL_AUTH -> !repo.isUnlocked() && !repo.hasPassword() && !repo.canFingerprint()
    }

    /** 验旧密码后，在后台逐份核对旧恢复码是否属于当前库再打开弹层；旧密码明文不进 state。 */
    fun submitLegacyRecoveryOldPassword(oldPassword: String) {
        if (!repo.isUnlocked() || !repo.hasPassword()) {
            failLegacyAuth("请先用解锁密码或指纹解锁保险库，解锁后再查看旧恢复码")
            return
        }
        if (oldPassword.isEmpty()) {
            failLegacyAuth("请先输入当前旧密码")
            return
        }
        clearPendingLegacyRecoveryAuth()
        val challenge = runCatching {
            repo.issueLegacyRecoveryChallenge(LegacyRecoveryVaultAuthKind.OLD_PASSWORD)
        }.getOrElse { err ->
            failLegacyAuth(err.message ?: "当前状态不能验证旧密码")
            return
        }
        val id = legacyRecoveryAuthSeq.incrementAndGet()
        val gen = lockGen.get()
        val seq = legacyRecoveryReqSeq.incrementAndGet()
        synchronized(pendingLegacyAuthLock) {
            pendingLegacyRecoveryAuth = PendingLegacyRecoveryAuth(
                id = id,
                challenge = challenge,
                kind = LegacyRecoveryVaultAuthKind.OLD_PASSWORD,
                lockGen = gen,
                seq = seq,
            )
        }
        _state.value = _state.value.copy(legacyRecoveryAuthError = "", legacyRecoveryAuthBusy = true)
        bg {
            val verified = runCatching { repo.verifyLegacyRecoveryWithOldPassword(challenge, oldPassword) }.getOrDefault(false)
            synchronized(pendingLegacyAuthLock) {
                if (pendingLegacyRecoveryAuth?.id == id) pendingLegacyRecoveryAuth = null
            }
            main.post outer@{
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get()) ||
                    legacyRecoveryReqSeq.get() != seq
                ) return@outer
                if (!verified) {
                    failLegacyAuth("旧密码不对，请再试一次")
                    return@outer
                }
                _state.value = _state.value.copy(
                    legacyRecoveryAuthPromptOpen = false,
                    legacyRecoveryAuthError = "",
                    legacyRecoveryAuthBusy = false,
                    legacyRecoveryChecking = true,
                )
                bg {
                    val result = runCatching { repo.readVerifiedLegacyRecoveryForCurrentVault() }.getOrNull()
                    main.post inner@{
                        val stillSame = lockGen.get() == gen &&
                            legacyRecoveryReqSeq.get() == seq &&
                            repo.isUnlocked() &&
                            repo.hasPassword()
                        if (!stillSame) {
                            if (lockGen.get() == gen && legacyRecoveryReqSeq.get() == seq) {
                                _state.value = _state.value.copy(legacyRecoveryChecking = false)
                            }
                            return@inner
                        }
                        if (result == null) {
                            _state.value = _state.value.copy(
                                legacyRecoveryChecking = false,
                                toast = "暂时无法核对旧恢复码，请稍后再试",
                            )
                            return@inner
                        }
                        landVerifiedLegacyRecovery(result, noLockscreenNote = false)
                    }
                }
            }
        }
    }

    /** 已解锁且有密码：发起强指纹一次性凭证，由 MainActivity 弹强指纹后回调确认。 */
    fun beginLegacyRecoveryBiometric(): Long? {
        if (!repo.isUnlocked() || !repo.hasPassword() || !_state.value.legacyRecoveryAuthPromptOpen) return null
        if (!usableBiometric()) {
            failLegacyAuth("这台手机没有可用指纹，请改用旧密码验证")
            return null
        }
        return startLegacyRecoverySystemAuth(LegacyRecoveryVaultAuthKind.STRONG_BIOMETRIC)
    }

    /** 发起系统认证一次性凭证（强指纹 / 已解锁无密码的系统锁屏 / 锁着时的本机认证）。 */
    fun startLegacyRecoverySystemAuth(kind: LegacyRecoveryVaultAuthKind): Long? {
        if (_state.value.legacyRecoveryChecking) return null
        clearPendingLegacyRecoveryAuth()
        val challenge = runCatching { repo.issueLegacyRecoveryChallenge(kind) }.getOrElse { err ->
            failLegacyAuth(err.message ?: "当前状态不能发起验证")
            return null
        }
        val id = legacyRecoveryAuthSeq.incrementAndGet()
        val gen = lockGen.get()
        val seq = legacyRecoveryReqSeq.incrementAndGet()
        synchronized(pendingLegacyAuthLock) {
            pendingLegacyRecoveryAuth = PendingLegacyRecoveryAuth(id, challenge, kind, gen, seq)
        }
        _state.value = _state.value.copy(legacyRecoveryAuthError = "")
        return id
    }

    /**
     * 系统认证回调后消费一次性凭证，并在后台逐份核对旧恢复码属于当前库后读取。
     * 不信任外部 via 字符串：凭证类型、仓库实例、解锁代次、请求序号与库状态都会核对。
     * 只有“锁着且没密码没指纹”的老路径允许在设备没有系统锁屏时按现状放行并带说明。
     */
    internal fun confirmLegacyRecoverySystemAuth(requestId: Long, systemAuthPassed: Boolean) {
        val pending = synchronized(pendingLegacyAuthLock) {
            val cur = pendingLegacyRecoveryAuth
            if (cur == null || cur.id != requestId) return
            pendingLegacyRecoveryAuth = null
            cur
        }
        if (pending.lockGen != lockGen.get() ||
            legacyRecoveryReqSeq.get() != pending.seq ||
            !legacyRecoveryStateMatches(pending.kind)
        ) {
            pending.challenge.consumed = true
            return
        }
        val requirePassed = pending.kind != LegacyRecoveryVaultAuthKind.LOCAL_AUTH
        if (!requirePassed || systemAuthPassed) {
            _state.value = _state.value.copy(legacyRecoveryChecking = true)
        }
        bg {
            val ok = runCatching {
                repo.consumeLegacyRecoveryChallenge(
                    pending.challenge,
                    pending.kind,
                    systemAuthPassed = systemAuthPassed,
                )
            }.getOrDefault(false)
            if (!ok || (requirePassed && !systemAuthPassed)) {
                main.post {
                    if (pending.lockGen != lockGen.get() ||
                        legacyRecoveryReqSeq.get() != pending.seq ||
                        !legacyRecoveryStateMatches(pending.kind)
                    ) return@post
                    failLegacyAuth("身份验证未通过，无法查看旧恢复码")
                }
                return@bg
            }
            val result = runCatching { repo.readVerifiedLegacyRecoveryForCurrentVault() }.getOrNull()
            main.post {
                val stillSame = pending.lockGen == lockGen.get() &&
                    legacyRecoveryReqSeq.get() == pending.seq &&
                    legacyRecoveryStateMatches(pending.kind)
                if (!stillSame) {
                    if (pending.lockGen == lockGen.get() && legacyRecoveryReqSeq.get() == pending.seq) {
                        _state.value = _state.value.copy(legacyRecoveryChecking = false)
                    }
                    return@post
                }
                if (result == null) {
                    _state.value = _state.value.copy(
                        legacyRecoveryChecking = false,
                        legacyRecoveryAuthBusy = false,
                        toast = "暂时无法核对旧恢复码，请稍后再试",
                    )
                    return@post
                }
                landVerifiedLegacyRecovery(result, noLockscreenNote = !systemAuthPassed)
            }
        }
    }

    fun cancelLegacyRecoveryAuth(requestId: Long? = null, message: String = "") {
        val matched = synchronized(pendingLegacyAuthLock) {
            val cur = pendingLegacyRecoveryAuth
            val hit = requestId == null || cur?.id == requestId
            if (hit && cur != null) {
                cur.challenge.consumed = true
                pendingLegacyRecoveryAuth = null
            }
            hit
        }
        if (matched) legacyRecoveryReqSeq.incrementAndGet()
        if (message.isNotBlank()) failLegacyAuth(message)
    }

    /**
     * 没密码、系统明确回答没设锁屏（NOT_SET_UP）时，查看旧明文恢复码前的最后一道核对：
     * 先在后台用当前库文件自己的盐和参数逐份派生、实际解密，确认旧恢复码确实能解开当前这个库；
     * 解不开就不显示、也不许删（弹层保持关闭，恢复码绝不进 state），只提示「这份旧恢复码属于以前的库，不属于当前的库」。
     * 系统锁屏状态查询不明（UNKNOWN）时不放行，提示稍后再试。Argon2id 在后台线程跑，回主线程前核对锁库代次与库状态。
     */
    fun openLegacyRecoveryWithoutAuth() {
        if (_state.value.legacyRecoveryChecking) return
        val unlocked = repo.isUnlocked()
        val status = deviceCredentialStatus()
        val stateOk = !repo.hasPassword() &&
            if (unlocked) true else !repo.canFingerprint()
        if (!stateOk) return
        if (status == DeviceCredentialStatus.UNKNOWN) {
            toast("暂时无法确认系统锁屏状态，请稍后再试")
            return
        }
        if (status != DeviceCredentialStatus.NOT_SET_UP) return
        val gen = lockGen.get()
        val seq = legacyRecoveryReqSeq.incrementAndGet()
        _state.value = _state.value.copy(
            legacyRecoverySheetOpen = false,
            legacyRecoveryCodeRevealed = "",
            legacyRecoveryNoLockscreenNote = false,
            legacyRecoveryChecking = true,
        )
        bg {
            val result = runCatching { repo.readVerifiedLegacyRecoveryForCurrentVault() }.getOrNull()
            main.post {
                val stillSame = lockGen.get() == gen &&
                    legacyRecoveryReqSeq.get() == seq &&
                    repo.isUnlocked() == unlocked &&
                    !repo.hasPassword() &&
                    (unlocked || !repo.canFingerprint())
                if (!stillSame) {
                    if (lockGen.get() == gen && legacyRecoveryReqSeq.get() == seq) {
                        _state.value = _state.value.copy(legacyRecoveryChecking = false)
                    }
                    return@post
                }
                if (result == null) {
                    _state.value = _state.value.copy(
                        legacyRecoveryChecking = false,
                        toast = "暂时无法核对旧恢复码，请稍后再试",
                    )
                    return@post
                }
                landVerifiedLegacyRecovery(result, noLockscreenNote = true)
            }
        }
    }

    /** 所有查看入口共同的结果落地：只显示能解开当前库的那条，核对不通过的文件只提示、不显示也不删。 */
    private fun landVerifiedLegacyRecovery(result: LegacyRecoveryVerificationResult, noLockscreenNote: Boolean) {
        if (!result.hasLegacyFiles) {
            _state.value = _state.value.copy(
                legacyRecoveryFiles = emptyList(),
                legacyRecoveryForeignPaths = emptyList(),
                legacyRecoveryDeleteFailedPaths = emptyList(),
                legacyRecoverySheetOpen = false,
                legacyRecoveryCodeRevealed = "",
                legacyRecoveryNoLockscreenNote = false,
                legacyRecoveryAuthPromptOpen = false,
                legacyRecoveryAuthError = "",
                legacyRecoveryAuthBusy = false,
                legacyRecoveryChecking = false,
                toast = "未发现旧版明文恢复码文件",
            )
            return
        }
        if (!result.hasVerifiedCode) {
            _state.value = _state.value.copy(
                legacyRecoveryFiles = result.allPaths,
                legacyRecoveryForeignPaths = result.foreignPaths,
                legacyRecoveryDeleteFailedPaths = emptyList(),
                legacyRecoverySheetOpen = false,
                legacyRecoveryCodeRevealed = "",
                legacyRecoveryNoLockscreenNote = false,
                legacyRecoveryAuthPromptOpen = false,
                legacyRecoveryAuthError = "",
                legacyRecoveryAuthBusy = false,
                legacyRecoveryChecking = false,
                toast = "这份旧恢复码属于以前的库，不属于当前的库",
            )
            return
        }
        val next = _state.value.copy(
            legacyRecoveryFiles = result.allPaths,
            legacyRecoveryForeignPaths = result.foreignPaths,
            legacyRecoveryDeleteFailedPaths = emptyList(),
            legacyRecoveryCodeRevealed = result.code,
            legacyRecoveryNoLockscreenNote = noLockscreenNote,
            legacyRecoveryAuthPromptOpen = false,
            legacyRecoveryAuthError = "",
            legacyRecoveryAuthBusy = false,
            legacyRecoveryChecking = false,
            legacyRecoverySheetOpen = true,
        )
        _state.value = if (result.hasForeignFiles) {
            next.copy(toast = "有旧恢复码文件不属于当前的库，未删除，请核对后手动处理")
        } else {
            next
        }
    }

    fun closeLegacyRecoveryMigration() {
        _state.value = _state.value.copy(
            legacyRecoverySheetOpen = false,
            legacyRecoveryCodeRevealed = "",
            legacyRecoveryForeignPaths = emptyList(),
            legacyRecoveryNoLockscreenNote = false,
        )
    }

    /**
     * 只有验身并核对通过后打开的旧恢复码弹层里才能确认删除；不允许绕过验身直接清盘。
     * 逐文件重新核对：只删内容匹配且能解开当前库的文件，不属于当前库或删除失败的文件留在盘上并提示。
     */
    fun confirmDeleteLegacyRecoveryFiles() {
        if (!_state.value.legacyRecoverySheetOpen) {
            toast("请先验证身份并查看旧恢复码")
            return
        }
        if (_state.value.legacyRecoveryChecking) return
        val gen = lockGen.get()
        val seq = legacyRecoveryReqSeq.get()
        _state.value = _state.value.copy(legacyRecoveryChecking = true)
        bg {
            val result = runCatching { repo.deleteLegacyRecoveryFiles() }.getOrNull()
            val remaining = repo.inspectLegacyRecoveryFiles()
            main.post {
                if (lockGen.get() != gen || legacyRecoveryReqSeq.get() != seq) return@post
                if (result == null) {
                    _state.value = _state.value.copy(
                        legacyRecoveryChecking = false,
                        toast = "清理旧恢复码文件失败，请稍后重试",
                    )
                    return@post
                }
                val remainingPaths = remaining.displayPaths
                val foreign = result.foreignPaths.distinct()
                val failed = (result.failedPaths + remainingPaths.filter { it !in foreign }).distinct()
                if (failed.isEmpty() && foreign.isEmpty()) {
                    _state.value = _state.value.copy(
                        legacyRecoveryFiles = emptyList(),
                        legacyRecoveryForeignPaths = emptyList(),
                        legacyRecoveryDeleteFailedPaths = emptyList(),
                        legacyRecoverySheetOpen = false,
                        legacyRecoveryCodeRevealed = "",
                        legacyRecoveryNoLockscreenNote = false,
                        legacyRecoveryChecking = false,
                        toast = "旧版明文恢复码文件已清零删除",
                    )
                } else {
                    val note = when {
                        failed.isNotEmpty() && foreign.isNotEmpty() ->
                            "部分旧恢复码文件删除失败，请按提示路径手动删除；有旧恢复码文件不属于当前的库，未删除，请核对后手动处理"
                        failed.isNotEmpty() -> "部分旧恢复码文件删除失败，请按提示路径手动删除"
                        else -> "有旧恢复码文件不属于当前的库，未删除，请核对后手动处理"
                    }
                    _state.value = _state.value.copy(
                        legacyRecoveryFiles = remainingPaths,
                        legacyRecoveryForeignPaths = foreign,
                        legacyRecoveryDeleteFailedPaths = failed,
                        legacyRecoveryChecking = false,
                        toast = note,
                    )
                }
            }
        }
    }

    /**
     * 通知点进来。推送里带了 gateway（网关公网地址）时先切到对应网关，
     * 否则保留当前；旧 Broker 不带这个字段，行为不变。
     */
    fun markFromNotification(
        gateway: String? = null,
        kind: String? = null,
        joinRequestId: String? = null,
        diskWriteEventId: String? = null,
    ) {
        // 深睡里定时器没跑：点通知先按真实流逝时间补锁，再决定去哪，免得锁前把通知目标清掉。
        if (repo.isUnlocked() && VaultSession.autoLock.dueNow()) lockNow()
        val target = gateway?.takeIf { it.isNotBlank() }?.let { g ->
            _state.value.pairings.firstOrNull { normalizeGatewayUrl(it.url) == normalizeGatewayUrl(g) }
        }
        val switched = target != null && target.id != _state.value.activePairingId
        if (switched && target != null) {
            prefs.activePairingId = target.id
        }
        val isDiskWrite = kind == Notifications.KIND_DISK_WRITE
        val cleanEventId = diskWriteEventId?.takeIf { BrokerClient.isValidEventId(it) }.orEmpty()
        _state.value = _state.value.copy(
            fromNotification = true,
            activePairingId = target?.id ?: _state.value.activePairingId,
            pending = if (switched) emptyList() else _state.value.pending,
            selectedPending = if (switched) null else _state.value.selectedPending,
            joinRequests = if (switched) emptyList() else _state.value.joinRequests,
            focusJoinRequestId = if (kind == "join") joinRequestId.orEmpty() else "",
            leases = if (switched) emptyList() else _state.value.leases,
            diskWriteEvents = if (switched) emptyList() else _state.value.diskWriteEvents,
            openDiskWriteEvent = if (switched || isDiskWrite) null else _state.value.openDiskWriteEvent,
            pendingDiskWriteEventId = if (isDiskWrite) cleanEventId else _state.value.pendingDiskWriteEventId,
            pendingOpenDiskWrites = if (isDiskWrite) true else _state.value.pendingOpenDiskWrites,
        )
        if (switched) onActiveChanged()
        if (!isDiskWrite && repo.isUnlocked()) openVault()
        if (isDiskWrite && repo.isUnlocked()) {
            _state.value = _state.value.copy(pendingDiskWriteEventId = "", pendingOpenDiskWrites = false, fromNotification = false)
            if (cleanEventId.isNotBlank()) openDiskWriteDetail(cleanEventId) else openDiskWrites()
        }
    }

    /** Activity onStart：后台待够了时间就锁，没到就接着用。 */
    fun onActivityStart() {
        if (VaultSession.onActivityStart()) VaultSession.lockAll()
    }

    /** Activity onStop：最后一个 Activity 停下才开始后台计时；转屏不算。 */
    fun onActivityStop(changingConfigurations: Boolean) = VaultSession.onActivityStop(changingConfigurations)

    fun setPicking(value: Boolean) = VaultSession.autoLock.setPicking(value)

    /** 手动锁上 / 远端解绑 / 换密钥：不管弹层是否持着锁，立刻锁。 */
    fun lockNow() {
        VaultSession.autoLock.clearHolds()
        VaultSession.lockAll()
    }

    /** 认证途中被切走之类：有弹层持锁就先不锁。 */
    fun lock() {
        if (!VaultSession.autoLock.held) VaultSession.lockAll()
    }

    /** 库已锁（任一路径）：清界面上所有解锁后才有的东西。 */
    private fun applyLocked() {
        lockGen.incrementAndGet()
        autoLockPasswordReqSeq.incrementAndGet()
        passwordSheetReqSeq.incrementAndGet()
        legacyRecoveryReqSeq.incrementAndGet()
        clearPendingPasswordOsAuth()
        clearPendingLegacyRecoveryAuth()
        repo.lock()
        clearImport()
        pendingOverwriteRequest = null
        pendingVaultBytes?.fill(0)
        pendingVaultBytes = null
        _state.value = scrubForLock(_state.value).copy(
            screen = if (repo.exists()) Screen.Unlock else Screen.Setup,
            message = when {
                _state.value.pendingOpenDiskWrites -> "有落盘审计通知待查看"
                _state.value.pending.isNotEmpty() || _state.value.fromNotification -> "有请求待批准"
                else -> ""
            },
            canFingerprint = repo.canFingerprint(),
            hasPassword = repo.hasPassword(),
            biometricSealError = "",
            biometricSealRequestId = 0,
            legacyRecoveryFiles = repo.inspectLegacyRecoveryFiles().displayPaths,
            legacyRecoverySheetOpen = false,
            legacyRecoveryCodeRevealed = "",
            legacyRecoveryNoLockscreenNote = false,
            legacyRecoveryAuthPromptOpen = false,
            legacyRecoveryAuthError = "",
            legacyRecoveryAuthBusy = false,
            legacyRecoveryChecking = false,
            recoveryPreview = if (!repo.exists()) _state.value.recoveryPreview.ifBlank { VaultCrypto.newRecoveryCode() } else "",
        )
    }

    fun prepareBiometricKey() {
        repo.prepareBiometricKey()
    }

    fun createVault(authSucceeded: Boolean = true, biometricUnavailableReason: String = "") {
        val code = _state.value.recoveryPreview
        val gen = lockGen.get()
        bg {
            val sealOutcome = try {
                repo.create(code, sealBiometric = authSucceeded)
            } catch (e: VaultCommittedException) {
                markAllGatewaysPending()
                main.post {
                    applyLocked()
                    val activeKey = _state.value.activePairing?.let(::pairingRemoteKey)
                    _state.value = _state.value.copy(
                        message = e.message ?: "",
                        toast = e.message ?: "",
                        loading = false,
                        vaultOverwriteAvailable = activeKey != null && replaceMarkers.pendingToken(activeKey) != null,
                    )
                }
                return@bg
            }
            markAllGatewaysPending()
            if (lockGen.get() != gen) {
                repo.lock()
                return@bg
            }
            val decision = VaultAuthFlow.decideAfterCreate(
                sealOutcome = sealOutcome,
                authSucceeded = authSucceeded,
                unavailableReason = biometricUnavailableReason,
            )
            val toast = if (sealOutcome is BiometricSealOutcome.Sealed) {
                "指纹封存已启用，请继续设置解锁密码"
            } else {
                decision.biometricSealError
            }
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                applyPostAuth(decision, preferred = Screen.Vault, toastOverride = toast)
            }
        }
    }

    fun unlock(code: String) {
        val urgent = _state.value.fromNotification || _state.value.pending.isNotEmpty()
        val gen = lockGen.get()
        bg {
            repo.unlock(code)
            if (lockGen.get() != gen) {
                repo.lock()
                return@bg
            }
            val decision = VaultAuthFlow.decideAfterUnlock(
                via = UnlockMethod.RECOVERY,
                canFingerprint = repo.canFingerprint(),
                hasPassword = repo.hasPassword(),
                hasPendingOrNotification = urgent,
            )
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                applyPostAuth(decision)
            }
        }
    }

    fun unlockWithPassword(password: String) {
        val urgent = _state.value.fromNotification || _state.value.pending.isNotEmpty()
        val gen = lockGen.get()
        bg {
            repo.unlockWithPassword(password)
            if (lockGen.get() != gen) {
                repo.lock()
                return@bg
            }
            val decision = VaultAuthFlow.decideAfterUnlock(
                via = UnlockMethod.PASSWORD,
                canFingerprint = repo.canFingerprint(),
                hasPassword = repo.hasPassword(),
                hasPendingOrNotification = urgent,
            )
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                applyPostAuth(decision)
            }
        }
    }

    fun consumeBiometricSealRequest(requestId: Int) {
        if (_state.value.biometricSealRequestId == requestId) {
            _state.value = _state.value.copy(biometricSealRequestId = 0)
        }
    }

    fun sealBiometricAfterAuth() {
        val gen = lockGen.get()
        bg {
            val outcome = repo.sealBiometricWrap()
            val ready = repo.canFingerprint()
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                when (outcome) {
                    BiometricSealOutcome.Sealed -> _state.value = _state.value.copy(
                        canFingerprint = ready,
                        biometricSealError = "",
                        toast = "已启用指纹封存，下次可直接指纹解锁",
                    )
                    BiometricSealOutcome.NotAttempted -> {
                        val msg = "指纹封存尚未完成，请点击「立即启用指纹封存」重试"
                        _state.value = _state.value.copy(
                            canFingerprint = ready,
                            biometricSealError = msg,
                            toast = msg,
                        )
                    }
                    is BiometricSealOutcome.Failed -> {
                        val msg = VaultAuthFlow.formatBiometricSealError(outcome.error)
                        _state.value = _state.value.copy(
                            canFingerprint = ready,
                            biometricSealError = msg,
                            toast = msg,
                        )
                    }
                }
            }
        }
    }

    fun onBiometricSealCancelled(reason: String = "") {
        if (!repo.isUnlocked()) return
        val msg = VaultAuthFlow.formatBiometricCancelMessage(reason)
        _state.value = _state.value.copy(
            canFingerprint = repo.canFingerprint(),
            biometricSealError = msg,
            toast = msg,
        )
    }

    fun onBiometricSealUnavailable(reason: String) {
        if (!repo.isUnlocked()) return
        val msg = reason.ifBlank { "当前设备未录入指纹或未开启锁屏，暂无法启用指纹封存" }
        _state.value = _state.value.copy(
            canFingerprint = repo.canFingerprint(),
            biometricSealError = msg,
            toast = msg,
        )
    }

    fun completeOnboardingWithPassword(password: String, confirm: String) {
        if (!repo.isUnlocked() || _state.value.screen != Screen.SetupSecurity || repo.hasPassword()) {
            _state.value = _state.value.copy(formError = "当前不在首次安全引导中，请在「设置 → 解锁密码」验证后设置")
            return
        }
        VaultAuthFlow.validatePassword(password, confirm)?.let { err ->
            _state.value = _state.value.copy(formError = err)
            return
        }
        _state.value = _state.value.copy(formError = "")
        val gen = lockGen.get()
        bg {
            val res = runCatching {
                repo.setInitialPasswordInOnboarding(password) {
                    lockGen.get() == gen && _state.value.screen == Screen.SetupSecurity
                }
            }
            val committed = res.getOrNull() == true
            if (committed && lockGen.get() == gen) {
                pushVaultQuiet()
            }
            val hasBio = repo.canFingerprint()
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                res.fold(
                    onSuccess = { ok ->
                        if (!ok) return@fold
                        openVault(Screen.Vault)
                        _state.value = _state.value.copy(
                            hasPassword = repo.hasPassword(),
                            canFingerprint = hasBio,
                            toast = if (hasBio) "保险库已就绪：已启用指纹和解锁密码" else "解锁密码已设置（可随时开启指纹封存）",
                        )
                    },
                    onFailure = { err ->
                        _state.value = _state.value.copy(formError = err.message ?: "设置解锁密码失败")
                    },
                )
            }
        }
    }

    fun skipOnboardingPassword() {
        if (!repo.isUnlocked()) return
        repo.revokeOnboardingPasswordGrant()
        val hasBio = repo.canFingerprint()
        openVault(Screen.Vault)
        _state.value = _state.value.copy(
            toast = if (hasBio) {
                "已跳过密码设置，可随时在「设置 → 解锁密码」中补设"
            } else {
                "已跳过密码设置且未启用指纹封存，建议在「设置」中补设"
            },
        )
    }

    private fun applyPostAuth(
        decision: PostAuthDecision,
        preferred: Screen? = null,
        toastOverride: String? = null,
    ) {
        if (!repo.isUnlocked()) return
        val nextSealReq = if (decision.shouldAutoPromptBiometricSeal) ++sealRequestSeq else 0
        if (decision.destination == PostAuthDestination.SECURITY_ONBOARDING) {
            pushVaultQuiet()
            _state.value = _state.value.copy(
                screen = Screen.SetupSecurity,
                onboardingSource = decision.onboardingSource ?: OnboardingSource.CREATE,
                items = repo.items(),
                message = "",
                formError = "",
                fromNotification = false,
                canFingerprint = repo.canFingerprint(),
                hasPassword = repo.hasPassword(),
                biometricSealError = decision.biometricSealError,
                biometricSealRequestId = nextSealReq,
                legacyRecoveryFiles = repo.inspectLegacyRecoveryFiles().displayPaths,
                recoveryPreview = "",
                toast = toastOverride ?: decision.biometricSealError.ifBlank { _state.value.toast },
            )
            return
        }
        openVault(preferred)
        if (!repo.isUnlocked()) return
        _state.value = _state.value.copy(
            biometricSealError = decision.biometricSealError,
            biometricSealRequestId = nextSealReq,
            toast = toastOverride ?: _state.value.toast,
        )
    }

    private fun clearPendingPasswordOsAuth(onlyIfId: Long? = null) {
        synchronized(pendingPasswordOsAuthLock) {
            val cur = pendingPasswordOsAuth ?: return
            if (onlyIfId != null && cur.id != onlyIfId) return
            cur.challenge.consumed = true
            pendingPasswordOsAuth = null
        }
    }

    /** 打开设置页「解锁密码」弹层，刷新本机可用的强指纹 / 系统锁屏能力。 */
    fun openPasswordSheet() {
        if (!repo.isUnlocked()) return
        clearPendingPasswordOsAuth()
        passwordSheetReqSeq.incrementAndGet()
        _state.value = _state.value.copy(
            passwordSheetOpen = true,
            passwordSheetError = "",
            passwordSheetBusy = false,
            passwordSheetCanBiometric = usableBiometric(),
            passwordSheetCanDeviceCredential = usableDeviceCredential(),
        )
    }

    /** 关闭「解锁密码」弹层：取消任何飞行中的密码变更校验和未完成的系统认证挑战。 */
    fun closePasswordSheet() {
        clearPendingPasswordOsAuth()
        passwordSheetReqSeq.incrementAndGet()
        if (!_state.value.passwordSheetOpen && _state.value.passwordSheetError.isBlank() && !_state.value.passwordSheetBusy) return
        _state.value = _state.value.copy(
            passwordSheetOpen = false,
            passwordSheetError = "",
            passwordSheetBusy = false,
        )
    }

    fun clearPasswordSheetError() {
        if (_state.value.passwordSheetError.isBlank()) return
        _state.value = _state.value.copy(passwordSheetError = "")
    }

    private fun failPasswordSheet(message: String) {
        if (_state.value.passwordSheetOpen) {
            _state.value = _state.value.copy(passwordSheetError = message, passwordSheetBusy = false)
        } else {
            toast(message)
        }
    }

    /**
     * 密码已真的写盘成功：如实提示并按仓库实际状态更新 hasPassword。
     * 只有仍解锁、还是发起这次请求的那个弹层（代次与弹层序号都没变且弹层仍开着）才关闭弹层并清 error/busy；
     * 用户已经关掉/新开了弹层、或中途锁库时，绝不动新弹层的状态，提示照常给。
     */
    private fun landPasswordWriteSuccess(gen: Int, seq: Long, toast: String) {
        val currentHasPassword = repo.hasPassword()
        val sameSheet = lockGen.get() == gen &&
            passwordSheetReqSeq.get() == seq &&
            _state.value.passwordSheetOpen
        if (!sameSheet) {
            _state.value = _state.value.copy(
                hasPassword = currentHasPassword,
                toast = toast,
            )
            return
        }
        clearPendingPasswordOsAuth()
        _state.value = _state.value.copy(
            hasPassword = currentHasPassword,
            passwordSheetOpen = false,
            passwordSheetError = "",
            passwordSheetBusy = false,
            toast = toast,
        )
    }

    /** 密码写盘失败：仍解锁且还是同一个弹层就在弹层里报错，否则（已锁库/弹层已换）只 toast。 */
    private fun landPasswordWriteFailure(gen: Int, seq: Long, message: String) {
        val sameSession = VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get()) &&
            passwordSheetReqSeq.get() == seq &&
            _state.value.passwordSheetOpen
        if (sameSession) {
            _state.value = _state.value.copy(passwordSheetError = message, passwordSheetBusy = false)
        } else {
            toast(message)
        }
    }

    /**
     * 验旧密码后更换解锁密码。验证与写入在 [VaultRepository] 里连着完成；
     * 旧密码验错、取消或中途锁库时本地 password.wrap 纹丝不动且不触发推送。
     */
    fun changePasswordWithOldPassword(oldPassword: String, newPassword: String, confirm: String) {
        if (!repo.isUnlocked()) {
            closePasswordSheet()
            return
        }
        if (!repo.hasPassword()) {
            failPasswordSheet("当前还没有设置解锁密码")
            return
        }
        if (oldPassword.isEmpty()) {
            failPasswordSheet("请先输入当前解锁密码")
            return
        }
        VaultAuthFlow.validatePassword(newPassword, confirm)?.let { err ->
            failPasswordSheet(err)
            return
        }
        clearPendingPasswordOsAuth()
        val gen = lockGen.get()
        val seq = passwordSheetReqSeq.incrementAndGet()
        _state.value = _state.value.copy(passwordSheetError = "", passwordSheetBusy = true)
        bg {
            val res = runCatching {
                repo.changePasswordWithOldPassword(oldPassword, newPassword) {
                    lockGen.get() == gen && passwordSheetReqSeq.get() == seq && _state.value.passwordSheetOpen
                }
            }
            val committed = res.getOrNull() == true
            passwordWriteDoneGateForTest?.invoke()
            if (committed && repo.isUnlocked() && lockGen.get() == gen) {
                pushVaultQuiet()
            }
            main.post {
                res.fold(
                    onSuccess = { ok ->
                        if (!ok) {
                            if (VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get()) &&
                                passwordSheetReqSeq.get() == seq
                            ) {
                                _state.value = _state.value.copy(passwordSheetBusy = false)
                            }
                            return@fold
                        }
                        landPasswordWriteSuccess(gen, seq, "解锁密码已更新")
                    },
                    onFailure = { err ->
                        landPasswordWriteFailure(gen, seq, err.message ?: VaultRepository.WRONG_OLD_PASSWORD)
                    },
                )
            }
        }
    }

    /** 验旧密码后清除解锁密码。 */
    fun clearPasswordWithOldPassword(oldPassword: String) {
        if (!repo.isUnlocked()) {
            closePasswordSheet()
            toast("库已上锁，请先解锁")
            return
        }
        if (!repo.hasPassword()) {
            failPasswordSheet("当前还没有设置解锁密码")
            return
        }
        if (oldPassword.isEmpty()) {
            failPasswordSheet("请先输入当前解锁密码")
            return
        }
        clearPendingPasswordOsAuth()
        val gen = lockGen.get()
        val seq = passwordSheetReqSeq.incrementAndGet()
        _state.value = _state.value.copy(passwordSheetError = "", passwordSheetBusy = true)
        bg {
            val res = runCatching {
                repo.clearPasswordWithOldPassword(oldPassword) {
                    lockGen.get() == gen && passwordSheetReqSeq.get() == seq && _state.value.passwordSheetOpen
                }
            }
            val committed = res.getOrNull() == true
            passwordWriteDoneGateForTest?.invoke()
            if (committed && repo.isUnlocked() && lockGen.get() == gen) {
                pushVaultQuiet()
            }
            main.post {
                res.fold(
                    onSuccess = { ok ->
                        if (!ok) {
                            if (VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get()) &&
                                passwordSheetReqSeq.get() == seq
                            ) {
                                _state.value = _state.value.copy(passwordSheetBusy = false)
                            }
                            return@fold
                        }
                        landPasswordWriteSuccess(gen, seq, "解锁密码已清除")
                    },
                    onFailure = { err ->
                        landPasswordWriteFailure(gen, seq, err.message ?: VaultRepository.WRONG_OLD_PASSWORD)
                    },
                )
            }
        }
    }

    /** 验恢复码后首次设置解锁密码（仅限尚未设密码的库；已有密码必须先验旧密码或强指纹）。 */
    fun changePasswordWithRecoveryCode(recoveryCode: String, newPassword: String, confirm: String) {
        if (!repo.isUnlocked()) {
            closePasswordSheet()
            return
        }
        if (repo.hasPassword()) {
            failPasswordSheet("已有解锁密码，请使用旧密码或强指纹验证")
            return
        }
        if (recoveryCode.isBlank()) {
            failPasswordSheet("请先输入恢复码")
            return
        }
        VaultAuthFlow.validatePassword(newPassword, confirm)?.let { err ->
            failPasswordSheet(err)
            return
        }
        clearPendingPasswordOsAuth()
        val gen = lockGen.get()
        val seq = passwordSheetReqSeq.incrementAndGet()
        _state.value = _state.value.copy(passwordSheetError = "", passwordSheetBusy = true)
        bg {
            val res = runCatching {
                repo.changePasswordWithRecoveryCode(recoveryCode, newPassword) {
                    lockGen.get() == gen && passwordSheetReqSeq.get() == seq && _state.value.passwordSheetOpen
                }
            }
            val committed = res.getOrNull() == true
            passwordWriteDoneGateForTest?.invoke()
            if (committed && repo.isUnlocked() && lockGen.get() == gen) {
                pushVaultQuiet()
            }
            main.post {
                res.fold(
                    onSuccess = { ok ->
                        if (!ok) {
                            if (VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get()) &&
                                passwordSheetReqSeq.get() == seq
                            ) {
                                _state.value = _state.value.copy(passwordSheetBusy = false)
                            }
                            return@fold
                        }
                        landPasswordWriteSuccess(gen, seq, "解锁密码已设置")
                    },
                    onFailure = { err ->
                        landPasswordWriteFailure(gen, seq, err.message ?: VaultRepository.WRONG_RECOVERY_CODE)
                    },
                )
            }
        }
    }

    /**
     * 发起强指纹认证挑战以设置或更换解锁密码。
     * 新密码暂存在内存私有字段（绝不进 UiState），挑战取消、完成或锁库时立即清除。
     */
    fun beginPasswordBiometricChange(newPassword: String, confirm: String): Long? {
        if (!repo.isUnlocked() || !_state.value.passwordSheetOpen) return null
        if (!usableBiometric()) {
            failPasswordSheet("这台手机没有可用指纹，请改用旧密码验证")
            return null
        }
        VaultAuthFlow.validatePassword(newPassword, confirm)?.let { err ->
            failPasswordSheet(err)
            return null
        }
        return startPendingPasswordOsAuth(PasswordOsAuthKind.STRONG_BIOMETRIC, PasswordOsAction.Set(newPassword))
    }

    /** 发起强指纹认证挑战以清除解锁密码。 */
    fun beginPasswordBiometricClear(): Long? {
        if (!repo.isUnlocked() || !_state.value.passwordSheetOpen) return null
        if (!repo.hasPassword()) {
            failPasswordSheet("当前还没有设置解锁密码")
            return null
        }
        if (!usableBiometric()) {
            failPasswordSheet("这台手机没有可用指纹，请改用旧密码验证")
            return null
        }
        return startPendingPasswordOsAuth(PasswordOsAuthKind.STRONG_BIOMETRIC, PasswordOsAction.Clear)
    }

    /** 发起系统锁屏认证挑战以首次设置解锁密码（仅限当前未设密码的设备）。 */
    fun beginFirstPasswordDeviceAuth(newPassword: String, confirm: String): Long? {
        if (!repo.isUnlocked() || !_state.value.passwordSheetOpen) return null
        if (repo.hasPassword()) {
            failPasswordSheet("已有解锁密码，请使用旧密码或强指纹验证")
            return null
        }
        if (!usableDeviceCredential()) {
            failPasswordSheet("当前设备未开启系统锁屏，请改用恢复码验证")
            return null
        }
        VaultAuthFlow.validatePassword(newPassword, confirm)?.let { err ->
            failPasswordSheet(err)
            return null
        }
        return startPendingPasswordOsAuth(PasswordOsAuthKind.DEVICE_CREDENTIAL, PasswordOsAction.Set(newPassword))
    }

    private fun startPendingPasswordOsAuth(kind: PasswordOsAuthKind, action: PasswordOsAction): Long? {
        clearPendingPasswordOsAuth()
        val challenge = runCatching { repo.issuePasswordOsAuthChallenge(kind) }.getOrElse { err ->
            failPasswordSheet(err.message ?: "无法发起身份验证")
            return null
        }
        val id = passwordOsAuthSeq.incrementAndGet()
        val gen = lockGen.get()
        val seq = passwordSheetReqSeq.incrementAndGet()
        synchronized(pendingPasswordOsAuthLock) {
            pendingPasswordOsAuth = PendingPasswordOsAuth(
                id = id,
                challenge = challenge,
                action = action,
                lockGen = gen,
                sheetSeq = seq,
            )
        }
        _state.value = _state.value.copy(passwordSheetError = "")
        return id
    }

    /**
     * 系统 BiometricPrompt 认证通过后由 MainActivity 回调消费一次性挑战。
     * 不接收外部 via 字符串：权限类型、动作与解锁代次均在发起挑战时锁定。
     */
    internal fun confirmPendingPasswordOsAuth(challengeId: Long) {
        val pending = synchronized(pendingPasswordOsAuthLock) {
            val cur = pendingPasswordOsAuth
            if (cur == null || cur.id != challengeId) return
            pendingPasswordOsAuth = null
            cur
        }
        if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), pending.lockGen, lockGen.get()) ||
            !_state.value.passwordSheetOpen ||
            passwordSheetReqSeq.get() != pending.sheetSeq
        ) {
            pending.challenge.consumed = true
            return
        }
        when (pending.challenge.kind) {
            PasswordOsAuthKind.STRONG_BIOMETRIC -> if (!usableBiometric()) {
                pending.challenge.consumed = true
                failPasswordSheet("这台手机没有可用指纹，请改用旧密码验证")
                return
            }
            PasswordOsAuthKind.DEVICE_CREDENTIAL -> if (repo.hasPassword() || !usableDeviceCredential()) {
                pending.challenge.consumed = true
                failPasswordSheet("当前状态不能使用系统锁屏验证，请改用旧密码或强指纹验证")
                return
            }
        }
        val hadPassword = repo.hasPassword()
        val gen = pending.lockGen
        val seq = pending.sheetSeq
        _state.value = _state.value.copy(passwordSheetError = "", passwordSheetBusy = true)
        bg {
            val res = runCatching {
                val shouldCommit = {
                    lockGen.get() == gen && passwordSheetReqSeq.get() == seq && _state.value.passwordSheetOpen
                }
                when (val act = pending.action) {
                    is PasswordOsAction.Set -> repo.changePasswordWithOsAuth(pending.challenge, act.newPassword, shouldCommit)
                    PasswordOsAction.Clear -> repo.clearPasswordWithOsAuth(pending.challenge, shouldCommit)
                }
            }
            val committed = res.getOrNull() == true
            passwordWriteDoneGateForTest?.invoke()
            if (committed && repo.isUnlocked() && lockGen.get() == gen) {
                pushVaultQuiet()
            }
            main.post {
                res.fold(
                    onSuccess = { ok ->
                        if (!ok) {
                            if (VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get()) &&
                                passwordSheetReqSeq.get() == seq
                            ) {
                                _state.value = _state.value.copy(passwordSheetBusy = false)
                            }
                            return@fold
                        }
                        val cleared = pending.action is PasswordOsAction.Clear
                        landPasswordWriteSuccess(
                            gen = gen,
                            seq = seq,
                            toast = when {
                                cleared -> "解锁密码已清除"
                                hadPassword -> "解锁密码已更新"
                                else -> "解锁密码已设置"
                            },
                        )
                    },
                    onFailure = { err ->
                        landPasswordWriteFailure(gen, seq, err.message ?: "身份验证已失效，请重试")
                    },
                )
            }
        }
    }

    /** 取消或失败的系统认证挑战：立即作废挑战并清除内存中的待设新密码。 */
    fun cancelPendingPasswordOsAuth(challengeId: Long? = null, errorMessage: String = "") {
        clearPendingPasswordOsAuth(onlyIfId = challengeId)
        if (errorMessage.isNotBlank() && _state.value.passwordSheetOpen) {
            _state.value = _state.value.copy(passwordSheetError = errorMessage, passwordSheetBusy = false)
        }
    }

    /** 批准兜底：密码校验过才走正常批准；错密码只提示，不动库。 */
    fun approveWithPassword(password: String) {
        val id = _state.value.selectedPending?.request_id ?: return
        approveRequestWithPassword(id, password)
    }

    fun approveRequestWithPassword(expectedRequestId: String, password: String) {
        when (
            val check = ApprovalPolicy.validateApproval(
                _state.value.pending,
                _state.value.selectedPending?.request_id,
                expectedRequestId,
                ApprovalPolicy.VIA_PASSWORD,
            )
        ) {
            is ApprovalValidation.TargetChanged -> {
                _state.value = _state.value.copy(toast = check.reason)
                return
            }
            is ApprovalValidation.Rejected -> {
                _state.value = _state.value.copy(toast = check.reason)
                return
            }
            is ApprovalValidation.Allowed -> {}
        }
        val gen = lockGen.get()
        val gate = approvePasswordGateForTest
        bg {
            gate?.invoke()
            // 校验和批准用同一次校验结果；途中锁库（哪怕随后重新解锁）作废，不能拿验证结果去批。
            val ok = repo.verifyPassword(password)
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                if (!ok) {
                    _state.value = _state.value.copy(toast = "密码不对")
                    return@post
                }
                // 锁库（含随后重解锁）后 lockGen 已变，上面已拦下；再确认请求仍在待批准列表里。
                if (_state.value.pending.none { it.request_id == expectedRequestId }) return@post
                approveRequest(expectedRequestId, via = ApprovalPolicy.VIA_PASSWORD)
            }
        }
    }

    fun unlockWithFingerprint() {
        val gen = lockGen.get()
        bg {
            repo.unlockWithFingerprint()
            if (lockGen.get() != gen) {
                repo.lock()
                return@bg
            }
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                openVault()
            }
        }
    }

    private fun openVault(preferred: Screen? = null) {
        if (!repo.isUnlocked()) return
        // 开库即同步一次：先拉网关上的库按条目合并，再把本地有而网关没有的推上去。
        syncVault()
        val pendingDw = _state.value.pendingOpenDiskWrites
        val pendingDwId = _state.value.pendingDiskWriteEventId
        val wantPending = preferred == Screen.Pending ||
            (!pendingDw && _state.value.fromNotification) ||
            _state.value.pending.isNotEmpty()
        val screen = when {
            pendingDw && pendingDwId.isNotBlank() -> Screen.DiskWriteDetail
            pendingDw -> Screen.DiskWrites
            preferred == Screen.Pair || preferred == Screen.Pairings || preferred == Screen.Settings ||
                preferred == Screen.Edit || preferred == Screen.Item ||
                preferred == Screen.Leases || preferred == Screen.DiskWrites || preferred == Screen.DiskWriteDetail -> preferred
            wantPending -> Screen.Pending
            else -> Screen.Vault
        }
        _state.value = _state.value.copy(
            screen = screen,
            items = repo.items(),
            message = "",
            fromNotification = false,
            pendingOpenDiskWrites = false,
            pendingDiskWriteEventId = "",
            openDiskWriteEventId = if (pendingDw && pendingDwId.isNotBlank()) pendingDwId else _state.value.openDiskWriteEventId,
            canFingerprint = repo.canFingerprint(),
            hasPassword = repo.hasPassword(),
            biometricSealError = "",
            biometricSealRequestId = 0,
            legacyRecoveryFiles = repo.inspectLegacyRecoveryFiles().displayPaths,
            recoveryPreview = "",
        )
        when {
            screen == Screen.DiskWriteDetail && pendingDwId.isNotBlank() -> {
                loadDiskWriteDetail(pendingDwId)
                loadLeases(silent = true)
            }
            screen == Screen.DiskWrites -> {
                loadDiskWriteEvents(silent = false)
                loadLeases(silent = true)
            }
            screen == Screen.Pending -> silentRefresh(forceOpen = true, showLoading = _state.value.pending.isEmpty())
            _state.value.pending.isEmpty() && _state.value.activePairing != null -> {
                // 解锁进来时没有待批准：通知栏里那条审批通知多半已经过期了，顺手收掉（不碰落盘通知）
                dropStaleNotifications()
            }
        }
    }

    fun go(screen: Screen) {
        val loading = screen == Screen.Pending && _state.value.pending.isEmpty() && _state.value.activePairing != null
        _state.value = _state.value.copy(
            screen = screen,
            message = "",
            formError = "",
            timedOut = if (screen == Screen.Pending) _state.value.timedOut else false,
            loading = if (screen == Screen.Pending) loading else _state.value.loading,
        )
        if (screen == Screen.Pending) silentRefresh(forceOpen = true, showLoading = loading)
    }

    fun openItem(id: String) {
        _state.value = _state.value.copy(screen = Screen.Item, openItemId = id, formError = "")
    }

    fun openHistory(id: String) {
        _state.value = _state.value.copy(screen = Screen.HistoryDetail, openHistoryId = id)
    }

    fun startEdit(id: String?) {
        _state.value = _state.value.copy(screen = Screen.Edit, editingId = id, formError = "")
    }

    /** 条目保存规则：名必填、密码/备注至少一项、名称+别名全库唯一（忽略大小写）。返回错误文案，null = 通过。 */
    private fun validateItem(editingId: String?, name: String, secret: String, note: String): String? {
        val trimmed = name.trim()
        if (trimmed.isEmpty()) return "给它一个名称。"
        if (secret.isBlank() && note.isBlank()) return "密码和备注至少填一个。"
        val taken = _state.value.items
            .filter { it.id != editingId }
            .flatMap { listOf(it.name) + it.aliases }
            .map { it.lowercase() }
        if (trimmed.lowercase() in taken) return "这个名称或别名已经存在，库内必须唯一。"
        return null
    }

    fun saveItem(name: String, secret: String, note: String = "", via: String = ApprovalPolicy.VIA_NONE) {
        val trimmed = name.trim()
        val editing = _state.value.editingId
        if (!repo.isUnlocked()) return
        ApprovalPolicy.checkItemSave(overwriting = editing != null, via = via)?.let {
            _state.value = _state.value.copy(formError = it)
            return
        }
        validateItem(editing, trimmed, secret, note)?.let {
            _state.value = _state.value.copy(formError = it)
            return
        }
        val prev = editing?.let { id -> _state.value.items.firstOrNull { it.id == id } }
        runCatching {
            if (editing == null) {
                repo.add(trimmed, secret, note)
                _state.value = _state.value.copy(
                    items = repo.items(),
                    screen = Screen.Vault,
                    formError = "",
                    toast = "已添加",
                )
            } else {
                repo.update(editing, trimmed, secret, note)
                _state.value = _state.value.copy(
                    items = repo.items(),
                    openItemId = editing,
                    screen = Screen.Item,
                    formError = "",
                    toast = "已保存",
                )
                if (prev != null && (prev.secret != secret || prev.note != note)) {
                    checkItemActiveLeases(editing, trimmed, "已修改")
                }
            }
        }.onFailure { _state.value = _state.value.copy(formError = it.message ?: "无法保存") }
    }

    fun clearFormError() {
        if (_state.value.formError.isNotBlank()) _state.value = _state.value.copy(formError = "")
    }

    fun addItem(name: String, secret: String, note: String = "") {
        saveItem(name, secret, note)
    }

    fun deleteItem(id: String) {
        val prev = _state.value.items.firstOrNull { it.id == id }
        runCatching {
            repo.delete(id)
            _state.value = _state.value.copy(
                items = repo.items(),
                screen = Screen.Vault,
                openItemId = if (_state.value.openItemId == id) null else _state.value.openItemId,
                toast = "已删除",
            )
            if (prev != null) {
                checkItemActiveLeases(id, prev.name, "已删除")
            }
        }.onFailure { _state.value = _state.value.copy(toast = it.message ?: "无法删除") }
    }

    fun exportVault(): ByteArray {
        check(repo.isUnlocked()) { "库已上锁，请先解锁再导出" }
        val bytes = repo.exportBytes()
        val stamp = SimpleDateFormat("M月d日", Locale.CHINA).format(Date())
        prefs.lastExportAt = stamp
        _state.value = _state.value.copy(lastExportAt = stamp, toast = "已生成密文备份 · 需要恢复码才能解开")
        return bytes
    }

    /** 选好的 .eu1 备份字节，等 sheet 里输完恢复码再落盘。 */
    private var pendingVaultBytes: ByteArray? = null

    /** 文件已选好：先验下像个备份，再弹恢复码输入。 */
    fun onVaultBackupPicked(raw: ByteArray) {
        val looks = raw.size in 32..64 * 1024 * 1024 &&
            runCatching { String(raw, 0, raw.size.coerceAtMost(64), Charsets.UTF_8).contains("\"kdf\"") }.getOrDefault(false)
        if (!looks) {
            _state.value = _state.value.copy(toast = "不是 easy-unlocker 的密文备份")
            return
        }
        pendingVaultBytes = raw
        _state.value = _state.value.copy(vaultImportPrompt = true)
    }

    fun cancelVaultImport() {
        pendingVaultBytes = null
        _state.value = _state.value.copy(vaultImportPrompt = false)
    }

    /** 覆盖式导入：写入备份文件、作废旧密码包与旧指纹封存，再用这份备份的恢复码解锁。 */
    fun confirmVaultImport(code: String) {
        val raw = pendingVaultBytes ?: return
        val gen = lockGen.get()
        val previousOverwriteRequest = pendingOverwriteRequest
        bg {
            try {
                repo.importBytes(raw, code)
            } catch (e: VaultCommittedException) {
                // 新库已经落盘但提交后收尾失败：切回解锁页，固定提示用新库恢复码重新解锁，不能说“导入失败”。
                markAllGatewaysPending()
                main.post {
                    applyLocked()
                    val activeKey = _state.value.activePairing?.let(::pairingRemoteKey)
                    _state.value = _state.value.copy(
                        message = e.message ?: "已导入，请用新库的恢复码重新解锁",
                        toast = e.message ?: "已导入，请用新库的恢复码重新解锁",
                        loading = false,
                        vaultOverwriteAvailable = activeKey != null && replaceMarkers.pendingToken(activeKey) != null,
                    )
                }
                return@bg
            }
            markAllGatewaysPending()
            if (lockGen.get() != gen) {
                repo.lock()
                return@bg
            }
            val decision = VaultAuthFlow.decideAfterImport(
                canFingerprint = repo.canFingerprint(),
                hasPassword = repo.hasPassword(),
            )
            main.post {
                pendingVaultBytes = null
                // 只有弹层/确认还是导入前那一个才关；同步结果若先到并弹了新确认，不能把它关掉。
                val stillOldOverwrite = pendingOverwriteRequest === previousOverwriteRequest
                if (stillOldOverwrite) pendingOverwriteRequest = null
                val activeKey = _state.value.activePairing?.let(::pairingRemoteKey)
                _state.value = _state.value.copy(
                    vaultImportPrompt = false,
                    vaultOverwritePrompt = if (stillOldOverwrite) false else _state.value.vaultOverwritePrompt,
                    vaultOverwriteAvailable = activeKey != null && replaceMarkers.pendingToken(activeKey) != null,
                )
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                applyPostAuth(decision, preferred = Screen.Vault, toastOverride = "备份已导入，请启用指纹并设置解锁密码")
            }
        }
    }

    /** 解析 Bitwarden 未加密导出，解析成功后进勾选页。密码只留在内存，不进 UiState。 */
    fun beginImport(raw: String) {
        if (!repo.isUnlocked()) {
            _state.value = _state.value.copy(message = "库已锁上，请先解锁再导入。")
            return
        }
        _state.value = _state.value.copy(loading = true, message = "")
        val gen = lockGen.get()
        Thread {
            val parsed = runCatching { BitwardenAdapter.parse(raw) }
            main.post {
                parsed
                    .onSuccess { result ->
                        if (!unlockedSince(gen)) {
                            // 解析期间库被锁上（比如被切到后台），别再进勾选页。
                            clearImport()
                            _state.value = _state.value.copy(loading = false, message = "库已锁上，请重新解锁后再导入。")
                        } else if (result.entries.isEmpty()) {
                            clearImport()
                            _state.value = _state.value.copy(
                                loading = false,
                                message = "没有可导入的条目。${importNotice(result)}",
                            )
                        } else {
                            pendingImport = result.entries
                            _state.value = _state.value.copy(
                                loading = false,
                                screen = Screen.Import,
                                importOptions = result.entries.map {
                                    ImportOption(it.id, it.name, it.aliases.firstOrNull().orEmpty())
                                },
                                importSelected = emptySet(),
                                importNotice = importNotice(result),
                                message = "",
                                formError = "",
                            )
                        }
                    }
                    .onFailure {
                        clearImport()
                        _state.value = _state.value.copy(loading = false, message = it.message ?: "导入失败")
                    }
            }
        }.start()
    }

    fun toggleImport(id: Int) {
        val picked = _state.value.importSelected
        _state.value = _state.value.copy(
            importSelected = if (id in picked) picked - id else picked + id,
        )
    }

    /** 全选/取消全选只作用于当前可见（搜索过滤后）的条目。 */
    fun toggleAllImport(visible: List<Int>) {
        if (visible.isEmpty()) return
        val picked = _state.value.importSelected
        val allOn = visible.all { it in picked }
        _state.value = _state.value.copy(
            importSelected = if (allOn) picked - visible.toSet() else picked + visible,
        )
    }

    fun confirmImport() {
        val picked = pendingImport.filter { it.id in _state.value.importSelected }
        if (picked.isEmpty()) {
            _state.value = _state.value.copy(toast = "先勾选要导入的条目")
            return
        }
        runCatching {
            require(repo.isUnlocked()) { "库已锁上，请重新解锁后再导入。" }
            repo.importEntries(picked)
        }.onSuccess { merged ->
            val stamp = SimpleDateFormat("M月d日", Locale.CHINA).format(Date())
            prefs.lastImportAt = stamp
            val toast = importResultText(merged)
            clearImport()
            _state.value = _state.value.copy(
                items = repo.items(),
                screen = Screen.Vault,
                openItemId = null,
                    formError = "",
                toast = toast,
                lastImportAt = stamp,
            )
        }.onFailure {
            clearImport()
            _state.value = _state.value.copy(
                screen = Screen.Settings,
                message = it.message ?: "导入失败",
            )
        }
    }

    fun cancelImport() {
        clearImport()
        _state.value = _state.value.copy(screen = Screen.Settings, message = "")
    }

    private fun clearImport() {
        pendingImport = emptyList()
        _state.value = _state.value.copy(
            importOptions = emptyList(),
            importSelected = emptySet(),
            importNotice = "",
        )
    }

    private fun importNotice(result: BitwardenAdapter.Result): String {
        val parts = mutableListOf("共 ${result.candidateCount} 条可导入条目")
        if (result.skippedOtherType > 0) parts += "${result.skippedOtherType} 条非登录/非安全笔记已忽略"
        if (result.skippedNoSecret > 0) parts += "${result.skippedNoSecret} 条密码和备注都是空的"
        if (result.skippedDuplicate > 0) parts += "${result.skippedDuplicate} 条重名"
        return parts.joinToString(" · ")
    }

    private fun importResultText(merged: ImportMergeResult): String {
        if (merged.imported == 0 && merged.backfilled == 0) {
            return "没有导入：名称都已存在且备注非空（跳过 ${merged.skippedName} 条）"
        }
        val parts = mutableListOf<String>()
        if (merged.imported > 0) parts += "已导入 ${merged.imported} 条"
        if (merged.backfilled > 0) parts += "${merged.backfilled} 条同名条目补上了备注"
        if (merged.skippedName > 0) parts += "跳过 ${merged.skippedName} 条重名"
        if (merged.droppedAliases > 0) parts += "${merged.droppedAliases} 个用户名和别的条目重名，没记成别名"
        return parts.joinToString(" · ")
    }

    /**
     * 添加或更新一台网关（不再覆盖已有的）。URL 已存在就更新那台的设备令牌（换 token 场景），
     * 否则新增一条并切过去。保险库不受影响。
     */
    fun pair(url: String, pairingToken: String, name: String) {
        val cleanUrl = url.trim().trimEnd('/')
        if (cleanUrl.isEmpty() || pairingToken.isBlank()) {
            _state.value = _state.value.copy(formError = "Broker 地址和 pairing token 都要填。")
            return
        }
        _state.value = _state.value.copy(loading = true, formError = "", message = "")
        val gen = lockGen.get()
        Thread {
            runCatching {
                val label = name.trim().ifBlank { gatewayLabel(cleanUrl) }
                val deviceToken = BrokerClient(cleanUrl, "").pair(pairingToken, label, repo.vaultId())
                val existing = _state.value.pairings.firstOrNull {
                    normalizeGatewayUrl(it.url) == normalizeGatewayUrl(cleanUrl)
                }
                val entry = existing?.copy(name = label, url = cleanUrl, deviceToken = deviceToken)
                    ?: Pairing(UUID.randomUUID().toString(), label, cleanUrl, deviceToken, System.currentTimeMillis())
                if (existing != null) {
                    replaceMarkers.migratePending(pairingRemoteKey(existing), pairingRemoteKey(entry))
                }
                val next = if (existing == null) _state.value.pairings + entry
                else _state.value.pairings.map { if (it.id == existing.id) entry else it }
                pairingStore.save(next)
                pruneReplaceMarkers(next)
                prefs.activePairingId = entry.id
                if (pushToken.isNotBlank()) {
                    runCatching { BrokerClient(cleanUrl, deviceToken).registerPushToken(pushToken) }
                }
                next to (existing == null)
            }.onSuccess { (next, added) ->
                main.post {
                    pendingOverwriteRequest = null
                    val activeEntry = next.firstOrNull { it.id == prefs.activePairingId }
                    land(gen, _state.value.copy(
                        pairings = next,
                        activePairingId = prefs.activePairingId,
                        vaultOverwritePrompt = false,
                        vaultOverwriteAvailable = activeEntry != null &&
                            replaceMarkers.pendingToken(pairingRemoteKey(activeEntry)) != null,
                        pending = emptyList(),
                        selectedPending = null,
                        joinRequests = emptyList(),
                        joinLinkUrl = "",
                        focusJoinRequestId = "",
                        loading = false,
                        formError = "",
                        toast = if (added) "已添加网关" else "已更新网关",
                        screen = Screen.Pairings,
                    ))
                    onActiveChanged()
                    startWatching()
                }
            }.onFailure { error ->
                main.post {
                    land(gen, _state.value.copy(
                        loading = false,
                        formError = error.message ?: "配对失败",
                    ))
                }
            }
        }.start()
    }

    /** 切换网关：只换「往哪儿发」，本地条目一点不动。旧网关的待批准请求属于它，先清掉。 */
    fun switchPairing(id: String) {
        applySwitch(id, openPending = false)
    }

    /** 「别的网关有待批准」的入口：切过去，并把那条请求直接展开，省一次点击。 */
    fun switchPairingForPending(id: String) {
        if (id == _state.value.activePairingId) {
            silentRefresh(forceOpen = true, showLoading = _state.value.pending.isEmpty())
            return
        }
        applySwitch(id, openPending = true)
    }

    private fun applySwitch(id: String, openPending: Boolean) {
        val target = _state.value.pairings.firstOrNull { it.id == id } ?: return
        if (id == _state.value.activePairingId) return
        prefs.activePairingId = id
        pendingOverwriteRequest = null
        _state.value = _state.value.copy(
            activePairingId = id,
            vaultOverwritePrompt = false,
            vaultOverwriteAvailable = replaceMarkers.pendingToken(pairingRemoteKey(target)) != null,
            pending = emptyList(),
            selectedPending = null,
            joinRequests = emptyList(),
            joinLinkUrl = "",
            focusJoinRequestId = "",
            leases = emptyList(),
            leasesError = "",
            diskWriteEvents = emptyList(),
            diskWritesError = "",
            openDiskWriteEvent = null,
            openDiskWriteEventId = "",
            itemLeasePrompt = null,
            incoming = false,
            timedOut = false,
            offline = false,
            message = "",
            toast = "已切到 ${target.name}",
        )
        onActiveChanged()
        startWatching()
        silentRefresh(showLoading = true, allowAutoOpen = openPending)
    }

    /**
     * 当前网关变了。设备是按网关存的（`devicesByPairing`），所以「设备」那一行天然跟着换；
     * 这里只负责把新网关的设备拉一遍、并把它从「其它网关待批准」里摘掉。
     */
    private fun onActiveChanged() {
        _state.value = _state.value.copy(
            otherPending = _state.value.otherPending.filterNot { it.pairingId == _state.value.activePairingId },
        )
        devicesLoadedFor = _state.value.activePairingId
        loadDevices()
        loadLeases(silent = true)
    }

    /** 冷启动/回前台补一次设备表：设置页「设备」那行不该等到点进设备页才有内容。 */
    private fun loadDevicesIfStale() {
        val id = _state.value.activePairingId
        if (id.isEmpty() || id == devicesLoadedFor) return
        devicesLoadedFor = id
        loadDevices()
    }

    /** 改网关显示名。只改本地标签；Broker 那边记住的还是当初配对时的设备名。 */
    fun renamePairing(id: String, name: String) {
        val trimmed = name.trim()
        if (trimmed.isEmpty()) {
            _state.value = _state.value.copy(toast = "名字不能为空")
            return
        }
        val next = _state.value.pairings.map { if (it.id == id) it.copy(name = trimmed) else it }
        pairingStore.save(next)
        _state.value = _state.value.copy(pairings = next, toast = "已改名")
    }

    fun removePairing(id: String) {
        val removed = _state.value.pairings.firstOrNull { it.id == id }
        if (removed != null) replaceMarkers.clearPending(pairingRemoteKey(removed))
        val next = _state.value.pairings.filterNot { it.id == id }
        pairingStore.save(next)
        pruneReplaceMarkers(next)
        val wasActive = id == _state.value.activePairingId
        val nextActive = if (wasActive) (next.firstOrNull()?.id ?: "") else _state.value.activePairingId
        prefs.activePairingId = nextActive
        val activeNext = next.firstOrNull { it.id == nextActive }
        if (wasActive) pendingOverwriteRequest = null
        _state.value = _state.value.copy(
            pairings = next,
            activePairingId = nextActive,
            vaultOverwritePrompt = if (wasActive) false else _state.value.vaultOverwritePrompt,
            vaultOverwriteAvailable = activeNext != null &&
                replaceMarkers.pendingToken(pairingRemoteKey(activeNext)) != null,
            pending = if (wasActive) emptyList() else _state.value.pending,
            selectedPending = if (wasActive) null else _state.value.selectedPending,
            joinRequests = if (wasActive) emptyList() else _state.value.joinRequests,
            joinLinkUrl = if (wasActive) "" else _state.value.joinLinkUrl,
            focusJoinRequestId = if (wasActive) "" else _state.value.focusJoinRequestId,
            leases = if (wasActive) emptyList() else _state.value.leases,
            leasesError = if (wasActive) "" else _state.value.leasesError,
            diskWriteEvents = if (wasActive) emptyList() else _state.value.diskWriteEvents,
            diskWritesError = if (wasActive) "" else _state.value.diskWritesError,
            openDiskWriteEvent = if (wasActive) null else _state.value.openDiskWriteEvent,
            openDiskWriteEventId = if (wasActive) "" else _state.value.openDiskWriteEventId,
            itemLeasePrompt = if (wasActive) null else _state.value.itemLeasePrompt,
            devicesByPairing = _state.value.devicesByPairing - id,
            devicesErrorByPairing = _state.value.devicesErrorByPairing - id,
            otherPending = _state.value.otherPending.filterNot { it.pairingId == id },
            toast = "已删除网关",
        )
        if (nextActive.isEmpty()) stopWatching() else if (wasActive) {
            onActiveChanged()
            startWatching()
            silentRefresh(allowAutoOpen = false)
        }
    }

    // ---------- 设备管理：配对码 / 设备列表 / 撤销 / 续期 ----------

    fun openDevices() {
        _state.value = _state.value.copy(
            screen = Screen.Devices,
            devicesLoading = true,
            pairCode = "",
            pairCodeExpiresAt = 0,
            pairCodeRole = "",
        )
        loadDevices()
    }

    /**
     * 拉所有已配网关的设备表：设备属于各自的 Broker，设备页要看全，设置页只显示当前那台的条数。
     *
     * 不走 `bg{}`——它的 catch 会 releaseVault 并弹全局错误，一台下线的网关不该影响整机。
     * 单台失败只记在那台的 error 上（401 = 那边的审批端已经失效）。
     */
    fun loadDevices() {
        val pairings = _state.value.pairings.filter { it.deviceToken.isNotBlank() }
        if (pairings.isEmpty()) {
            _state.value = _state.value.copy(
                devicesByPairing = emptyMap(),
                devicesErrorByPairing = emptyMap(),
                devicesLoading = false,
            )
            return
        }
        _state.value = _state.value.copy(devicesLoading = true)
        Thread {
            val lists = mutableMapOf<String, List<PairedDevice>>()
            val errors = mutableMapOf<String, String>()
            pairings.forEach { pairing ->
                runCatching { BrokerClient(pairing.url, pairing.deviceToken).devices() }
                    .onSuccess { lists[pairing.id] = it }
                    .onFailure { errors[pairing.id] = it.message ?: "加载设备失败" }
            }
            main.post {
                val alive = _state.value.pairings.map { it.id }.toSet()
                _state.value = _state.value.copy(
                    devicesByPairing = _state.value.devicesByPairing.filterKeys { it in alive } + lists,
                    devicesErrorByPairing = _state.value.devicesErrorByPairing.filterKeys { it in alive } + errors,
                    devicesLoading = false,
                )
            }
        }.start()
    }

    /**
     * 生成一次性配对码：10 分钟有效。
     * role=requester → 新机器 `easyGet pair --code <码>`；role=approver → 桌面 GUI 输码配对。
     */
    fun createPairCode(role: String = "requester") {
        val pairing = _state.value.activePairing ?: return
        _state.value = _state.value.copy(devicesLoading = true)
        val gen = lockGen.get()
        bg {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).createPairCode(role) }
            main.post {
                result.fold(
                    onSuccess = { (code, expiresAt) ->
                        land(gen, _state.value.copy(
                            pairCode = code,
                            pairCodeExpiresAt = expiresAt,
                            pairCodeRole = role,
                            devicesLoading = false,
                        ))
                    },
                    onFailure = { e ->
                        land(gen, _state.value.copy(devicesLoading = false, message = e.message ?: "生成配对码失败"))
                    },
                )
            }
        }
    }

    fun clearPairCode() {
        _state.value = _state.value.copy(pairCode = "", pairCodeExpiresAt = 0, pairCodeRole = "")
    }

    /**
     * 扫码配对：扫到桌面 QR（{v,kind:"eu-pair",broker,s,k,n}）后，
     * 让 broker 在本租户下创建设备并把密封令牌挂到 session 上等桌面来取。
     * QR 的 broker 必须与当前网关一致——跨网关扫码一律拒，防止把令牌挂到别的服务器。
     */
    fun pairOffer(qrText: String) {
        val pairing = _state.value.activePairing ?: return
        val payload = try {
            JSONObject(qrText)
        } catch (e: Exception) {
            _state.value = _state.value.copy(toast = "不是 easy-unlocker 的配对二维码")
            return
        }
        if (payload.optString("kind") != "eu-pair" ||
            payload.optString("s").isBlank() ||
            payload.optString("k").isBlank()
        ) {
            _state.value = _state.value.copy(toast = "不是 easy-unlocker 的配对二维码")
            return
        }
        val want = payload.optString("broker").trimEnd('/').lowercase()
        val have = pairing.url.trimEnd('/').lowercase()
        if (want != have) {
            _state.value = _state.value.copy(toast = "二维码指向的网关与当前不一致，先切过去再扫")
            return
        }
        val session = payload.optString("s")
        val pub = payload.optString("k")
        val name = payload.optString("n").ifBlank { "desktop" }
        _state.value = _state.value.copy(loading = true)
        val gen = lockGen.get()
        bg {
            val result = runCatching {
                BrokerClient(pairing.url, pairing.deviceToken).pairOffer(session, pub, name, "approver")
            }
            main.post {
                result.fold(
                    onSuccess = {
                        land(gen, _state.value.copy(
                            loading = false,
                            screen = Screen.Devices,
                            toast = "已把「$name」配成批准端，桌面稍候即通",
                        ))
                    },
                    onFailure = { e ->
                        land(gen, _state.value.copy(loading = false, message = e.message ?: "扫码配对失败"))
                    },
                )
            }
        }
    }

    /** 库落盘后静默同步到当前网关：blob 全程密文，broker 不解读。 */
    private fun pushVaultQuiet() {
        pushVaultOverrideForTest?.let {
            it()
            return
        }
        runVaultSync(VaultSyncer::push)
    }

    /** 手动刷新 / 开库 / 回前台：从网关拉库按条目合并，网络失败保留本地库。 */
    fun syncVault() = runVaultSync(VaultSyncer::pull)

    /** 手动入口：从同步状态处打开覆盖确认弹层，记下当前网关与换库令牌。 */
    fun requestVaultOverwrite() {
        val pairing = _state.value.activePairing ?: return
        val remoteKey = pairingRemoteKey(pairing)
        val markerToken = replaceMarkers.pendingToken(remoteKey) ?: return
        pendingOverwriteRequest = VaultOverwriteRequest(remoteKey, repo.vaultReplaceToken(), markerToken)
        _state.value = _state.value.copy(vaultOverwritePrompt = true, vaultOverwriteAvailable = true)
    }

    /** 用户确认「用本机库覆盖网关」：只有这一步会跳过合并整份上传。 */
    fun confirmVaultOverwrite() {
        val request = pendingOverwriteRequest
        pendingOverwriteRequest = null
        _state.value = _state.value.copy(vaultOverwritePrompt = false)
        val pairing = _state.value.activePairing
        val valid = request != null && pairing != null &&
            pairingRemoteKey(pairing) == request.remoteKey &&
            repo.vaultReplaceToken() == request.replaceToken &&
            replaceMarkers.pendingToken(request.remoteKey) == request.markerToken
        if (!valid) {
            _state.value = _state.value.copy(
                toast = "网关或本机库已变化，请重新确认是否覆盖",
                vaultOverwriteAvailable = pairing != null &&
                    replaceMarkers.pendingToken(pairingRemoteKey(pairing)) != null,
            )
            return
        }
        val confirmed = request!!
        runVaultSync { remoteKey, remote ->
            if (remoteKey != confirmed.remoteKey) SyncResult.OverwriteRequired
            else overwriteRemote(remoteKey, remote, confirmed.replaceToken, confirmed.markerToken)
        }
    }

    fun cancelVaultOverwrite() {
        pendingOverwriteRequest = null
        val pairing = _state.value.activePairing
        _state.value = _state.value.copy(
            vaultOverwritePrompt = false,
            vaultOverwriteAvailable = pairing != null &&
                replaceMarkers.pendingToken(pairingRemoteKey(pairing)) != null,
        )
    }

    /** 不走 bg{}——同步失败不该弹全局错误、更不该锁库。 */
    private fun runVaultSync(op: VaultSyncer.(String, VaultRemote) -> SyncResult) {
        val pairing = _state.value.activePairing ?: return
        if (pairing.deviceToken.isBlank() || !repo.exists()) return
        val gen = lockGen.get()
        val remoteKey = pairingRemoteKey(pairing)
        Thread {
            val result = syncer.op(remoteKey, BrokerClient(pairing.url, pairing.deviceToken))
            main.post {
                if (VaultSession.remoteLatch.onSync(pairing.id, result)) {
                    remoteLock(if (result == SyncResult.Unauthorized) UNBOUND_REASON else "网关上的库换了密钥，已上锁")
                }
                // 同步期间锁过库：结果（含状态文案）一律丢弃，不把锁前的信息带到锁后界面。
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                val stillActive = _state.value.activePairingId == pairing.id
                val markerToken = replaceMarkers.pendingToken(remoteKey)
                if (result == SyncResult.OverwriteRequired) {
                    if (!stillActive) return@post
                    val autoPrompt = markerToken != null && !replaceMarkers.wasAutoPrompted(remoteKey, markerToken)
                    if (autoPrompt && markerToken != null) {
                        replaceMarkers.markAutoPrompted(remoteKey, markerToken)
                        pendingOverwriteRequest = VaultOverwriteRequest(remoteKey, repo.vaultReplaceToken(), markerToken)
                        _state.value = _state.value.copy(
                            vaultSync = result.label(),
                            vaultOverwritePrompt = true,
                            vaultOverwriteAvailable = true,
                            items = repo.items(),
                            hasPassword = repo.hasPassword(),
                            canFingerprint = repo.canFingerprint(),
                        )
                    } else {
                        pendingOverwriteRequest = null
                        _state.value = _state.value.copy(
                            vaultSync = result.label(),
                            vaultOverwritePrompt = false,
                            vaultOverwriteAvailable = markerToken != null,
                            items = repo.items(),
                            hasPassword = repo.hasPassword(),
                            canFingerprint = repo.canFingerprint(),
                        )
                    }
                    return@post
                }
                if (markerToken == null) pendingOverwriteRequest = null
                val overwritePrompt = if (markerToken == null) false else _state.value.vaultOverwritePrompt
                val overwriteAvailable = stillActive && markerToken != null
                if (result == SyncResult.UpToDate && _state.value.vaultSync.isNotBlank()) {
                    _state.value = _state.value.copy(
                        vaultOverwritePrompt = overwritePrompt,
                        vaultOverwriteAvailable = overwriteAvailable,
                        hasPassword = repo.hasPassword(),
                        canFingerprint = repo.canFingerprint(),
                    )
                    return@post
                }
                _state.value = _state.value.copy(
                    vaultSync = result.label(),
                    vaultOverwritePrompt = overwritePrompt,
                    vaultOverwriteAvailable = overwriteAvailable,
                    items = repo.items(),
                    hasPassword = repo.hasPassword(),
                    canFingerprint = repo.canFingerprint(),
                )
            }
        }.start()
    }

    fun renewDevice() {
        val pairing = _state.value.activePairing ?: return
        bg {
            val result = runCatching {
                val client = BrokerClient(pairing.url, pairing.deviceToken)
                client.renewDevice() to client.devices()
            }
            main.post {
                result.fold(
                    onSuccess = { (expiresAt, list) ->
                        _state.value = _state.value.copy(
                            devicesByPairing = _state.value.devicesByPairing + (pairing.id to list),
                            toast = "已续期，有效期至 ${deviceDate(expiresAt)}",
                        )
                    },
                    onFailure = { e -> _state.value = _state.value.copy(message = e.message ?: "续期失败") },
                )
            }
        }
    }

    /** 给设备改名。改的是那台 Broker 上的设备名；设备页按网关分组，所以要带上是哪台网关。 */
    fun renameDevice(pairingId: String, id: String, name: String) {
        val pairing = _state.value.pairings.firstOrNull { it.id == pairingId } ?: return
        val trimmed = name.trim()
        if (trimmed.isEmpty()) {
            _state.value = _state.value.copy(toast = "名字不能为空")
            return
        }
        bg {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).renameDevice(id, trimmed) }
            main.post {
                result.fold(
                    onSuccess = {
                        loadDevices()
                        _state.value = _state.value.copy(toast = "已改名")
                    },
                    onFailure = { e -> _state.value = _state.value.copy(message = e.message ?: "改名失败") },
                )
            }
        }
    }

    /**
     * 撤销一台设备（可以是别的网关上的）。撤销本机在那台的记录 = 从这台网点登出：
     * 那条配对记录同时清掉，否则 App 会留着一张已经失效的令牌。
     */
    fun revokeDevice(pairingId: String, id: String) {
        val pairing = _state.value.pairings.firstOrNull { it.id == pairingId } ?: return
        val isSelf = _state.value.devicesByPairing[pairingId]?.firstOrNull { it.id == id }?.current == true
        val wasActive = pairingId == _state.value.activePairingId
        val gen = lockGen.get()
        bg {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).revokeDevice(id) }
            main.post {
                result.fold(
                    onSuccess = {
                        if (isSelf) {
                            removePairing(pairing.id)
                            land(gen, _state.value.copy(
                                screen = if (wasActive) Screen.Settings else _state.value.screen,
                                toast = "已登出这台设备",
                            ))
                        } else {
                            loadDevices()
                            loadLeases(silent = true)
                            land(gen, _state.value.copy(toast = "已撤销"))
                        }
                    },
                    onFailure = { e -> land(gen, _state.value.copy(message = e.message ?: "撤销失败")) },
                )
            }
        }
    }

    fun refreshPending() {
        silentRefresh(forceOpen = true, showLoading = _state.value.pending.isEmpty())
    }

    fun retryPending() {
        silentRefresh(forceOpen = true, showLoading = true)
    }

    /**
     * 别的网关有没有待批准。只数数量、只写 `otherPending`：一台网关连不上不该影响整机，
     * 所以这里既不走 `bg{}`（它的 catch 会 releaseVault + 弹全局错误），也不碰 offline。
     */
    private fun pollOtherGateways() {
        val activeId = _state.value.activePairingId
        val others = _state.value.pairings.filter { it.id != activeId && it.deviceToken.isNotBlank() }
        if (others.isEmpty()) {
            if (_state.value.otherPending.isNotEmpty()) {
                _state.value = _state.value.copy(otherPending = emptyList())
            }
            return
        }
        if (otherPolling) return
        otherPolling = true
        Thread {
            val outcomes = mutableMapOf<String, Throwable?>()
            val found = buildList {
                others.forEach { pairing ->
                    val count = runCatching {
                        val c = BrokerClient(pairing.url, pairing.deviceToken)
                        c.pending().count { it.state == "waiting" } + runCatching { c.joinRequests().size }.getOrDefault(0)
                    }.onFailure { outcomes[pairing.id] = it }.getOrNull() ?: return@forEach
                    outcomes[pairing.id] = null
                    if (count > 0) add(OtherPending(pairing.id, count))
                }
            }
            main.post {
                otherPolling = false
                // 别的网关把这台手机解绑了也要锁：库是同一份。
                // 只说是哪台网关；当前网关好好的，它的审批通知不动。
                val unbound = outcomes.filter { (id, e) -> VaultSession.remoteLatch.onPendingFetch(id, e) }.keys
                if (unbound.isNotEmpty()) {
                    val names = others.filter { it.id in unbound }.map { it.name.ifBlank { gatewayLabel(it.url) } }
                    remoteLock(otherGatewayUnboundReason(names), dropNotifications = false)
                }
                // 期间可能删了网关、或把它切成了当前网关（那就归主循环管）
                val alive = _state.value.pairings.map { it.id }.toSet()
                val nowActive = _state.value.activePairingId
                _state.value = _state.value.copy(
                    otherPending = found.filter { it.pairingId in alive && it.pairingId != nowActive },
                )
            }
        }.start()
    }

    private fun silentRefresh(
        forceOpen: Boolean = false,
        showLoading: Boolean = false,
        allowAutoOpen: Boolean = true,
    ) {
        val broker = client() ?: return
        val pairingId = _state.value.activePairingId
        if (showLoading) _state.value = _state.value.copy(loading = true, offline = false)
        val gen = lockGen.get()
        bg {
            val list = try {
                broker.pending().filter { it.state == "waiting" }
            } catch (e: Exception) {
                main.post {
                    if (VaultSession.remoteLatch.onPendingFetch(pairingId, e)) {
                        remoteLock(UNBOUND_REASON)
                    }
                    if (_state.value.activePairingId == pairingId) {
                        _state.value = _state.value.copy(loading = false, offline = true)
                    }
                }
                return@bg
            }
            val joins = runCatching { broker.joinRequests() }.getOrDefault(emptyList())
            val prevMap = _state.value.pending.associateBy { it.request_id }
            val items = repo.items()
            val mapped = list.map { req ->
                val kept = prevMap[req.request_id]
                val itemId = kept?.selectedItemId ?: repo.matchOrNull(req.item)?.id
                val item = itemId?.let { id -> items.firstOrNull { it.id == id } }
                val rows = if (ReservedItem.isBundleRequest(req.item)) {
                    req.items.mapIndexed { idx, bi ->
                        val prevRow = kept?.bundleRows?.getOrNull(idx)
                        val rowItemId = prevRow?.selectedItemId ?: repo.matchOrNull(bi.item)?.id
                        val rowItem = rowItemId?.let { id -> items.firstOrNull { it.id == id } }
                        BundleRowState(
                            env = bi.env,
                            item = bi.item,
                            requestedField = bi.field,
                            selectedItemId = rowItemId,
                            selectedField = prevRow?.selectedField
                                ?: rowItem?.let { VaultField.requestedOrDefault(bi.field, it.secret, it.note) }
                                ?: VaultField.PASSWORD,
                            checked = prevRow?.checked ?: true,
                        )
                    }
                } else {
                    emptyList()
                }
                val maxLease = ApprovalPolicy.effectiveMaxLeaseTtl(req)
                val leaseChoice = ApprovalPolicy.resolveApprovedLeaseTtl(req, kept?.selectedLeaseTtl ?: maxLease)
                req.copy(
                    lease_ttl = maxLease,
                    selectedItemId = itemId,
                    selectedField = kept?.selectedField
                        ?: item?.let { VaultField.requestedOrDefault(req.field, it.secret, it.note) },
                    bundleRows = rows,
                    selectedLeaseTtl = leaseChoice,
                    firstSeenAt = kept?.firstSeenAt?.takeIf { it > 0 } ?: System.currentTimeMillis(),
                )
            }
            main.post {
                VaultSession.remoteLatch.onPendingFetch(pairingId, null)
                // 请求飞行途中网关被切走了：这份结果属于旧网关，丢掉，别污染新网关的待批准
                if (_state.value.activePairingId != pairingId) return@post
                val prevSelectedId = _state.value.selectedPending?.request_id
                val rawSelected = PendingSelection.resolveDisplayedPending(mapped, prevSelectedId)
                val switchedDisplayed = prevSelectedId != null && rawSelected != null && rawSelected.request_id != prevSelectedId
                val finalSelected = if (switchedDisplayed && ReservedItem.isBundleRequest(rawSelected!!.item)) {
                    PendingSelection.resetBundleChecks(rawSelected)
                } else {
                    rawSelected
                }
                val finalMapped = if (switchedDisplayed && finalSelected != null) {
                    mapped.map { if (it.request_id == finalSelected.request_id) finalSelected else it }
                } else {
                    mapped
                }
                val prevIds = _state.value.pending.map { it.request_id }.toSet()
                val prevJoinIds = _state.value.joinRequests.map { it.id }.toSet()
                val arrived = finalMapped.any { it.request_id !in prevIds } || joins.any { it.id !in prevJoinIds }
                val hasWork = finalMapped.isNotEmpty() || joins.isNotEmpty()
                // 拉取途中锁过库（含 forceOpen）：不能把界面从锁屏切到待批准页。
                val open = unlockedSince(gen) && (forceOpen || (allowAutoOpen && arrived && hasWork))
                val lockedHint = arrived && hasWork && !repo.isUnlocked()
                val stamp = SimpleDateFormat("HH:mm", Locale.CHINA).format(Date())
                val vanished = prevIds.isNotEmpty() && finalMapped.isEmpty() && joins.isEmpty()
                val dropped = vanished && _state.value.screen == Screen.Pending
                if (dropped) {
                    _state.value.pending.forEach { rememberDecision(it, "expired") }
                }
                // 请求没了就把通知栏里那条一起收掉（不然会挂到用户手动划走）
                if (vanished) dropStaleNotifications()
                val orderedJoins = if (_state.value.focusJoinRequestId.isNotBlank()) {
                    joins.sortedByDescending { it.id == _state.value.focusJoinRequestId }
                } else {
                    joins
                }
                _state.value = _state.value.copy(
                    pending = finalMapped,
                    selectedPending = finalSelected,
                    joinRequests = orderedJoins,
                    loading = false,
                    offline = false,
                    lastSync = stamp,
                    incoming = arrived && hasWork,
                    timedOut = if (dropped) true else _state.value.timedOut,
                    toast = when {
                        dropped -> "请求已结束"
                        switchedDisplayed && _state.value.screen == Screen.Pending -> "当前待批准请求已变化，请重新核对后再确认"
                        else -> _state.value.toast
                    },
                    screen = if (open) Screen.Pending else _state.value.screen,
                    message = when {
                        lockedHint -> "有请求待批准，请先解锁"
                        forceOpen && !hasWork && !_state.value.timedOut -> ""
                        else -> _state.value.message
                    },
                )
            }
        }
    }

    fun selectPending(req: PendingRequest) {
        _state.value = _state.value.copy(selectedPending = req)
    }

    /**
     * 把条目选进指定的那张请求卡（requestId 绑定）。多条 pending 时不串卡；
     * 请求已不在（过期/被撤/已处理）则不动——新条目留在库里但不选给其它请求。
     */
    fun selectItemForRequest(requestId: String, itemId: String) {
        val target = _state.value.pending.firstOrNull { it.request_id == requestId } ?: return
        val item = _state.value.items.firstOrNull { it.id == itemId }
        val next = target.copy(
            selectedItemId = itemId,
            selectedField = item?.let {
                VaultField.requestedOrDefault(target.field, it.secret, it.note)
            },
        )
        _state.value = _state.value.copy(
            pending = _state.value.pending.map { if (it.request_id == requestId) next else it },
            selectedPending = if (_state.value.selectedPending?.request_id == requestId) next else _state.value.selectedPending,
        )
    }

    /**
     * 批准页就地新建：写库 → 找回新条目 → 选进发起表单的那张卡（可能已过期，那就只入库不选中）。
     * 校验/写库失败只写 formError、返回 false——弹层留在原地让用户改。
     */
    fun addItemForPending(requestId: String, name: String, secret: String, note: String): Boolean {
        val trimmed = name.trim()
        validateItem(null, trimmed, secret, note)?.let {
            _state.value = _state.value.copy(formError = it)
            return false
        }
        return runCatching { repo.add(trimmed, secret, note) }.fold(
            onSuccess = {
                val items = repo.items()
                val added = items.firstOrNull { it.name == trimmed }
                _state.value = _state.value.copy(items = items, formError = "", toast = "已添加")
                if (added != null) selectItemForRequest(requestId, added.id)
                true
            },
            onFailure = {
                _state.value = _state.value.copy(formError = it.message ?: "无法保存")
                false
            },
        )
    }

    fun toggleBundleRow(requestId: String, rowIndex: Int) {
        updatePending(requestId) { req ->
            val rows = req.bundleRows.mapIndexed { i, r -> if (i == rowIndex) r.copy(checked = !r.checked) else r }
            req.copy(bundleRows = rows)
        }
    }

    fun selectBundleRowItem(requestId: String, rowIndex: Int, itemId: String) {
        val item = _state.value.items.firstOrNull { it.id == itemId }
        updatePending(requestId) { req ->
            val rows = req.bundleRows.mapIndexed { i, r ->
                if (i == rowIndex) {
                    r.copy(
                        selectedItemId = itemId,
                        selectedField = item?.let { VaultField.requestedOrDefault(r.requestedField, it.secret, it.note) } ?: r.selectedField,
                    )
                } else {
                    r
                }
            }
            req.copy(bundleRows = rows)
        }
    }

    fun selectBundleRowField(requestId: String, rowIndex: Int, field: String) {
        updatePending(requestId) { req ->
            val rows = req.bundleRows.mapIndexed { i, r -> if (i == rowIndex) r.copy(selectedField = field) else r }
            req.copy(bundleRows = rows)
        }
    }

    fun selectLeaseTtl(requestId: String, ttl: Int) {
        updatePending(requestId) { req ->
            req.copy(selectedLeaseTtl = ApprovalPolicy.resolveApprovedLeaseTtl(req, ttl))
        }
    }

    fun addItemForBundleRow(requestId: String, rowIndex: Int, name: String, secret: String, note: String): Boolean {
        val trimmed = name.trim()
        validateItem(null, trimmed, secret, note)?.let {
            _state.value = _state.value.copy(formError = it)
            return false
        }
        return runCatching { repo.add(trimmed, secret, note) }.fold(
            onSuccess = {
                val items = repo.items()
                val added = items.firstOrNull { it.name == trimmed }
                _state.value = _state.value.copy(items = items, formError = "", toast = "已添加")
                if (added != null) selectBundleRowItem(requestId, rowIndex, added.id)
                true
            },
            onFailure = {
                _state.value = _state.value.copy(formError = it.message ?: "无法保存")
                false
            },
        )
    }

    fun generateJoinLink(rotate: Boolean = false) {
        val pairing = _state.value.activePairing ?: return
        val gen = lockGen.get()
        bg {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).createJoinLink(rotate) }
            main.post {
                if (_state.value.activePairingId != pairing.id) return@post
                result.fold(
                    onSuccess = { (joinId, _) ->
                        val link = pairing.url.trimEnd('/') + "/j/" + joinId
                        land(gen, _state.value.copy(joinLinkUrl = link, toast = if (rotate) "加入链接已轮换" else "已生成加入链接"))
                    },
                    onFailure = { e -> land(gen, _state.value.copy(toast = e.message ?: "生成加入链接失败")) },
                )
            }
        }
    }

    fun deleteJoinLink() {
        val pairing = _state.value.activePairing ?: return
        bg {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).deleteJoinLink() }
            main.post {
                if (_state.value.activePairingId != pairing.id) return@post
                result.fold(
                    onSuccess = { _state.value = _state.value.copy(joinLinkUrl = "", toast = "加入链接已作废") },
                    onFailure = { e -> _state.value = _state.value.copy(toast = e.message ?: "作废失败") },
                )
            }
        }
    }

    fun approveJoinRequest(req: JoinRequest) {
        val broker = client() ?: return
        bg {
            val result = runCatching { broker.decideJoinRequest(req.id, "approve", req.pub) }
            main.post {
                result.fold(
                    onSuccess = {
                        _state.value = _state.value.copy(
                            joinRequests = _state.value.joinRequests.filterNot { it.id == req.id },
                            toast = "已批准 ${req.name} 加入",
                        )
                        dropStaleNotifications()
                        loadDevices()
                    },
                    onFailure = { e -> _state.value = _state.value.copy(toast = e.message ?: "批准加入失败") },
                )
            }
        }
    }

    fun denyJoinRequest(req: JoinRequest) {
        val broker = client() ?: return
        bg {
            val result = runCatching { broker.decideJoinRequest(req.id, "deny") }
            main.post {
                result.fold(
                    onSuccess = {
                        _state.value = _state.value.copy(
                            joinRequests = _state.value.joinRequests.filterNot { it.id == req.id },
                            toast = "已拒绝加入申请",
                        )
                        dropStaleNotifications()
                    },
                    onFailure = { e -> _state.value = _state.value.copy(toast = e.message ?: "拒绝失败") },
                )
            }
        }
    }

    private fun updatePending(requestId: String, transform: (PendingRequest) -> PendingRequest) {
        val target = _state.value.pending.firstOrNull { it.request_id == requestId } ?: return
        val next = transform(target)
        _state.value = _state.value.copy(
            pending = _state.value.pending.map { if (it.request_id == requestId) next else it },
            selectedPending = if (_state.value.selectedPending?.request_id == requestId) next else _state.value.selectedPending,
        )
    }

    /** 切换这次放出密码还是备注。 */
    fun selectField(field: String) {
        val cur = _state.value.selectedPending ?: return
        val next = cur.copy(selectedField = field)
        _state.value = _state.value.copy(
            pending = _state.value.pending.map { if (it.request_id == cur.request_id) next else it },
            selectedPending = next,
        )
    }

    fun setRememberAlias(value: Boolean) {
        _state.value = _state.value.copy(rememberAlias = value)
    }

    fun setHaptics(value: Boolean) {
        prefs.haptics = value
        _state.value = _state.value.copy(haptics = value)
    }

    fun setSound(value: Boolean) {
        prefs.sound = value
        _state.value = _state.value.copy(sound = value)
    }

    /**
     * 设置页选中了某一档自动上锁。改严随时生效；改宽松必须先过一道验证。
     * [via] 只可能是指纹回调里给的那个：密码不能从这里进来（密码只在 [confirmAutoLockPassword] 里算）。
     */
    fun setAutoLock(value: AutoLockTimeout, via: String = ApprovalPolicy.VIA_NONE) {
        if (!repo.isUnlocked()) return
        applyAutoLock(value, AutoLockProof.of(via))
    }

    /** 界面该弹哪道验证：不用验 / 指纹 / 解锁密码（没可用指纹时）。 */
    fun autoLockProofFor(value: AutoLockTimeout): AutoLockProof = autoLockChange.proofFor(value)

    /**
     * 这台手机没有可用指纹：放宽自动上锁改用解锁密码。密码框的输入不走 state，只在 Compose 里活。
     * 还没设解锁密码就没东西可验，不去开一个永远输不对的框。
     */
    fun askAutoLockPassword(value: AutoLockTimeout) {
        if (!repo.isUnlocked()) return
        when (autoLockChange.proofFor(value)) {
            AutoLockProof.PASSWORD -> Unit
            // 界面说系统指纹用不了，闸这边却还看到可用指纹：不能静默什么都不发生。
            AutoLockProof.BIOMETRIC -> {
                toast("这台手机的指纹当前用不了，改自动上锁这一步没做成，请先到系统设置里检查指纹")
                return
            }
            // 目标已经不更宽了（别处刚改过）：不需要验证，也不用开框。
            AutoLockProof.NONE -> return
        }
        if (!repo.hasPassword()) {
            _state.value = _state.value.copy(toast = "这台手机没有可用指纹，也还没设解锁密码：先到设置里设一个解锁密码")
            return
        }
        autoLockPasswordReqSeq.incrementAndGet()
        _state.value = _state.value.copy(autoLockPasswordTarget = value, autoLockPasswordError = "")
    }

    fun cancelAutoLockPassword() {
        autoLockPasswordReqSeq.incrementAndGet()
        if (_state.value.autoLockPasswordTarget == null && _state.value.autoLockPasswordError.isBlank()) return
        _state.value = _state.value.copy(autoLockPasswordTarget = null, autoLockPasswordError = "")
    }

    /** 重新开始输入：清掉上一轮的错误字（弹层不关，档位不动）。 */
    fun clearAutoLockPasswordError() {
        if (_state.value.autoLockPasswordError.isBlank()) return
        _state.value = _state.value.copy(autoLockPasswordError = "")
    }

    /**
     * 没可用指纹时，密码验过了才改档位；摸不对就把错误字写在弹层里（不靠 Toast，它会被盖住），
     * 框留着、档位不动。密码只在 [bg] 那个线程里传给保险库现有的解锁校验，用完就没有引用。
     * 验过之后直接落地，不经 `blockedReason`：那里不认“密码”这张凭据。
     * 回来落地前同时核对：未锁库、弹层目标仍等于 [target]、且请求序号未被取消/重开打断。
     */
    fun confirmAutoLockPassword(password: String) {
        val target = _state.value.autoLockPasswordTarget ?: return
        if (!repo.isUnlocked()) {
            autoLockPasswordReqSeq.incrementAndGet()
            _state.value = _state.value.copy(autoLockPasswordTarget = null, autoLockPasswordError = "")
            return
        }
        val gen = lockGen.get()
        val seq = autoLockPasswordReqSeq.get()
        val changer = autoLockChange
        val gate = autoLockVerifyGateForTest
        bg {
            gate?.invoke()
            val reason = changer.passwordError(target, password)
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                if (_state.value.autoLockPasswordTarget != target || autoLockPasswordReqSeq.get() != seq) return@post
                if (reason == null) {
                    commitAutoLock(target)
                } else {
                    _state.value = _state.value.copy(autoLockPasswordError = reason)
                }
            }
        }
    }

    /** 闸过了才真改：内存计时、SharedPreferences、界面里的档位三处一起动。 */
    private fun applyAutoLock(value: AutoLockTimeout, proof: AutoLockProof) {
        autoLockChange.blockedReason(value, proof)?.let { reason ->
            toast(reason)
            return
        }
        commitAutoLock(value)
    }

    /** 真落地。只有两道走得到这里：闸过了，或密码验过了（[confirmAutoLockPassword]）。 */
    private fun commitAutoLock(value: AutoLockTimeout) {
        VaultSession.autoLock.timeout = value
        prefs.autoLock = value
        _state.value = _state.value.copy(
            autoLock = value,
            autoLockPasswordTarget = null,
            autoLockPasswordError = "",
        )
    }

    fun setAutoCloseSeconds(value: Int) {
        prefs.autoCloseSeconds = value
        _state.value = _state.value.copy(autoCloseSeconds = prefs.autoCloseSeconds)
    }

    /** 批准前的一次本地记账。via/field 只用于记录详情页展示，不进协议。 */
    private fun rememberDecision(
        req: PendingRequest,
        decision: String,
        itemName: String = req.item,
        via: String = "",
        field: String = "",
        kind: String = "",
        leaseTtl: Int = 0,
    ) {
        val now = System.currentTimeMillis()
        val next = historyStore.add(
            HistoryEntry(
                requestId = req.request_id,
                at = now,
                item = itemName,
                requester = req.requester,
                purpose = req.purpose,
                target = req.target,
                decision = decision,
                via = via,
                field = field,
                tookMs = if (req.firstSeenAt > 0) (now - req.firstSeenAt).coerceAtLeast(0) else 0,
                commandLine = req.commandLine,
                kind = kind,
                leaseTtl = leaseTtl,
            )
        )
        _state.value = _state.value.copy(history = next)
    }

    /**
     * 远端解绑 / 换密钥：「永不上锁」也不能让一台已被撤掉的手机一直开着库。
     * 同一信号只锁一次，重新解锁后不会被下一轮轮询再锁。
     */
    private fun remoteLock(reason: String, dropNotifications: Boolean = true) {
        if (repo.isUnlocked()) lockNow()
        // 锁着时第一次看到也要说一声，否则解锁后既不锁也不知道发生了什么。
        _state.value = _state.value.copy(message = reason, toast = reason)
        if (dropNotifications) dropStaleNotifications()
    }

    private fun unlockedSince(gen: Int) = VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())

    /** 飞行中的回调落地：起飞后锁过库就留在锁屏，不写回已清掉的东西，见 [landAfterLock]。 */
    private fun land(gen: Int, next: UiState) {
        _state.value = landAfterLock(_state.value, next, unlockedSince(gen))
    }

    private fun holdVault() = VaultSession.autoLock.hold()

    private fun releaseVault() {
        // 弹层开着时后台计时到点也没锁成：松手时补上。
        if (VaultSession.autoLock.release()) VaultSession.lockAll()
    }

    /**
     * 弹层用的库锁包装：批准页新建条目弹层开着时持住锁，用户切去密码管理器
     * 复制密钥回来表单还在；弹层一关（保存/取消/点遮罩）立刻恢复自动上锁。
     */
    fun holdVaultForSheet() = holdVault()

    fun releaseVaultForSheet() = releaseVault()

    fun clearIncoming() {
        if (_state.value.incoming) _state.value = _state.value.copy(incoming = false)
    }

    fun toast(msg: String) {
        _state.value = _state.value.copy(toast = msg)
    }

    fun clearToast() {
        _state.value = _state.value.copy(toast = "")
    }

    fun expireRequest(id: String) {
        val gone = _state.value.pending.firstOrNull { it.request_id == id } ?: return
        val left = _state.value.pending.filterNot { it.request_id == id }
        rememberDecision(gone, "expired")
        _state.value = _state.value.copy(
            pending = left,
            selectedPending = left.firstOrNull { it.request_id == _state.value.selectedPending?.request_id } ?: left.firstOrNull(),
            timedOut = true,
            toast = "已超时",
        )
        dropStaleNotifications()
    }

    /** via 只用于本地批准记录展示与落盘门禁校验；禁止默认值伪装成生物识别。 */
    fun approveSelected(via: String) {
        val id = _state.value.selectedPending?.request_id ?: return
        approveRequest(id, via)
    }

    /** 按显式 request_id 与真实认证方式放行：若操作期间屏幕上的请求已变化，重置勾选并拒绝放行。 */
    fun approveRequest(expectedRequestId: String, via: String) {
        val pending = when (
            val validation = ApprovalPolicy.validateApproval(
                _state.value.pending,
                _state.value.selectedPending?.request_id,
                expectedRequestId,
                via,
            )
        ) {
            is ApprovalValidation.TargetChanged -> {
                val cur = _state.value.selectedPending
                val reset = cur?.let { PendingSelection.resetBundleChecks(it) }
                _state.value = _state.value.copy(
                    selectedPending = reset,
                    pending = if (reset != null) {
                        _state.value.pending.map { if (it.request_id == reset.request_id) reset else it }
                    } else {
                        _state.value.pending
                    },
                    toast = validation.reason,
                )
                return
            }
            is ApprovalValidation.Rejected -> {
                _state.value = _state.value.copy(toast = validation.reason)
                return
            }
            is ApprovalValidation.Allowed -> validation.request
        }
        if (ReservedItem.isListRequest(pending.item)) {
            approveListRequest(pending, via)
            return
        }
        if (ReservedItem.isBundleRequest(pending.item)) {
            approveBundleRequest(pending, via)
            return
        }
        if (pending.mode == "sign") {
            approveSignRequest(pending, via)
            return
        }
        val itemId = pending.selectedItemId ?: run {
            _state.value = _state.value.copy(toast = "请先选一条凭据")
            return
        }
        if (!repo.isUnlocked()) {
            _state.value = _state.value.copy(toast = "库已锁上，请先解锁再批准")
            return
        }
        val item = repo.items().firstOrNull { it.id == itemId } ?: run {
            _state.value = _state.value.copy(toast = "找不到这条凭据")
            return
        }
        val field = pending.selectedField
            ?: VaultField.requestedOrDefault(pending.field, item.secret, item.note)
        val value = if (field == VaultField.NOTE) item.note else item.secret
        if (value.isBlank()) {
            _state.value = _state.value.copy(toast = if (field == VaultField.NOTE) "这条没有备注" else "这条没有密码")
            return
        }
        val broker = client() ?: run {
            _state.value = _state.value.copy(toast = "没有可用网关，请先添加")
            return
        }
        holdVault()
        val gen = lockGen.get()
        bg {
            try {
                require(pending.seal_public_key.isNotBlank()) {
                    "这次请求没有传输公钥。用当前仓库重新编译的 ask 再发一次。"
                }
                val maxLease = ApprovalPolicy.effectiveMaxLeaseTtl(pending)
                val approvedLease = ApprovalPolicy.resolveApprovedLeaseTtl(pending, pending.selectedLeaseTtl)
                val prepared = if (maxLease > 0) {
                    BundleWire.prepareLeaseBundle(
                        req = pending,
                        entries = listOf(
                            BundleGrantInput(
                                env = BundleWire.safeSingleEnvName(pending.item),
                                requestedItem = pending.item,
                                requestedField = pending.field,
                                vaultItem = item,
                                releasedField = field,
                                value = value,
                            ),
                        ),
                        approvedLeaseTtl = approvedLease,
                    )
                } else {
                    null
                }
                val payloadBytes = prepared?.payloadBytes ?: value.toByteArray(Charsets.UTF_8)
                val leaseGrants = prepared?.grants.orEmpty()
                val envelope = try {
                    BoxPayload.seal(pending.seal_public_key, pending.request_id, payloadBytes)
                } finally {
                    payloadBytes.fill(0)
                }
                broker.decide(pending.request_id, "approve", envelope, leaseGrants)
                if (_state.value.rememberAlias && pending.item.isNotBlank() &&
                    pending.item.lowercase() != item.name.lowercase() &&
                    pending.item.lowercase() !in item.aliases.map { it.lowercase() }
                ) {
                    runCatching { repo.addAlias(item.id, pending.item) }
                }
                main.post {
                    rememberDecision(
                        pending,
                        "approved",
                        item.name,
                        via,
                        if (field == VaultField.NOTE) "备注" else "密码",
                        leaseTtl = approvedLease,
                    )
                    land(gen, _state.value.copy(
                        selectedPending = null,
                        pending = _state.value.pending.filterNot { it.request_id == pending.request_id },
                        items = repo.items(),
                        lastApprovedItem = item.name,
                        lastApprovedRequester = pending.requester,
                        screen = Screen.Approved,
                        timedOut = false,
                        toast = "",
                    ))
                    dropStaleNotifications()
                    if (leaseGrants.isNotEmpty()) loadLeases(silent = true)
                    releaseVault()
                }
            } catch (e: Exception) {
                main.post {
                    releaseVault()
                    land(gen, _state.value.copy(toast = e.message ?: "批准失败", message = e.message ?: "批准失败"))
                }
            }
        }
    }

    /**
     * 保留名请求：只把条目名和别名封回去，不放任何值。
     *
     * 与 CLI 的 `easyGet list --refresh` 配对，见 `cli/items.go` 与 `data/ItemList.kt`。
     */
    private fun approveBundleRequest(pending: PendingRequest, via: String) {
        if (!ApprovalPolicy.isBatchAllowed(pending)) {
            _state.value = _state.value.copy(toast = "包含落盘标记的请求不允许批量批准，请拒绝或改用单条指纹确认")
            return
        }
        if (!repo.isUnlocked()) {
            _state.value = _state.value.copy(toast = "库已锁上，请先解锁再批准")
            return
        }
        val broker = client() ?: run {
            _state.value = _state.value.copy(toast = "没有可用网关，请先添加")
            return
        }
        val vaultItems = repo.items()
        val checkedRows = pending.bundleRows.filter { it.checked }
        if (checkedRows.isEmpty()) {
            _state.value = _state.value.copy(toast = "请至少勾选一项")
            return
        }
        val grantInputs = mutableListOf<BundleGrantInput>()
        for (row in checkedRows) {
            val item = vaultItems.firstOrNull { it.id == row.selectedItemId } ?: run {
                _state.value = _state.value.copy(toast = "${row.env} 尚未选择条目")
                return
            }
            val v = if (row.selectedField == VaultField.NOTE) item.note else item.secret
            if (v.isBlank()) {
                _state.value = _state.value.copy(toast = "${row.env} 对应栏为空")
                return
            }
            grantInputs.add(
                BundleGrantInput(
                    env = row.env,
                    requestedItem = row.item,
                    requestedField = row.requestedField,
                    vaultItem = item,
                    releasedField = row.selectedField,
                    value = v,
                ),
            )
        }
        val approvedLease = ApprovalPolicy.resolveApprovedLeaseTtl(pending, pending.selectedLeaseTtl)
        holdVault()
        val gen = lockGen.get()
        bg {
            try {
                require(pending.seal_public_key.isNotBlank()) { "这次批量请求缺少传输公钥" }
                val prepared = BundleWire.prepareLeaseBundle(pending, grantInputs, approvedLease)
                val envelope = try {
                    BoxPayload.seal(pending.seal_public_key, pending.request_id, prepared.payloadBytes)
                } finally {
                    prepared.payloadBytes.fill(0)
                }
                broker.decide(pending.request_id, "approve", envelope, prepared.grants)
                val summary = prepared.items.joinToString(", ") { it.env }
                val leaseLabel = if (approvedLease > 0) " · 租约 ${BundleWire.formatLeaseDuration(approvedLease)}" else ""
                main.post {
                    rememberDecision(
                        pending,
                        "approved",
                        itemName = "批量（${prepared.items.size} 项）：$summary",
                        via = via,
                        field = "批量$leaseLabel",
                        kind = "bundle",
                        leaseTtl = approvedLease,
                    )
                    land(gen, _state.value.copy(
                        selectedPending = null,
                        pending = _state.value.pending.filterNot { it.request_id == pending.request_id },
                        items = repo.items(),
                        lastApprovedItem = "批量 ${prepared.items.size} 项",
                        lastApprovedRequester = pending.requester,
                        screen = Screen.Approved,
                        timedOut = false,
                        toast = "",
                    ))
                    dropStaleNotifications()
                    if (prepared.grants.isNotEmpty()) loadLeases(silent = true)
                    releaseVault()
                }
            } catch (e: Exception) {
                main.post {
                    releaseVault()
                    land(gen, _state.value.copy(toast = e.message ?: "批量批准失败", message = e.message ?: "批量批准失败"))
                }
            }
        }
    }

    private fun approveListRequest(pending: PendingRequest, via: String) {
        if (!repo.isUnlocked()) {
            _state.value = _state.value.copy(toast = "库已锁上，请先解锁再批准")
            return
        }
        val broker = client() ?: run {
            _state.value = _state.value.copy(toast = "没有可用网关，请先添加")
            return
        }
        val items = repo.items()
        holdVault()
        val gen = lockGen.get()
        bg {
            try {
                require(pending.seal_public_key.isNotBlank()) {
                    "这次请求没有传输公钥。用当前仓库重新编译的 easyGet 再发一次。"
                }
                val envelope = BoxPayload.seal(pending.seal_public_key, pending.request_id, ItemListWire.encode(items))
                broker.decide(pending.request_id, "approve", envelope)
                main.post {
                    rememberDecision(pending, "approved", ReservedItem.LIST, via, "名单")
                    land(gen, _state.value.copy(
                        selectedPending = null,
                        pending = _state.value.pending.filterNot { it.request_id == pending.request_id },
                        items = repo.items(),
                        lastApprovedItem = ReservedItem.LIST,
                        lastApprovedRequester = pending.requester,
                        screen = Screen.Approved,
                        timedOut = false,
                        toast = "",
                    ))
                    dropStaleNotifications()
                    releaseVault()
                }
            } catch (e: Exception) {
                main.post {
                    releaseVault()
                    land(gen, _state.value.copy(toast = e.message ?: "批准失败", message = e.message ?: "批准失败"))
                }
            }
        }
    }

    /**
     * sign 请求：选中的条目当 CA 用（它的密码/备注栏里要是一把 OpenSSH ed25519 私钥）。
     * 封回去的是证书本体——CA 私钥永远不会被放出。
     */
    private fun approveSignRequest(pending: PendingRequest, via: String) {
        val itemId = pending.selectedItemId ?: run {
            _state.value = _state.value.copy(toast = "先选一条当 CA 的条目")
            return
        }
        if (!repo.isUnlocked()) {
            _state.value = _state.value.copy(toast = "库已锁上，请先解锁再批准")
            return
        }
        val item = repo.items().firstOrNull { it.id == itemId } ?: run {
            _state.value = _state.value.copy(toast = "找不到这条凭据")
            return
        }
        val ca = OpenSshKey.parseOrNull(item.note) ?: OpenSshKey.parseOrNull(item.secret) ?: run {
            _state.value = _state.value.copy(toast = "这条不是 OpenSSH ed25519 私钥，换一条当 CA")
            return
        }
        val broker = client() ?: run {
            _state.value = _state.value.copy(toast = "没有可用网关，请先添加")
            return
        }
        holdVault()
        val gen = lockGen.get()
        bg {
            try {
                require(pending.seal_public_key.isNotBlank()) {
                    "这次请求没有传输公钥。用当前仓库重新编译的 easyGet 再发一次。"
                }
                require(pending.public_key.isNotBlank() && pending.ssh_user.isNotBlank()) {
                    "这次 sign 请求没带公钥或用户名，没法签。"
                }
                val cert = SshCert.signUser(ca, pending.public_key, pending.ssh_user, pending.request_id, pending.cert_ttl)
                val envelope = BoxPayload.seal(pending.seal_public_key, pending.request_id, cert.toByteArray(Charsets.UTF_8))
                broker.decide(pending.request_id, "approve", envelope)
                if (_state.value.rememberAlias && pending.item.isNotBlank() &&
                    pending.item.lowercase() != item.name.lowercase() &&
                    pending.item.lowercase() !in item.aliases.map { it.lowercase() }
                ) {
                    runCatching { repo.addAlias(item.id, pending.item) }
                }
                main.post {
                    rememberDecision(pending, "approved", item.name, via, "证书")
                    land(gen, _state.value.copy(
                        selectedPending = null,
                        pending = _state.value.pending.filterNot { it.request_id == pending.request_id },
                        items = repo.items(),
                        lastApprovedItem = item.name,
                        lastApprovedRequester = pending.requester,
                        screen = Screen.Approved,
                        timedOut = false,
                        toast = "",
                    ))
                    dropStaleNotifications()
                    releaseVault()
                }
            } catch (e: Exception) {
                main.post {
                    releaseVault()
                    land(gen, _state.value.copy(toast = e.message ?: "签发失败", message = e.message ?: "签发失败"))
                }
            }
        }
    }

    fun denySelected() {
        val id = _state.value.selectedPending?.request_id ?: return
        denyRequest(id)
    }

    fun denyRequest(expectedRequestId: String) {
        val pending = PendingSelection.verifyApprovalTarget(
            _state.value.pending,
            _state.value.selectedPending?.request_id,
            expectedRequestId,
        )
        if (pending == null) {
            _state.value = _state.value.copy(toast = "当前请求已变化，请重新确认")
            return
        }
        val broker = client() ?: return
        val gen = lockGen.get()
        bg {
            broker.decide(pending.request_id, "deny", null)
            main.post {
                rememberDecision(pending, "denied")
                land(gen, _state.value.copy(
                    selectedPending = null,
                    pending = _state.value.pending.filterNot { it.request_id == pending.request_id },
                    screen = Screen.Vault,
                    toast = "已拒绝",
                ))
                dropStaleNotifications()
            }
        }
    }

    // ---------- 已授权租约与落盘审计记录 ----------

    fun openLeases() {
        _state.value = _state.value.copy(screen = Screen.Leases, leasesError = "")
        loadLeases(silent = false)
    }

    fun loadLeases(silent: Boolean = false) {
        val pairing = _state.value.activePairing
        if (pairing == null || pairing.deviceToken.isBlank()) {
            _state.value = _state.value.copy(leases = emptyList(), leasesLoading = false, leasesError = if (silent) "" else "请先配对网关")
            return
        }
        val pairingId = pairing.id
        if (!silent) _state.value = _state.value.copy(leasesLoading = true, leasesError = "")
        val gen = lockGen.get()
        Thread {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).leases() }
            main.post {
                if (_state.value.activePairingId != pairingId) return@post
                result.fold(
                    onSuccess = { list ->
                        land(gen, _state.value.copy(leases = list, leasesLoading = false, leasesError = ""))
                    },
                    onFailure = { e ->
                        land(gen, _state.value.copy(
                            leasesLoading = false,
                            leasesError = if (silent) _state.value.leasesError else (e.message ?: "加载租约失败"),
                        ))
                    },
                )
            }
        }.start()
    }

    fun revokeSingleLease(id: String) = revokeLeasesWith(id = id, successText = { "已吊销该租约" })

    fun revokeDeviceLeases(deviceId: String) =
        revokeLeasesWith(deviceId = deviceId, successText = { n -> if (n > 0) "已吊销该设备 $n 条租约" else "该设备当前无活跃租约" })

    fun revokeAllLeases() =
        revokeLeasesWith(all = true, successText = { n -> "已吊销全部 $n 条租约" })

    fun revokeItemLeases(vaultItemId: String) =
        revokeLeasesWith(
            vaultItemId = vaultItemId,
            clearPrompt = true,
            successText = { n -> if (n > 0) "已吊销该条目 $n 条关联租约" else "该条目当前无活跃租约" },
        )

    fun dismissItemLeasePrompt() {
        _state.value = _state.value.copy(itemLeasePrompt = null)
    }

    private fun revokeLeasesWith(
        id: String? = null,
        deviceId: String? = null,
        vaultItemId: String? = null,
        all: Boolean = false,
        clearPrompt: Boolean = false,
        successText: (Int) -> String,
    ) {
        val pairing = _state.value.activePairing ?: return
        val pairingId = pairing.id
        val gen = lockGen.get()
        Thread {
            val result = runCatching {
                val c = BrokerClient(pairing.url, pairing.deviceToken)
                val count = c.revokeLease(id = id, deviceId = deviceId, vaultItemId = vaultItemId, all = all)
                val refreshed = runCatching { c.leases() }.getOrNull()
                count to refreshed
            }
            main.post {
                if (_state.value.activePairingId != pairingId) return@post
                result.fold(
                    onSuccess = { (count, refreshed) ->
                        land(gen, _state.value.copy(
                            leases = refreshed ?: _state.value.leases.filterNot { lease ->
                                all ||
                                    (!id.isNullOrBlank() && lease.id == id) ||
                                    (!deviceId.isNullOrBlank() && lease.deviceId == deviceId) ||
                                    (!vaultItemId.isNullOrBlank() && lease.vaultItemId == vaultItemId)
                            },
                            itemLeasePrompt = nextItemLeasePromptAfterRevoke(_state.value.itemLeasePrompt, clearPrompt, succeeded = true),
                            toast = successText(count),
                        ))
                    },
                    onFailure = { e ->
                        land(gen, _state.value.copy(
                            itemLeasePrompt = nextItemLeasePromptAfterRevoke(_state.value.itemLeasePrompt, clearPrompt, succeeded = false),
                            toast = e.message ?: "吊销租约失败",
                        ))
                    },
                )
            }
        }.start()
    }

    private fun checkItemActiveLeases(vaultItemId: String, itemName: String, actionLabel: String) {
        val pairing = _state.value.activePairing ?: return
        if (pairing.deviceToken.isBlank() || vaultItemId.isBlank()) return
        val pairingId = pairing.id
        val gen = lockGen.get()
        Thread {
            val list = runCatching { BrokerClient(pairing.url, pairing.deviceToken).leases() }.getOrNull() ?: return@Thread
            val count = list.count { it.vaultItemId == vaultItemId }
            if (count <= 0) return@Thread
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                if (_state.value.activePairingId != pairingId) return@post
                _state.value = _state.value.copy(
                    leases = list,
                    itemLeasePrompt = ItemLeasePrompt(
                        vaultItemId = vaultItemId,
                        itemName = itemName,
                        actionLabel = actionLabel,
                        activeCount = count,
                    ),
                )
            }
        }.start()
    }

    fun openDiskWrites() {
        _state.value = _state.value.copy(screen = Screen.DiskWrites, diskWritesError = "")
        loadDiskWriteEvents(silent = false)
    }

    fun loadDiskWriteEvents(silent: Boolean = false) {
        val pairing = _state.value.activePairing
        if (pairing == null || pairing.deviceToken.isBlank()) {
            _state.value = _state.value.copy(
                diskWriteEvents = emptyList(),
                diskWritesLoading = false,
                diskWritesError = if (silent) "" else "请先配对网关",
            )
            return
        }
        val pairingId = pairing.id
        val gen = lockGen.get()
        if (!silent) _state.value = _state.value.copy(diskWritesLoading = true, diskWritesError = "")
        Thread {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).diskWriteEvents() }
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                if (_state.value.activePairingId != pairingId) return@post
                result.fold(
                    onSuccess = { list ->
                        _state.value = _state.value.copy(
                            diskWriteEvents = list,
                            diskWritesLoading = false,
                            diskWritesError = "",
                        )
                    },
                    onFailure = { e ->
                        _state.value = _state.value.copy(
                            diskWritesLoading = false,
                            diskWritesError = if (silent) _state.value.diskWritesError else (e.message ?: "加载落盘记录失败"),
                        )
                    },
                )
            }
        }.start()
    }

    fun openDiskWriteDetail(eventId: String) {
        if (!BrokerClient.isValidEventId(eventId)) {
            openDiskWrites()
            return
        }
        val cached = _state.value.diskWriteEvents.firstOrNull { it.id == eventId }
        _state.value = _state.value.copy(
            screen = Screen.DiskWriteDetail,
            openDiskWriteEventId = eventId,
            openDiskWriteEvent = cached,
            diskWritesError = "",
        )
        loadDiskWriteDetail(eventId)
        loadLeases(silent = true)
    }

    private fun loadDiskWriteDetail(eventId: String) {
        if (!BrokerClient.isValidEventId(eventId)) {
            _state.value = _state.value.copy(diskWritesLoading = false, diskWritesError = "无效的落盘事件标识")
            return
        }
        val pairing = _state.value.activePairing
        if (pairing == null || pairing.deviceToken.isBlank()) {
            _state.value = _state.value.copy(diskWritesLoading = false, diskWritesError = "当前未配对网关")
            return
        }
        val pairingId = pairing.id
        val gen = lockGen.get()
        _state.value = _state.value.copy(diskWritesLoading = true, diskWritesError = "")
        Thread {
            val result = runCatching { BrokerClient(pairing.url, pairing.deviceToken).diskWriteEvent(eventId) }
            main.post {
                if (!VaultAuthFlow.shouldApplyUnlockedUiUpdate(repo.isUnlocked(), gen, lockGen.get())) return@post
                if (_state.value.activePairingId != pairingId) return@post
                result.fold(
                    onSuccess = { ev ->
                        _state.value = _state.value.copy(
                            openDiskWriteEvent = ev ?: _state.value.openDiskWriteEvent,
                            diskWritesLoading = false,
                            diskWritesError = if (ev == null && _state.value.openDiskWriteEvent == null) "该落盘记录不存在或已超过 7 天保留期" else "",
                        )
                    },
                    onFailure = { e ->
                        _state.value = _state.value.copy(
                            diskWritesLoading = false,
                            diskWritesError = e.message ?: "拉取落盘详情失败",
                        )
                    },
                )
            }
        }.start()
    }

    override fun onCleared() {
        // 库会话是进程级的，不跟着 ViewModel 走；只把指向本 VM 的回调摘掉，别人的不动。
        VaultSession.detach(onVaultLocked)
        if (repo.onSaved === onVaultSaved) repo.onSaved = null
        clearPendingPasswordOsAuth()
        // 待导入的明文密码随 ViewModel 一起丢掉。
        pendingImport = emptyList()
        super.onCleared()
    }
}
