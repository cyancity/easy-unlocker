package io.github.cyancity.easyunlocker.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.data.JoinRequest
import io.github.cyancity.easyunlocker.data.PairedDevice
import io.github.cyancity.easyunlocker.data.VaultAuthFlow
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.AutoLockTimeout
import io.github.cyancity.easyunlocker.data.IcuRomanizer
import io.github.cyancity.easyunlocker.data.SortLetters
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.LockedUi
import kotlinx.coroutines.delay

private sealed class Sheet {
    data object None : Sheet()
    /** 选条目面板：带着发起它的请求上下文（requestId 回写选中、rowIndex>=0 时绑定批量行）。 */
    data class Picker(val requestId: String, val prefill: String, val forCA: Boolean, val rowIndex: Int = -1) : Sheet()
    /** 批准页就地新建条目：requestId 与可选 rowIndex 绑定回写目标。 */
    data class PendingAdd(val requestId: String, val prefill: String, val forCA: Boolean, val rowIndex: Int = -1) : Sheet()
    data object AutoClose : Sheet()
    data object Password : Sheet()
    data object Export : Sheet()
    data class Menu(val id: String) : Sheet()
    data class Confirm(val id: String, val name: String) : Sheet()
    data class Sort(val id: String) : Sheet()
    data class GatewayMenu(val id: String) : Sheet()
    data class GatewayRename(val id: String, val name: String) : Sheet()
    data class GatewayConfirm(val id: String, val name: String) : Sheet()
    data class DeviceRename(val pairingId: String, val device: PairedDevice) : Sheet()
}

