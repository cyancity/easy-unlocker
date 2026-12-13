package io.github.cyancity.easyunlocker

import android.Manifest
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.Intent
import android.content.pm.PackageManager
import android.media.AudioManager
import android.media.ToneGenerator
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.PersistableBundle
import android.os.VibrationEffect
import android.os.Vibrator
import android.os.VibratorManager
import android.provider.Settings
import android.view.WindowManager
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricPrompt
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import io.github.cyancity.easyunlocker.data.ApprovalPolicy
import io.github.cyancity.easyunlocker.data.BitwardenAdapter
import io.github.cyancity.easyunlocker.data.BrokerClient
import io.github.cyancity.easyunlocker.data.BundleWire
import io.github.cyancity.easyunlocker.data.IcuRomanizer
import io.github.cyancity.easyunlocker.data.LegacyRecoveryAccess
import io.github.cyancity.easyunlocker.data.RecoveryStorage
import io.github.cyancity.easyunlocker.data.Totp
import io.github.cyancity.easyunlocker.data.VaultField
import io.github.cyancity.easyunlocker.ui.AppScreen
import io.github.cyancity.easyunlocker.ui.UnlockerTheme
import java.io.ByteArrayOutputStream
import java.io.File

class MainActivity : FragmentActivity() {
    private val vm: AppViewModel by viewModels()
    private var authenticating = false
    private var lockAfterAuth = false

