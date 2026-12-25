package io.github.cyancity.easyunlocker.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.ScrollState
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.data.JoinRequest
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.VaultAuthFlow
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.LockedUi
import kotlinx.coroutines.delay

private sealed class Sheet {
    data object None : Sheet()
    /** 选条目面板：带着发起它的请求上下文（requestId 回写选中、rowIndex>=0 时绑定批量行）。 */
    data class Picker(val requestId: String, val prefill: String, val forCA: Boolean, val rowIndex: Int = -1) : Sheet()
    /** 批准页就地新建条目：requestId 与可选 rowIndex 绑定回写目标。 */
    data class PendingAdd(val requestId: String, val prefill: String, val forCA: Boolean, val rowIndex: Int = -1) : Sheet()
    data object AutoClose : Sheet()
    data object AutoLock : Sheet()
    data object Export : Sheet()
    data class Menu(val id: String) : Sheet()
    data class Confirm(val id: String, val name: String) : Sheet()
    data class GatewayMenu(val id: String) : Sheet()
    data class GatewayRename(val id: String, val name: String) : Sheet()
    data class GatewayConfirm(val id: String, val name: String) : Sheet()
    data class DeviceRename(val pairingId: String, val device: PairedDevice) : Sheet()
}

@Composable
fun AppScreen(
    state: UiState,
    skipUnlockVisual: Boolean,
    onCreate: () -> Unit,
    onEnableBiometricSeal: () -> Unit,
    onCompleteOnboardingPassword: (String, String) -> Unit,
    onSkipOnboardingPassword: () -> Unit,
    onCopyRecovery: (String) -> Unit,
    onExportRecovery: () -> Unit,
    onOpenLegacyRecovery: () -> Unit,
    onCloseLegacyRecovery: () -> Unit,
    onConfirmDeleteLegacyRecovery: () -> Unit,
    onImportVault: () -> Unit,
    onUnlock: (String) -> Unit,
    onFingerprint: () -> Unit,
    onGo: (Screen) -> Unit,
    onOpenItem: (String) -> Unit,
    onStartEdit: (String?) -> Unit,
    onSaveItem: (String, String, String) -> Unit,
    onClearFormError: () -> Unit,
    onDelete: (String) -> Unit,
    onCopy: (String) -> Unit,
    onPair: (String, String, String) -> Unit,
    onSwitchGateway: (String) -> Unit,
    onSwitchToPending: (String) -> Unit,
    onRenameGateway: (String, String) -> Unit,
    onRemoveGateway: (String) -> Unit,
    onRefresh: () -> Unit,
    onSyncVault: () -> Unit,
    onSelectItemFor: (String, String) -> Unit,
    onSavePendingAdd: (String, String, String, String) -> Boolean,
    onToggleBundleRow: (String, Int) -> Unit,
    onSelectBundleRowItem: (String, Int, String) -> Unit,
    onSelectBundleRowField: (String, Int, String) -> Unit,
    onSaveBundleRowAdd: (String, Int, String, String, String) -> Boolean,
    onSelectLease: (String, Int) -> Unit,
    onGenerateJoinLink: (Boolean) -> Unit,
    onDeleteJoinLink: () -> Unit,
    onApproveJoin: (JoinRequest) -> Unit,
    onDenyJoin: (JoinRequest) -> Unit,
    onHoldVault: () -> Unit,
    onReleaseVault: () -> Unit,
    onSelectField: (String) -> Unit,
    onCreatePairCode: (String) -> Unit,
    onClearPairCode: () -> Unit,
    onPairOffer: (String) -> Unit,
    onRenewDevice: () -> Unit,
    onRenameDevice: (String, String, String) -> Unit,
    onRevokeDevice: (String, PairedDevice) -> Unit,
    onToast: (String) -> Unit,
    onOpenDevices: () -> Unit,
    onOpenLeases: () -> Unit,
    onRefreshLeases: () -> Unit,
    onRevokeSingleLease: (String) -> Unit,
    onRevokeDeviceLeases: (String) -> Unit,
    onRevokeAllLeases: () -> Unit,
    onRevokeItemLeases: (String) -> Unit,
    onDismissItemLeasePrompt: () -> Unit,
    onOpenDiskWrites: () -> Unit,
    onRefreshDiskWrites: () -> Unit,
    onOpenDiskWriteDetail: (String) -> Unit,
    onOpenHistory: (String) -> Unit,
    onRemember: (Boolean) -> Unit,
    onApprove: (String) -> Unit,
    onApprovePassword: (String, String) -> Unit,
    onDeny: (String) -> Unit,
    onRetry: () -> Unit,
    onExpire: (String) -> Unit,
    onClearIncoming: () -> Unit,
    onExport: () -> Unit,
    onExportSave: () -> Unit,
    onImport: () -> Unit,
    onConfirmVaultImport: (String) -> Unit,
    onCancelVaultImport: () -> Unit,
    onConfirmVaultOverwrite: () -> Unit,
    onCancelVaultOverwrite: () -> Unit,
    onRequestVaultOverwrite: () -> Unit,
    onToggleImport: (Int) -> Unit,
    onToggleAllImport: (List<Int>) -> Unit,
    onConfirmImport: () -> Unit,
    onCancelImport: () -> Unit,
    onHaptics: (Boolean) -> Unit,
    onSound: (Boolean) -> Unit,
    onAutoClose: (Int) -> Unit,
    onAutoLock: (AutoLockTimeout) -> Unit,
    onConfirmAutoLockPassword: (String) -> Unit,
    onCancelAutoLockPassword: () -> Unit,
    onAutoLockPasswordTyped: () -> Unit,
    onLock: () -> Unit,
    onUnlockPassword: (String) -> Unit,
    onOpenPasswordSheet: () -> Unit,
    onClosePasswordSheet: () -> Unit,
    onClearPasswordSheetError: () -> Unit,
    onChangePasswordWithOld: (String, String, String) -> Unit,
    onClearPasswordWithOld: (String) -> Unit,
    onChangePasswordWithBiometric: (String, String) -> Unit,
    onClearPasswordWithBiometric: () -> Unit,
    onSetFirstPasswordWithDeviceCredential: (String, String) -> Unit,
    onChangePasswordWithRecovery: (String, String, String) -> Unit,
    onLegacyRecoveryOldPassword: (String) -> Unit,
    onLegacyRecoveryBiometric: () -> Unit,
    onLegacyRecoveryAuthTyping: () -> Unit,
    onCloseLegacyRecoveryAuth: () -> Unit,
    onToastShown: () -> Unit,
    onApprovedClose: () -> Unit,
) {
    var sheet by remember { mutableStateOf<Sheet>(Sheet.None) }
    // 锁库（手动 / 到点 / 远端）后弹层不能浮在锁屏上：清密码、导出、改设置、半填的新条目全都收掉。
    val sheetsAllowed = LockedUi.allowsSheets(state.screen)
    LaunchedEffect(sheetsAllowed) {
        if (!sheetsAllowed) sheet = Sheet.None
    }
    // 条目列表的滚动位置提到这里：进详情/编辑会让 VaultPane 离开组合，放在它内部每次都会归零。
    val vaultScroll = rememberSaveable(saver = ScrollState.Saver) { ScrollState(0) }
    val tabbed = state.screen == Screen.Vault || state.screen == Screen.Pending || state.screen == Screen.Settings
    val openItem = state.items.firstOrNull { it.id == state.openItemId }
    val editItem = state.items.firstOrNull { it.id == state.editingId }

    BackHandler(enabled = state.screen == Screen.Item || state.screen == Screen.Edit || state.screen == Screen.Pair || state.screen == Screen.Pairings || state.screen == Screen.Approved || state.screen == Screen.History || state.screen == Screen.HistoryDetail || state.screen == Screen.Import || state.screen == Screen.Devices || state.screen == Screen.Scan || state.screen == Screen.Leases || state.screen == Screen.DiskWrites || state.screen == Screen.DiskWriteDetail || sheet != Sheet.None || state.legacyRecoveryAuthPromptOpen || state.legacyRecoverySheetOpen || state.vaultOverwritePrompt || state.itemLeasePrompt != null || state.autoLockPasswordTarget != null || state.passwordSheetOpen) {
        when {
            state.vaultOverwritePrompt -> onCancelVaultOverwrite()
            state.itemLeasePrompt != null -> onDismissItemLeasePrompt()
            state.legacyRecoveryAuthPromptOpen -> onCloseLegacyRecoveryAuth()
            state.legacyRecoverySheetOpen -> onCloseLegacyRecovery()
            state.autoLockPasswordTarget != null -> onCancelAutoLockPassword()
            state.passwordSheetOpen -> onClosePasswordSheet()
            sheet != Sheet.None -> sheet = Sheet.None
            state.screen == Screen.Import -> onCancelImport()
            state.screen == Screen.Devices || state.screen == Screen.Leases || state.screen == Screen.DiskWrites -> onGo(Screen.Settings)
            state.screen == Screen.DiskWriteDetail -> onGo(Screen.DiskWrites)
            state.screen == Screen.Scan -> onGo(Screen.Devices)
            state.screen == Screen.Item || state.screen == Screen.Approved -> onGo(Screen.Vault)
            state.screen == Screen.Edit -> onGo(if (state.editingId != null) Screen.Item else Screen.Vault)
            state.screen == Screen.Pair -> onGo(Screen.Pairings)
            state.screen == Screen.HistoryDetail -> onGo(Screen.History)
            state.screen == Screen.Pairings || state.screen == Screen.History -> onGo(Screen.Settings)
            else -> {}
        }
    }

    LaunchedEffect(state.toast) {
        if (state.toast.isNotBlank()) {
            delay(1800)
            onToastShown()
        }
    }
    // 新建条目弹层或旧恢复码迁移弹层开着时持住库锁：切去密码管理器复制/保存回来表单还在。
    val holdVaultSheetOpen = sheet is Sheet.PendingAdd || state.legacyRecoverySheetOpen
    DisposableEffect(holdVaultSheetOpen) {
        if (holdVaultSheetOpen) onHoldVault()
        onDispose { if (holdVaultSheetOpen) onReleaseVault() }
    }
    LaunchedEffect(state.screen, state.autoCloseSeconds) {
        if (state.screen == Screen.Approved && state.autoCloseSeconds > 0) {
            delay(state.autoCloseSeconds * 1000L)
            onApprovedClose()
        }
    }

    Box(Modifier.fillMaxSize().background(Tokens.bg).statusBarsPadding().navigationBarsPadding().imePadding()) {
        Column(
            Modifier
                .fillMaxSize()
                .padding(bottom = if (tabbed) Dimens.navClearance else 0.dp),
        ) {
            if ((state.legacyRecoveryFiles.isNotEmpty() || state.legacyRecoveryDeleteFailedPaths.isNotEmpty()) && state.screen != Screen.Setup) {
                LegacyRecoveryNoticeBanner(
                    paths = state.legacyRecoveryFiles,
                    failedPaths = state.legacyRecoveryDeleteFailedPaths,
                    checking = state.legacyRecoveryChecking,
                    onManage = onOpenLegacyRecovery,
                )
            }
            val isUnlockedScreen = state.screen != Screen.Setup && state.screen != Screen.Unlock
            if (VaultAuthFlow.shouldShowBiometricSealBanner(
                    isUnlocked = isUnlockedScreen,
                    isOnboarding = state.screen == Screen.SetupSecurity,
                    canFingerprint = state.canFingerprint,
                ) && (state.screen == Screen.Vault || state.screen == Screen.Settings)
            ) {
                BiometricSealBanner(
                    error = state.biometricSealError,
                    onEnable = onEnableBiometricSeal,
                )
            }
            when (state.screen) {
                Screen.Setup -> SetupPane(
                    code = state.recoveryPreview,
                    onCopyRecovery = onCopyRecovery,
                    onExportRecovery = onExportRecovery,
                    onCreate = onCreate,
                    onImport = onImportVault,
                )
                Screen.SetupSecurity -> SetupSecurityPane(
                    state = state,
                    onEnableBiometric = onEnableBiometricSeal,
                    onCompletePassword = onCompleteOnboardingPassword,
                    onSkipPassword = onSkipOnboardingPassword,
                    onClearError = onClearFormError,
                )
                Screen.Unlock -> UnlockPane(state, skipUnlockVisual, onFingerprint, onUnlock, onUnlockPassword)
                Screen.Vault -> VaultPane(
                    state, vaultScroll, onOpenItem, onSyncVault, onLock,
                    onOverwriteVault = onRequestVaultOverwrite,
                ) { onStartEdit(null) }
                Screen.Item -> {
                    if (openItem != null) {
                        ItemPane(
                            item = openItem,
                            autoLock = state.autoLock,
                            onBack = { onGo(Screen.Vault) },
                            onMenu = { sheet = Sheet.Menu(openItem.id) },
                            onCopy = onCopy,
                        )
                    } else {
                        VaultPane(
                            state, vaultScroll, onOpenItem, onSyncVault, onLock,
                            onOverwriteVault = onRequestVaultOverwrite,
                        ) { onStartEdit(null) }
                    }
                }
                Screen.Edit -> EditPane(
                    isNew = state.editingId == null,
                    initialName = editItem?.name.orEmpty(),
                    initialSecret = editItem?.secret.orEmpty(),
                    initialNote = editItem?.note.orEmpty(),
                    error = state.formError,
                    onChange = onClearFormError,
                    onCancel = { onGo(if (state.editingId != null) Screen.Item else Screen.Vault) },
                    onSave = onSaveItem,
                )
                Screen.Pending -> PendingPane(
                    state = state,
                    onPick = { req -> sheet = Sheet.Picker(req.request_id, req.item, req.mode == "sign") },
                    onAddNew = { req ->
                        onClearFormError()
                        sheet = Sheet.PendingAdd(req.request_id, req.item, req.mode == "sign")
                    },
                    onToggleBundleRow = onToggleBundleRow,
                    onPickBundleRow = { req, idx, row -> sheet = Sheet.Picker(req.request_id, row.item, false, idx) },
                    onAddBundleRowNew = { req, idx, row ->
                        onClearFormError()
                        sheet = Sheet.PendingAdd(req.request_id, row.item, false, idx)
                    },
                    onSelectBundleRowField = onSelectBundleRowField,
                    onSelectLease = onSelectLease,
                    onApproveJoin = onApproveJoin,
                    onDenyJoin = onDenyJoin,
                    onSelectField = onSelectField,
                    onRemember = onRemember,
                    onApprove = onApprove,
                    onApprovePassword = onApprovePassword,
                    onDeny = onDeny,
                    onRetry = onRetry,
                    onExpire = onExpire,
                    onArrived = onClearIncoming,
                    onOpenGateway = onSwitchToPending,
                )
                Screen.Approved -> ApprovedPane(state.lastApprovedItem, state.lastApprovedRequester) { onGo(Screen.Vault) }
                Screen.Scan -> ScanPane(
                    onBack = { onGo(Screen.Devices) },
                    onCode = onPairOffer,
                )
                Screen.Devices -> DevicesPane(
                    state = state,
                    onBack = { onGo(Screen.Settings) },
                    onAdd = onCreatePairCode,
                    onScan = { onGo(Screen.Scan) },
                    onRenew = onRenewDevice,
                    onRename = { pairingId, device -> sheet = Sheet.DeviceRename(pairingId, device) },
                    onRevoke = onRevokeDevice,
                    onDismissCode = onClearPairCode,
                    onGenerateJoinLink = onGenerateJoinLink,
                    onDeleteJoinLink = onDeleteJoinLink,
                    onOpenLeases = onOpenLeases,
                    onToast = onToast,
                )
                Screen.Leases -> LeasesPane(
                    state = state,
                    onBack = { onGo(Screen.Settings) },
                    onRefresh = onRefreshLeases,
                    onRevokeSingle = onRevokeSingleLease,
                    onRevokeDevice = onRevokeDeviceLeases,
                    onRevokeAll = onRevokeAllLeases,
                )
                Screen.DiskWrites -> DiskWritesPane(
                    state = state,
                    onBack = { onGo(Screen.Settings) },
                    onRefresh = onRefreshDiskWrites,
                    onOpenEvent = onOpenDiskWriteDetail,
                )
                Screen.DiskWriteDetail -> DiskWriteDetailPane(
                    state = state,
                    onBack = onOpenDiskWrites,
                    onRevokeDeviceLeases = onRevokeDeviceLeases,
                    onRevokeItemLeases = onRevokeItemLeases,
                    onOpenLeases = onOpenLeases,
                    onOpenList = onOpenDiskWrites,
                )
                Screen.Settings -> SettingsPane(
                    state = state,
                    onGateways = { onGo(Screen.Pairings) },
                    onDevices = onOpenDevices,
                    onLeases = onOpenLeases,
                    onDiskWrites = onOpenDiskWrites,
                    onHistory = { onGo(Screen.History) },
                    onExport = { sheet = Sheet.Export },
                    onImport = onImport,
                    onImportVault = onImportVault,
                    onHaptics = onHaptics,
                    onSound = onSound,
                    onAutoClose = { sheet = Sheet.AutoClose },
                    onAutoLock = { sheet = Sheet.AutoLock },
                    onEnableBiometricSeal = onEnableBiometricSeal,
                    onPassword = onOpenPasswordSheet,
                )
                Screen.Import -> ImportPane(
                    state = state,
                    onToggle = onToggleImport,
                    onToggleAll = onToggleAllImport,
                    onConfirm = onConfirmImport,
                    onCancel = onCancelImport,
                )
                Screen.Pair -> PairPane({ onGo(Screen.Pairings) }, onPair, state.formError)
                Screen.Pairings -> PairingsPane(
                    state = state,
                    onAdd = { onGo(Screen.Pair) },
                    onSwitch = onSwitchGateway,
                    onOpenPending = onSwitchToPending,
                    onMenu = { id -> sheet = Sheet.GatewayMenu(id) },
                    onBack = { onGo(Screen.Settings) },
                )
                Screen.History -> HistoryPane(state.history, onOpen = onOpenHistory) { onGo(Screen.Settings) }
                Screen.HistoryDetail -> {
                    val entry = state.history.firstOrNull { it.requestId == state.openHistoryId }
                    if (entry != null) {
                        HistoryDetailPane(entry) { onGo(Screen.History) }
                    } else {
                        HistoryPane(state.history, onOpen = onOpenHistory) { onGo(Screen.Settings) }
                    }
                }
            }
        }
        if (tabbed) {
            Box(
                Modifier
                    .align(Alignment.BottomCenter)
                    .padding(bottom = 18.dp),
            ) {
                PillNav(
                    active = when (state.screen) {
                        Screen.Pending -> Screen.Pending
                        Screen.Settings -> Screen.Settings
                        else -> Screen.Vault
                    },
                    pendingCount = state.pendingBadge,
                    onTab = { tab ->
                        if (tab == Screen.Pending) onRefresh() else onGo(tab)
                    },
                )
            }
        }
        if (state.toast.isNotBlank()) {
            Box(
                Modifier
                    .align(Alignment.BottomCenter)
                    .padding(bottom = if (tabbed) 96.dp else 32.dp),
            ) {
                ToastChip(state.toast)
            }
        }
        if (sheet != Sheet.None && sheetsAllowed) {
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = { sheet = Sheet.None }) {
                    when (val s = sheet) {
                        is Sheet.Picker -> PickerSheet(
                            items = state.items,
                            forCA = s.forCA,
                            onAddNew = {
                                onClearFormError()
                                sheet = Sheet.PendingAdd(s.requestId, s.prefill, s.forCA, s.rowIndex)
                            },
                        ) { id ->
                            if (s.rowIndex >= 0) onSelectBundleRowItem(s.requestId, s.rowIndex, id) else onSelectItemFor(s.requestId, id)
                            sheet = Sheet.None
                        }
                        is Sheet.PendingAdd -> AddItemSheet(
                            requestId = s.requestId,
                            prefill = s.prefill,
                            forCA = s.forCA,
                            error = state.formError,
                            onChange = onClearFormError,
                            onCancel = { sheet = Sheet.None },
                            onSave = { reqId, name, secret, note ->
                                if (s.rowIndex >= 0) onSaveBundleRowAdd(reqId, s.rowIndex, name, secret, note)
                                else onSavePendingAdd(reqId, name, secret, note)
                            },
                        )
                        is Sheet.Menu -> ItemMenuSheet(
                            onEdit = {
                                sheet = Sheet.None
                                onStartEdit(s.id)
                            },
                            onDelete = {
                                val item = state.items.firstOrNull { it.id == s.id }
                                sheet = if (item != null) Sheet.Confirm(item.id, item.name) else Sheet.None
                            },
                        )
                        Sheet.AutoClose -> AutoCloseSheet(state.autoCloseSeconds) { sec ->
                            onAutoClose(sec)
                            sheet = Sheet.None
                        }
                        Sheet.AutoLock -> AutoLockSheet(state.autoLock) { choice ->
                            onAutoLock(choice)
                            sheet = Sheet.None
                        }
                        Sheet.Export -> ExportSheet(
                            onSave = {
                                sheet = Sheet.None
                                onExportSave()
                            },
                            onShare = {
                                sheet = Sheet.None
                                onExport()
                            },
                            onCancel = { sheet = Sheet.None },
                        )
                        is Sheet.Confirm -> ConfirmDeleteSheet(
                            name = s.name,
                            onConfirm = {
                                onDelete(s.id)
                                sheet = Sheet.None
                            },
                            onCancel = { sheet = Sheet.None },
                        )
                        is Sheet.GatewayMenu -> GatewayMenuSheet(
                            onRename = {
                                val pairing = state.pairings.firstOrNull { it.id == s.id }
                                sheet = if (pairing != null) Sheet.GatewayRename(pairing.id, pairing.name) else Sheet.None
                            },
                            onDelete = {
                                val pairing = state.pairings.firstOrNull { it.id == s.id }
                                sheet = if (pairing != null) Sheet.GatewayConfirm(pairing.id, pairing.name) else Sheet.None
                            },
                        )
                        is Sheet.GatewayRename -> RenameGatewaySheet(
                            current = s.name,
                            onConfirm = { name ->
                                onRenameGateway(s.id, name)
                                sheet = Sheet.None
                            },
                            onCancel = { sheet = Sheet.None },
                        )
                        is Sheet.DeviceRename -> RenameDeviceSheet(
                            current = s.device.name,
                            onConfirm = { name ->
                                onRenameDevice(s.pairingId, s.device.id, name)
                                sheet = Sheet.None
                            },
                            onCancel = { sheet = Sheet.None },
                        )
                        is Sheet.GatewayConfirm -> ConfirmRemoveGatewaySheet(
                            name = s.name,
                            onConfirm = {
                                onRemoveGateway(s.id)
                                sheet = Sheet.None
                            },
                            onCancel = { sheet = Sheet.None },
                        )
                        Sheet.None -> {}
                    }
                }
            }
        }
        if (state.legacyRecoverySheetOpen) {
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = onCloseLegacyRecovery) {
                    LegacyRecoveryMigrationSheet(
                        code = state.legacyRecoveryCodeRevealed,
                        paths = state.legacyRecoveryFiles,
                        failedPaths = state.legacyRecoveryDeleteFailedPaths,
                        foreignPaths = state.legacyRecoveryForeignPaths,
                        noLockscreenNote = state.legacyRecoveryNoLockscreenNote,
                        onCopy = onCopyRecovery,
                        onExport = onExportRecovery,
                        onDelete = onConfirmDeleteLegacyRecovery,
                        onClose = onCloseLegacyRecovery,
                    )
                }
            }
        }
        if (state.vaultImportPrompt) {
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = onCancelVaultImport) {
                    ImportVaultSheet(
                        overwriting = state.screen != Screen.Setup,
                        onConfirm = onConfirmVaultImport,
                        onCancel = onCancelVaultImport,
                    )
                }
            }
        }
        if (state.vaultOverwritePrompt) {
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = onCancelVaultOverwrite) {
                    OverwriteVaultSheet(
                        onConfirm = onConfirmVaultOverwrite,
                        onCancel = onCancelVaultOverwrite,
                    )
                }
            }
        }
        if (sheetsAllowed && state.legacyRecoveryAuthPromptOpen) {
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = onCloseLegacyRecoveryAuth) {
                    LegacyRecoveryAuthSheet(
                        canBiometric = state.legacyRecoveryCanBiometric,
                        error = state.legacyRecoveryAuthError,
                        busy = state.legacyRecoveryAuthBusy,
                        onTyping = onLegacyRecoveryAuthTyping,
                        onSubmitOldPassword = onLegacyRecoveryOldPassword,
                        onBiometric = onLegacyRecoveryBiometric,
                        onCancel = onCloseLegacyRecoveryAuth,
                    )
                }
            }
        }
        if (sheetsAllowed && state.passwordSheetOpen) {
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = onClosePasswordSheet) {
                    PasswordSheet(
                        hasPassword = state.hasPassword,
                        canBiometric = state.passwordSheetCanBiometric,
                        canDeviceCredential = state.passwordSheetCanDeviceCredential,
                        error = state.passwordSheetError,
                        busy = state.passwordSheetBusy,
                        onTyping = onClearPasswordSheetError,
                        onChangeWithOldPassword = onChangePasswordWithOld,
                        onClearWithOldPassword = onClearPasswordWithOld,
                        onChangeWithBiometric = onChangePasswordWithBiometric,
                        onClearWithBiometric = onClearPasswordWithBiometric,
                        onSetFirstWithDeviceCredential = onSetFirstPasswordWithDeviceCredential,
                        onChangeWithRecoveryCode = onChangePasswordWithRecovery,
                        onCancel = onClosePasswordSheet,
                    )
                }
            }
        }
        if (sheetsAllowed) {
            state.autoLockPasswordTarget?.let { target ->
                Box(Modifier.fillMaxSize()) {
                    SheetScrim(onDismiss = onCancelAutoLockPassword) {
                        AutoLockPasswordSheet(
                            targetLabel = target.label,
                            error = state.autoLockPasswordError,
                            onTyping = onAutoLockPasswordTyped,
                            onConfirm = onConfirmAutoLockPassword,
                            onCancel = onCancelAutoLockPassword,
                        )
                    }
                }
            }
        }
        state.itemLeasePrompt?.let { prompt ->
            Box(Modifier.fillMaxSize()) {
                SheetScrim(onDismiss = onDismissItemLeasePrompt) {
                    RevokeItemLeasesSheet(
                        prompt = prompt,
                        onRevoke = { onRevokeItemLeases(prompt.vaultItemId) },
                        onDismiss = onDismissItemLeasePrompt,
                    )
                }
            }
        }
    }
}