@Composable
fun AppScreen(
    state: UiState,
    skipUnlockVisual: Boolean,
    /** 正式包设了 FLAG_SECURE；调试包没设，详情页就不说「已屏蔽截屏」。 */
    secureScreen: Boolean,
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
    /** 名称、用途、密码、备注。 */
    onSaveItem: (String, String, String, String) -> Unit,
    onSetSortLetter: (String, Char?) -> Unit,
    onClearFormError: () -> Unit,
    onDelete: (String) -> Unit,
    onCopy: (String) -> Unit,
    onSavePurpose: (String) -> Unit,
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
    onExpire: (List<String>) -> Unit,
    onFocusQueue: (String) -> Unit,
    onClearIncoming: () -> Unit,
    onExport: () -> Unit,
    onExportSave: () -> Unit,
    onImport: () -> Unit,
    onConfirmVaultImport: (String) -> Unit,
    onCancelVaultImport: () -> Unit,
    onToggleImport: (Int) -> Unit,
    onToggleAllImport: (List<Int>) -> Unit,
    onConfirmImport: () -> Unit,
    onCancelImport: () -> Unit,
    onHaptics: (Boolean) -> Unit,
    onSound: (Boolean) -> Unit,
    onAutoClose: (Int) -> Unit,
    onAutoLock: (AutoLockTimeout) -> Unit,
    onLock: () -> Unit,
    onUnlockPassword: (String) -> Unit,
    onSetPassword: (String) -> Unit,
    onClearPassword: () -> Unit,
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
    val vaultList = rememberSaveable(saver = LazyListState.Saver) { LazyListState() }
    val tabbed = state.screen == Screen.Vault || state.screen == Screen.Pending || state.screen == Screen.Settings
    val openItem = state.items.firstOrNull { it.id == state.openItemId }
    val editItem = state.items.firstOrNull { it.id == state.editingId }
    // 已换成 v2 的页面自己处理状态栏和手势条（玻璃顶栏铺到状态栏后面），不走下面那个留边的 Column。
    val vaultShown = state.screen == Screen.Vault
    val fullBleed = vaultShown || state.screen == Screen.Item || state.screen == Screen.Edit ||
        state.screen == Screen.Pending || state.screen == Screen.Approved || state.screen == Screen.Settings ||
        state.screen == Screen.Leases || state.screen == Screen.DiskWrites || state.screen == Screen.DiskWriteDetail ||
        state.screen == Screen.Devices || state.screen == Screen.Pair || state.screen == Screen.Pairings ||
        state.screen == Screen.Scan || state.screen == Screen.Import || state.screen == Screen.History || state.screen == Screen.HistoryDetail
    val showBiometricBanner = VaultAuthFlow.shouldShowBiometricSealBanner(
        isUnlocked = state.screen != Screen.Setup && state.screen != Screen.Unlock,
        isOnboarding = state.screen == Screen.SetupSecurity,
        canFingerprint = state.canFingerprint,
    ) && (state.screen == Screen.Vault || state.screen == Screen.Settings)

    BackHandler(enabled = state.screen == Screen.Item || state.screen == Screen.Edit || state.screen == Screen.Pair || state.screen == Screen.Pairings || state.screen == Screen.Approved || state.screen == Screen.History || state.screen == Screen.HistoryDetail || state.screen == Screen.Import || state.screen == Screen.Devices || state.screen == Screen.Scan || state.screen == Screen.Leases || state.screen == Screen.DiskWrites || state.screen == Screen.DiskWriteDetail || sheet != Sheet.None || state.legacyRecoverySheetOpen || state.itemLeasePrompt != null) {
        when {
            state.itemLeasePrompt != null -> onDismissItemLeasePrompt()
            state.legacyRecoverySheetOpen -> onCloseLegacyRecovery()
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

    Box(Modifier.fillMaxSize()) {
        AmbientBackdrop()
        if (vaultShown) {
            VaultPane(
                state = state,
                listState = vaultList,
                onOpen = onOpenItem,
                onSync = onSyncVault,
                onLock = onLock,
                onAdd = { onStartEdit(null) },
                showBiometricBanner = showBiometricBanner,
                onEnableBiometricSeal = onEnableBiometricSeal,
                onOpenLegacyRecovery = onOpenLegacyRecovery,
            )
        }
        if (state.screen == Screen.Item) {
            ItemScreen(
                state = state,
                item = openItem,
                secureScreen = secureScreen,
                onBack = { onGo(Screen.Vault) },
                onMenu = { openItem?.let { sheet = Sheet.Menu(it.id) } },
                onCopy = onCopy,
                onGoPending = { onGo(Screen.Pending) },
                onGoLeases = onOpenLeases,
                purposeSlot = { meta -> PurposeSection(meta, onSavePurpose) },
            )
        }
        if (state.screen == Screen.Pending) {
            PendingScreen(
                state = state,
                onFocus = onFocusQueue,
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
                onRefresh = onRefresh,
                onExpire = onExpire,
                onArrived = onClearIncoming,
                onOpenGateway = onSwitchToPending,
            )
        }
        if (state.screen == Screen.Settings) {
            SettingsScreen(
                state = state,
                showBiometricBanner = showBiometricBanner,
                onEnableBiometricSeal = onEnableBiometricSeal,
                onOpenLegacyRecovery = onOpenLegacyRecovery,
                onAddGateway = { onGo(Screen.Pair) },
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
                onAutoLock = onAutoLock,
                onPassword = { sheet = Sheet.Password },
            )
        }
        if (state.screen == Screen.Scan) {
            ScanPane(
                onBack = { onGo(Screen.Devices) },
                onCode = onPairOffer,
            )
        }
        if (state.screen == Screen.Import) {
            ImportPane(
                state = state,
                onToggle = onToggleImport,
                onToggleAll = onToggleAllImport,
                onConfirm = onConfirmImport,
                onCancel = onCancelImport,
            )
        }
        if (state.screen == Screen.History) {
            HistoryPane(state.history, onOpen = onOpenHistory) { onGo(Screen.Settings) }
        }
        if (state.screen == Screen.HistoryDetail) {
            val entry = state.history.firstOrNull { it.requestId == state.openHistoryId }
            if (entry != null) {
                HistoryDetailPane(entry) { onGo(Screen.History) }
            } else {
                HistoryPane(state.history, onOpen = onOpenHistory) { onGo(Screen.Settings) }
            }
        }
        if (state.screen == Screen.Devices) {
            DevicesPane(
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
        }
        if (state.screen == Screen.Pair) {
            PairPane({ onGo(Screen.Pairings) }, onPair, state.formError, busy = state.loading)
        }
        if (state.screen == Screen.Pairings) {
            PairingsPane(
                state = state,
                onAdd = { onGo(Screen.Pair) },
                onSwitch = onSwitchGateway,
                onOpenPending = onSwitchToPending,
                onMenu = { id -> sheet = Sheet.GatewayMenu(id) },
                onBack = { onGo(Screen.Settings) },
            )
        }
        if (state.screen == Screen.Leases) {
            LeasesPane(
                state = state,
                onBack = { onGo(Screen.Settings) },
                onRefresh = onRefreshLeases,
                onRevokeSingle = onRevokeSingleLease,
                onRevokeDevice = onRevokeDeviceLeases,
                onRevokeAll = onRevokeAllLeases,
            )
        }
        if (state.screen == Screen.DiskWrites) {
            DiskWritesPane(
                state = state,
                onBack = { onGo(Screen.Settings) },
                onRefresh = onRefreshDiskWrites,
                onOpenEvent = onOpenDiskWriteDetail,
            )
        }
        if (state.screen == Screen.DiskWriteDetail) {
            DiskWriteDetailPane(
                state = state,
                onBack = onOpenDiskWrites,
                onRevokeDeviceLeases = onRevokeDeviceLeases,
                onRevokeItemLeases = onRevokeItemLeases,
                onOpenLeases = onOpenLeases,
                onOpenList = onOpenDiskWrites,
            )
        }
        if (state.screen == Screen.Approved) {
            ApprovedScreen(state.lastApprovedItem, state.lastApprovedRequester, state.autoCloseSeconds) { onGo(Screen.Vault) }
        }
        if (state.screen == Screen.Edit) {
            EditPane(
                isNew = state.editingId == null,
                initialName = editItem?.name.orEmpty(),
                initialPurpose = editItem?.let { ItemMeta.of(it).purpose }.orEmpty(),
                initialSecret = editItem?.secret.orEmpty(),
                initialNote = editItem?.note.orEmpty(),
                error = state.formError,
                onChange = onClearFormError,
                onCancel = { onGo(if (state.editingId != null) Screen.Item else Screen.Vault) },
                onSave = onSaveItem,
            )
        }
        if (!fullBleed) Column(
            Modifier
                .fillMaxSize()
                .statusBarsPadding()
                .navigationBarsPadding()
                .imePadding()
                .padding(bottom = if (tabbed) Dimens.navClearance else 0.dp),
        ) {
            if ((state.legacyRecoveryFiles.isNotEmpty() || state.legacyRecoveryDeleteFailedPaths.isNotEmpty()) && state.screen != Screen.Setup) {
                LegacyRecoveryNoticeBanner(
                    paths = state.legacyRecoveryFiles,
                    failedPaths = state.legacyRecoveryDeleteFailedPaths,
                    onManage = onOpenLegacyRecovery,
                )
            }
            if (showBiometricBanner) {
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
                Screen.Vault -> {}
                Screen.Item -> {}
                Screen.Edit -> {}
                Screen.Pending -> {}
                Screen.Approved -> {}
                Screen.Scan -> {}
                Screen.Devices -> {}
                Screen.Leases -> {}
                Screen.DiskWrites -> {}
                Screen.DiskWriteDetail -> {}
                Screen.Settings -> {}
                Screen.Import -> {}
                Screen.Pair -> {}
                Screen.Pairings -> {}
                Screen.History -> {}
                Screen.HistoryDetail -> {}
            }
        }
        if (tabbed) {
            EuPillTabBar(
                selected = when (state.screen) {
                    Screen.Pending -> EuTab.Pending
                    Screen.Settings -> EuTab.Settings
                    else -> EuTab.Vault
                },
                pendingCount = state.pendingBadge,
                onTab = { tab -> if (tab == EuTab.Pending) onRefresh() else onGo(tab.screen) },
                modifier = Modifier.align(Alignment.BottomCenter),
            )
        }
        if (state.toast.isNotBlank()) {
            EuToast(
                state.toast,
                Modifier
                    .align(Alignment.BottomCenter)
                    .navigationBarsPadding()
                    .padding(bottom = if (tabbed) EuDimens.tabBar + EuDimens.tabBarBottom + 12.dp else 24.dp),
            )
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
                        is Sheet.Menu -> {
                            val item = state.items.firstOrNull { it.id == s.id }
                            val meta = item?.let { ItemMeta.of(it) }
                            val current = if (item != null && meta != null) {
                                SortLetters.letterFor(ItemMeta.displayName(item), meta.sortLetter, IcuRomanizer)
                            } else {
                                SortLetters.OTHER
                            }
                            ItemMenuSheet(
                                sortSub = if (meta != null) sortLetterSub(meta, current) else "",
                                onEdit = {
                                    sheet = Sheet.None
                                    onStartEdit(s.id)
                                },
                                onSort = { sheet = if (item != null) Sheet.Sort(item.id) else Sheet.None },
                                onDelete = {
                                    sheet = if (item != null) Sheet.Confirm(item.id, ItemMeta.displayName(item)) else Sheet.None
                                },
                            )
                        }
                        is Sheet.Sort -> {
                            val item = state.items.firstOrNull { it.id == s.id }
                            if (item != null) {
                                SortLetterSheet(
                                    manual = ItemMeta.of(item).sortLetter,
                                    auto = SortLetters.autoLetter(ItemMeta.displayName(item), IcuRomanizer),
                                    onPick = { letter ->
                                        sheet = Sheet.None
                                        onSetSortLetter(item.id, letter)
                                    },
                                )
                            }
                        }
                        Sheet.AutoClose -> AutoCloseSheet(state.autoCloseSeconds) { sec ->
                            onAutoClose(sec)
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
                        Sheet.Password -> PasswordSheet(
                            hasPassword = state.hasPassword,
                            onSet = {
                                onSetPassword(it)
                                sheet = Sheet.None
                            },
                            onClear = {
                                onClearPassword()
                                sheet = Sheet.None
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