    /** 文件选择/保存会让 Activity 走一次 onStop，期间不能锁库，否则拿回结果时库已上锁。 */
    private var picking = false
        set(value) {
            field = value
            vm.setPicking(value)
        }
    private var skipUnlockVisual by mutableStateOf(false)
    private var tone: ToneGenerator? = null
    private val main = Handler(Looper.getMainLooper())
    private val askNotify = registerForActivityResult(ActivityResultContracts.RequestPermission()) { _ -> }
    private val pickImport = registerForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        picking = false
        if (uri == null) return@registerForActivityResult
        runCatching { readImportText(uri) }
            .onSuccess { vm.beginImport(it) }
            .onFailure { vm.toast(it.message ?: "读取文件失败") }
    }
    private val pickVault = registerForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        picking = false
        if (uri == null) return@registerForActivityResult
        runCatching { readBytes(uri, MAX_VAULT_BYTES) }
            .onSuccess { vm.onVaultBackupPicked(it) }
            .onFailure { vm.toast(it.message ?: "读取文件失败") }
    }
    private val saveExport = registerForActivityResult(ActivityResultContracts.CreateDocument("application/octet-stream")) { uri ->
        picking = false
        if (uri == null) return@registerForActivityResult
        runCatching {
            contentResolver.openOutputStream(uri)?.use { it.write(vm.exportVault()) } ?: error("打不开这个位置")
        }.onFailure { vm.toast(it.message ?: "保存失败") }
    }
    private val saveRecovery = registerForActivityResult(ActivityResultContracts.CreateDocument("text/plain")) { uri ->
        picking = false
        if (uri == null) return@registerForActivityResult
        val code = vm.state.value.recoveryPreview.ifBlank { vm.state.value.legacyRecoveryCodeRevealed }
        if (code.isBlank()) {
            vm.toast("当前没有可导出的恢复码")
            return@registerForActivityResult
        }
        runCatching {
            contentResolver.openOutputStream(uri)?.use {
                it.write(RecoveryStorage.formatExportContent(code).toByteArray(Charsets.UTF_8))
            } ?: error("打不开这个位置")
            vm.toast("恢复码已导出，请妥善保管")
        }.onFailure { vm.toast(it.message ?: "导出失败") }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge(
            statusBarStyle = SystemBarStyle.auto(android.graphics.Color.TRANSPARENT, android.graphics.Color.TRANSPARENT),
            navigationBarStyle = SystemBarStyle.auto(android.graphics.Color.TRANSPARENT, android.graphics.Color.TRANSPARENT),
        )
        requestNotifyPermission()
        Notifications.ensureChannel(this)
        IcuRomanizer.warmUp()
        if (applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE == 0) {
            window.setFlags(WindowManager.LayoutParams.FLAG_SECURE, WindowManager.LayoutParams.FLAG_SECURE)
        }
        lifecycle.addObserver(object : DefaultLifecycleObserver {
            override fun onStart(owner: LifecycleOwner) {
                vm.onActivityStart()
                vm.startWatching()
                Push.fetch(this@MainActivity) { vm.registerPushToken(it) }
            }
            override fun onStop(owner: LifecycleOwner) {
                vm.stopWatching()
                if (authenticating) lockAfterAuth = true
                // 选文件期间也照常计时，只是放宽到能选完文件；转屏不算切后台。
                vm.onActivityStop(isChangingConfigurations)
            }
        })
        handleDeepLink(intent)
        vm.resumeSession()
        Push.fetch(this) { vm.registerPushToken(it) }
        setContent {
            val dark = isSystemInDarkTheme()
            val reduce = Settings.Global.getFloat(contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
            SideEffect {
                enableEdgeToEdge(
                    statusBarStyle = if (dark) {
                        SystemBarStyle.dark(android.graphics.Color.TRANSPARENT)
                    } else {
                        SystemBarStyle.light(android.graphics.Color.TRANSPARENT, android.graphics.Color.TRANSPARENT)
                    },
                    navigationBarStyle = if (dark) {
                        SystemBarStyle.dark(android.graphics.Color.TRANSPARENT)
                    } else {
                        SystemBarStyle.light(android.graphics.Color.TRANSPARENT, android.graphics.Color.TRANSPARENT)
                    },
                )
            }
            // 省电模式下玻璃全换实色（设计：降级做法）。
            val powerSave = getSystemService(android.os.PowerManager::class.java)?.isPowerSaveMode == true
            UnlockerTheme(darkTheme = dark, reduceMotion = reduce, reduceTransparency = powerSave) {
                val state by vm.state.collectAsState()
                LaunchedEffect(state.incoming) {
                    if (state.incoming) buzzIncoming()
                }
                LaunchedEffect(state.biometricSealRequestId) {
                    val reqId = state.biometricSealRequestId
                    if (reqId > 0) {
                        vm.consumeBiometricSealRequest(reqId)
                        requestBiometricSeal(auto = true)
                    }
                }
                AppScreen(
                    state = state,
                    skipUnlockVisual = skipUnlockVisual && state.fromNotification && state.canFingerprint,
                    secureScreen = applicationInfo.flags and android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE == 0,
                    onCreate = {
                        confirmBiometric(
                            title = "启用指纹封存并创建保险库",
                            subtitle = "认证只在本机完成，完成后将继续设置解锁密码",
                            prepareWrapKey = true,
                            onOk = { _ -> vm.createVault(authSucceeded = true) },
                            onError = { err ->
                                vm.toast(
                                    if (err.isBlank()) "已取消指纹确认，保险库尚未创建"
                                    else "未完成指纹确认（$err），保险库尚未创建",
                                )
                            },
                            onUnavailable = {
                                vm.createVault(
                                    authSucceeded = false,
                                    biometricUnavailableReason = "当前设备未录入指纹或未开启锁屏，暂未启用指纹封存",
                                )
                            },
                        )
                    },
                    onEnableBiometricSeal = {
                        if (vm.state.value.canFingerprint) {
                            vm.toast("指纹封存已启用")
                        } else {
                            requestBiometricSeal(auto = false)
                        }
                    },
                    onCompleteOnboardingPassword = vm::completeOnboardingWithPassword,
                    onSkipOnboardingPassword = vm::skipOnboardingPassword,
                    onCopyRecovery = { code -> copyRecoveryCode(code) },
                    onExportRecovery = {
                        picking = true
                        saveRecovery.launch("easy-unlocker-recovery.txt")
                    },
                    onOpenLegacyRecovery = {
                        val st = vm.state.value
                        val isUnlocked = st.screen != Screen.Unlock && st.screen != Screen.Setup
                        when (RecoveryStorage.evaluateLegacyAccess(isUnlocked, st.hasPassword, st.canFingerprint)) {
                            LegacyRecoveryAccess.ALLOW_DIRECT ->
                                vm.openLegacyRecoveryMigration(RecoveryStorage.AUTH_NONE)
                            LegacyRecoveryAccess.REQUIRE_VAULT_UNLOCK ->
                                vm.toast("请先用解锁密码或指纹解锁保险库，解锁后再从横幅查看或清理旧恢复码")
                            LegacyRecoveryAccess.REQUIRE_LOCAL_AUTH ->
                                confirmBiometric("验证本人以查看旧恢复码") { authVia ->
                                    vm.openLegacyRecoveryMigration(authVia)
                                }
                        }
                    },
                    onCloseLegacyRecovery = vm::closeLegacyRecoveryMigration,
                    onConfirmDeleteLegacyRecovery = vm::confirmDeleteLegacyRecoveryFiles,
                    onImportVault = {
                        picking = true
                        pickVault.launch(arrayOf("*/*"))
                    },
                    onUnlock = { code -> vm.unlock(code) },
                    onFingerprint = {
                        confirmBiometric(
                            title = "指纹解锁",
                            onLockout = vm::onFingerprintLockedOut,
                            onUnavailable = {
                                vm.toast("当前设备未录入指纹或未开启锁屏，请改用解锁密码或恢复码解锁")
                            },
                        ) { _ -> vm.unlockWithFingerprint() }
                    },
                    onUnlockPassword = { pw -> vm.unlockWithPassword(pw) },
                    onGo = vm::go,
                    onOpenItem = vm::openItem,
                    onStartEdit = vm::startEdit,
                    onSaveItem = { name, purpose, secret, note ->
                        if (vm.state.value.editingId == null) {
                            vm.saveItem(name, secret, note, purpose = purpose)
                        } else {
                            confirmBiometric(
                                title = "指纹确认覆盖条目",
                                subtitle = "改写已有条目的值每次都需指纹确认",
                                requireBiometric = true,
                                strongMissing = "覆盖已有条目必须通过指纹确认，请先在系统设置中录入指纹",
                            ) { via -> vm.saveItem(name, secret, note, via, purpose) }
                        }
                    },
                    onClearFormError = vm::clearFormError,
                    onDelete = vm::deleteItem,
                    onCopy = { field -> copySecret(state, field) },
                    onSetSortLetter = { id, letter ->
                        confirmBiometric(
                            title = "指纹确认修改条目",
                            subtitle = "改写已有条目每次都需指纹确认",
                            requireBiometric = true,
                            strongMissing = "修改已有条目必须通过指纹确认，请先在系统设置中录入指纹",
                        ) { via -> vm.setSortLetter(id, letter, via) }
                    },
                    onSavePurpose = { text ->
                        val id = vm.state.value.openItemId
                        if (id != null) {
                            confirmBiometric(
                                title = "指纹确认修改条目",
                                subtitle = "改写已有条目每次都需指纹确认",
                                requireBiometric = true,
                                strongMissing = "修改已有条目必须通过指纹确认，请先在系统设置中录入指纹",
                            ) { via -> vm.savePurpose(id, text, via) }
                        }
                    },
                    onPair = vm::pair,
                    onSwitchGateway = { id -> vm.switchPairing(id) },
                    onSwitchToPending = vm::switchPairingForPending,
                    onRenameGateway = vm::renamePairing,
                    onRenameDevice = vm::renameDevice,
                    onRemoveGateway = vm::removePairing,
                    onRefresh = { vm.go(Screen.Pending) },
                    onSyncVault = vm::syncVault,
                    onSelectItemFor = vm::selectItemForRequest,
                    onSavePendingAdd = vm::addItemForPending,
                    onToggleBundleRow = vm::toggleBundleRow,
                    onSelectBundleRowItem = vm::selectBundleRowItem,
                    onSelectBundleRowField = vm::selectBundleRowField,
                    onSaveBundleRowAdd = vm::addItemForBundleRow,
                    onSelectLease = vm::selectLeaseTtl,
                    onGenerateJoinLink = vm::generateJoinLink,
                    onDeleteJoinLink = vm::deleteJoinLink,
                    onApproveJoin = { jr -> confirmBiometric("批准新设备加入") { _ -> vm.approveJoinRequest(jr) } },
                    onDenyJoin = vm::denyJoinRequest,
                    onHoldVault = vm::holdVaultForSheet,
                    onReleaseVault = vm::releaseVaultForSheet,
                    onSelectField = vm::selectField,
                    onCreatePairCode = vm::createPairCode,
                    onClearPairCode = vm::clearPairCode,
                    onPairOffer = vm::pairOffer,
                    onRenewDevice = vm::renewDevice,
                    onRevokeDevice = { pairingId, device -> vm.revokeDevice(pairingId, device.id) },
                    onToast = vm::toast,
                    onOpenDevices = vm::openDevices,
                    onOpenLeases = vm::openLeases,
                    onRefreshLeases = { vm.loadLeases(silent = false) },
                    onRevokeSingleLease = vm::revokeSingleLease,
                    onRevokeDeviceLeases = vm::revokeDeviceLeases,
                    onRevokeAllLeases = vm::revokeAllLeases,
                    onRevokeItemLeases = vm::revokeItemLeases,
                    onDismissItemLeasePrompt = vm::dismissItemLeasePrompt,
                    onOpenDiskWrites = vm::openDiskWrites,
                    onRefreshDiskWrites = { vm.loadDiskWriteEvents(silent = false) },
                    onOpenDiskWriteDetail = vm::openDiskWriteDetail,
                    onOpenHistory = vm::openHistory,
                    onRemember = vm::setRememberAlias,
                    onApprove = { reqId ->
                        val pending = vm.state.value.pending.firstOrNull { it.request_id == reqId }
                        if (pending == null) {
                            vm.toast("待批准请求已变化，请刷新后再核对")
                        } else if (ApprovalPolicy.isDiskWrite(pending)) {
                            confirmBiometric(
                                title = "指纹确认写入磁盘",
                                subtitle = "目标：${ApprovalPolicy.diskTargetLabel(pending.target)} · 每次落盘都需指纹确认",
                                requireBiometric = true,
                            ) { authVia -> vm.approveRequest(reqId, via = authVia) }
                        } else if (ApprovalPolicy.requiresBiometricConfirmation(pending)) {
                            confirmBiometric(
                                title = "指纹确认签出租约",
                                subtitle = "${BundleWire.formatLeaseDuration(pending.selectedLeaseTtl)}内免批 · 每次签出租约都需指纹确认",
                                requireBiometric = true,
                                strongMissing = "租约批准必须通过指纹确认，请先在系统设置中录入指纹，或把时长选为「仅这次」",
                            ) { authVia -> vm.approveRequest(reqId, via = authVia) }
                        } else {
                            confirmBiometric("批准这次请求") { authVia ->
                                vm.approveRequest(reqId, via = authVia)
                            }
                        }
                    },
                    onApprovePassword = { reqId, pw -> vm.approveRequestWithPassword(reqId, pw) },
                    onDeny = { reqId -> vm.denyRequest(reqId) },
                    onRetry = vm::retryPending,
                    onExpire = vm::expireRequests,
                    onFocusQueue = vm::focusQueue,
                    onClearIncoming = vm::clearIncoming,
                    onExport = { exportBackup() },
                    onExportSave = {
                        picking = true
                        saveExport.launch("easy-unlocker-backup.eu1")
                    },
                    onImport = {
                        picking = true
                        // 很多文件提供方把 .json 报成 octet-stream，所以给宽 MIME。
                        pickImport.launch(arrayOf("application/json", "text/plain", "*/*"))
                    },
                    onConfirmVaultImport = vm::confirmVaultImport,
                    onCancelVaultImport = vm::cancelVaultImport,
                    onToggleImport = vm::toggleImport,
                    onToggleAllImport = vm::toggleAllImport,
                    onConfirmImport = vm::confirmImport,
                    onCancelImport = vm::cancelImport,
                    onHaptics = vm::setHaptics,
                    onSound = { next ->
                        vm.setSound(next)
                        if (next) chime()
                    },
                    onAutoClose = vm::setAutoCloseSeconds,
                    onAutoLock = { choice ->
                        if (choice.isLooserThan(vm.state.value.autoLock)) {
                            confirmBiometric(
                                title = "放宽自动上锁",
                                subtitle = "改成「${choice.label}」前先验一次指纹",
                                requireBiometric = true,
                                strongMissing = "放宽自动上锁要先验一次指纹，请先在系统设置里录入指纹",
                            ) { via -> vm.setAutoLock(choice, via) }
                        } else {
                            vm.setAutoLock(choice)
                        }
                    },
                    onLock = vm::lockNow,
                    onSetPassword = { pw -> vm.setPassword(pw) },
                    onClearPassword = { vm.clearPassword() },
                    onToastShown = vm::clearToast,
                    onApprovedClose = {
                        if (vm.state.value.screen == Screen.Approved) finish()
                    },
                )
                // 每批准一次震一下、响一声：队列没空时留在待批准页，不能再靠「进了已放行页」来触发。
                var buzzedFor by rememberSaveable { mutableIntStateOf(state.approvedCount) }
                LaunchedEffect(state.approvedCount) {
                    if (state.approvedCount > buzzedFor) {
                        buzzedFor = state.approvedCount
                        buzzApproved()
                        chime()
                    }
                }
                // 请求批过 / 过期 / 撤销后，仅收掉审批渠道通知，绝不误删落盘审计通知
                LaunchedEffect(state.clearNotifications) {
                    if (state.clearNotifications > 0) Notifications.clearApprovalNotifications(this@MainActivity)
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleDeepLink(intent)
    }

    override fun onDestroy() {
        tone?.release()
        tone = null
        super.onDestroy()
    }

    private fun requestNotifyPermission() {
        if (Build.VERSION.SDK_INT < 33) return
        if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) == PackageManager.PERMISSION_GRANTED) return
        askNotify.launch(Manifest.permission.POST_NOTIFICATIONS)
    }

    private fun handleDeepLink(intent: Intent?) {
        if (intent == null) return
        val kind = intent.getStringExtra(Notifications.EXTRA_KIND)
        val joinId = intent.getStringExtra("join_request_id")
        val rawEventId = intent.getStringExtra(Notifications.EXTRA_EVENT_ID).orEmpty()
        val safeEventId = rawEventId.takeIf { BrokerClient.isValidEventId(it) }.orEmpty()
        val isDiskWrite = kind == Notifications.KIND_DISK_WRITE ||
            safeEventId.isNotEmpty() ||
            intent.action == Notifications.ACTION_OPEN_DISK_WRITE
        val fromPush = intent.data?.scheme == "easyunlocker" ||
            !intent.getStringExtra("request_id").isNullOrBlank() ||
            !joinId.isNullOrBlank() ||
            kind == "join" ||
            isDiskWrite ||
            intent.action == "OPEN_PENDING"
        if (fromPush) {
            skipUnlockVisual = true
            vm.markFromNotification(
                gateway = intent.getStringExtra(Notifications.EXTRA_GATEWAY),
                kind = if (isDiskWrite) Notifications.KIND_DISK_WRITE else kind,
                joinRequestId = joinId,
                diskWriteEventId = safeEventId.ifEmpty { null },
            )
        }
    }

    private fun vibrator(): Vibrator {
        return if (Build.VERSION.SDK_INT >= 31) {
            (getSystemService(VIBRATOR_MANAGER_SERVICE) as VibratorManager).defaultVibrator
        } else {
            @Suppress("DEPRECATION")
            getSystemService(VIBRATOR_SERVICE) as Vibrator
        }
    }

    private fun buzzIncoming() {
        if (!vm.state.value.haptics) return
        vibrator().vibrate(VibrationEffect.createOneShot(40, VibrationEffect.DEFAULT_AMPLITUDE))
    }

    private fun buzzApproved() {
        if (!vm.state.value.haptics) return
        vibrator().vibrate(
            VibrationEffect.createWaveform(longArrayOf(0, 24, 70, 46), -1),
        )
    }

    private fun chime() {
        if (!vm.state.value.sound) return
        val am = getSystemService(AUDIO_SERVICE) as AudioManager
        if (am.ringerMode != AudioManager.RINGER_MODE_NORMAL) return
        runCatching {
            val tg = tone ?: ToneGenerator(AudioManager.STREAM_NOTIFICATION, 60).also { tone = it }
            tg.startTone(ToneGenerator.TONE_PROP_ACK, 180)
        }
    }

    private fun copySecret(state: io.github.cyancity.easyunlocker.UiState, field: String) {
        val item = state.items.firstOrNull { it.id == state.openItemId } ?: return
        // 验证码按点下的那一刻现算，走同一条 30 秒清空的敏感剪贴板。
        if (field == VaultField.CODE) {
            val explicitCategory = io.github.cyancity.easyunlocker.data.ItemMeta.of(item).categoryExplicit
            val code = Totp.code(item.secret, requireDigit = !explicitCategory)
            if (code == null) {
                vm.toast("这条算不出验证码")
                return
            }
            copySensitiveText("easy-unlocker-totp", code, "已复制验证码，30 秒后清空剪贴板")
            return
        }
        // 备注里的私钥走单独的本机字段，不和密码混；旧路径（按密码复制 CA）保留兜底。
        val value = when {
            field == VaultField.KEY -> item.note
            field == VaultField.NOTE -> item.note
            item.secret.isEmpty() && OpenSshKey.looksLikePrivateKey(item.note) -> item.note
            else -> item.secret
        }
        if (value.isEmpty()) {
            vm.toast(
                when (field) {
                    VaultField.NOTE -> "这条没有备注"
                    VaultField.KEY -> "这条没有私钥"
                    else -> "这条没有密码"
                },
            )
            return
        }
        copySensitiveText("easy-unlocker", value, "已复制，30 秒后清空剪贴板")
    }

    private fun copyRecoveryCode(code: String) {
        if (code.isBlank()) return
        copySensitiveText("easy-unlocker-recovery", code, "已复制恢复码，30 秒后清空剪贴板")
    }

    /** 敏感值统一走 VaultSession：30 秒后或任一路径锁库时都会清掉。 */
    private fun copySensitiveText(label: String, value: String, toastMessage: String) {
        VaultSession.copySensitive(this, label, value)
        vm.toast(toastMessage)
    }

    /** 读进内存就直接解析，不落盘、不留临时文件；带大小上限，避免整库导出把内存撑爆。 */
    private fun readImportText(uri: Uri): String =
        readBytes(uri, BitwardenAdapter.MAX_BYTES, "文件太大了，先在 Bitwarden 里导出成 JSON。")
            .toString(Charsets.UTF_8)

    private fun readBytes(uri: Uri, max: Int, tooBig: String = "文件太大了"): ByteArray {
        val stream = contentResolver.openInputStream(uri) ?: error("打不开这个文件")
        stream.use {
            val out = ByteArrayOutputStream()
            val buf = ByteArray(64 * 1024)
            var total = 0
            while (true) {
                val read = it.read(buf)
                if (read < 0) break
                total += read
                if (total > max) error(tooBig)
                out.write(buf, 0, read)
            }
            return out.toByteArray()
        }
    }

    private fun exportBackup() {
        runCatching {
            val file = File(cacheDir, "easy-unlocker-backup.eu1")
            file.writeBytes(vm.exportVault())
            val uri = FileProvider.getUriForFile(this, "$packageName.files", file)
            startActivity(Intent(Intent.ACTION_SEND).apply {
                type = "application/octet-stream"
                putExtra(Intent.EXTRA_STREAM, uri)
                addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
            })
        }
    }

    private fun requestBiometricSeal(auto: Boolean) {
        confirmBiometric(
            title = "启用指纹封存",
            subtitle = if (auto) "验证一次后，下次打开可直接指纹解锁" else "认证只在本机完成，将使用系统密钥库封存钥匙",
            prepareWrapKey = true,
            onOk = { _ -> vm.sealBiometricAfterAuth() },
            onError = { err -> vm.onBiometricSealCancelled(err) },
            onUnavailable = {
                vm.onBiometricSealUnavailable("当前设备未录入指纹或未开启锁屏，暂无法启用指纹封存")
            },
        )
    }

    private fun confirmBiometric(
        title: String,
        subtitle: String = "认证只在本机完成",
        requireBiometric: Boolean = false,
        strongMissing: String = "落盘请求必须通过指纹确认，请先在系统设置中录入指纹",
        prepareWrapKey: Boolean = false,
        onError: ((String) -> Unit)? = null,
        /** 指纹试太多次被系统锁定（ERROR_LOCKOUT / ERROR_LOCKOUT_PERMANENT）。 */
        onLockout: (() -> Unit)? = null,
        onUnavailable: (() -> Unit)? = null,
        onOk: (String) -> Unit,
    ) {
        if (authenticating) return
        val manager = BiometricManager.from(this)
        val authenticators = if (requireBiometric) {
            BiometricManager.Authenticators.BIOMETRIC_STRONG
        } else {
            RecoveryStorage.localAuthAuthenticatorsForSdk(
                sdkInt = Build.VERSION.SDK_INT,
                biometricStrong = BiometricManager.Authenticators.BIOMETRIC_STRONG,
                biometricWeak = BiometricManager.Authenticators.BIOMETRIC_WEAK,
                deviceCredential = BiometricManager.Authenticators.DEVICE_CREDENTIAL,
            )
        }
        val can = manager.canAuthenticate(authenticators)
        if (can != BiometricManager.BIOMETRIC_SUCCESS) {
            if (requireBiometric) {
                val msg = strongMissing
                vm.toast(msg)
                onError?.invoke(msg)
                return
            }
            if (onUnavailable != null) {
                onUnavailable()
                return
            }
            onOk(ApprovalPolicy.VIA_NONE)
            return
        }
        if (prepareWrapKey) {
            vm.prepareBiometricKey()
        }
        lockAfterAuth = false
        authenticating = true
        val prompt = BiometricPrompt(this, ContextCompat.getMainExecutor(this), object : BiometricPrompt.AuthenticationCallback() {
            override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                skipUnlockVisual = false
                val authVia = ApprovalPolicy.resolveBiometricAuthVia(
                    authenticationType = result.authenticationType,
                    typeBiometric = BiometricPrompt.AUTHENTICATION_RESULT_TYPE_BIOMETRIC,
                    typeDeviceCredential = BiometricPrompt.AUTHENTICATION_RESULT_TYPE_DEVICE_CREDENTIAL,
                    requireBiometric = requireBiometric,
                )
                val shouldLock = lockAfterAuth || !lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)
                if (!shouldLock) {
                    onOk(authVia)
                }
                authenticating = false
                if (shouldLock || lockAfterAuth || !lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) {
                    lockAfterAuth = false
                    vm.lock()
                }
            }
            override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                authenticating = false
                skipUnlockVisual = false
                if (errorCode == BiometricPrompt.ERROR_LOCKOUT || errorCode == BiometricPrompt.ERROR_LOCKOUT_PERMANENT) {
                    onLockout?.invoke()
                }
                onError?.invoke(errString.toString())
                if (lockAfterAuth || !lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) {
                    lockAfterAuth = false
                    vm.lock()
                }
            }
        })
        val infoBuilder = BiometricPrompt.PromptInfo.Builder()
            .setTitle(title)
            .setSubtitle(subtitle)
            .setAllowedAuthenticators(authenticators)
        if (requireBiometric) {
            infoBuilder.setNegativeButtonText("取消")
        }
        prompt.authenticate(infoBuilder.build())
    }

    companion object {
        private const val MAX_VAULT_BYTES = 64 * 1024 * 1024
    }
}
