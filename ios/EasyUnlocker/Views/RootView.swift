import SwiftUI

/// 根路由：建库 → 解锁 → 主界面（三个 tab）。覆盖 toast 与切后台遮罩。
struct RootView: View {
    @EnvironmentObject var state: AppState
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        ZStack {
            VStack(spacing: 0) {
                if state.vaultExists && (!state.legacyRecoveryFiles.isEmpty || !state.legacyRecoveryDeleteFailedPaths.isEmpty) {
                    let failed = !state.legacyRecoveryDeleteFailedPaths.isEmpty
                    let shownPaths = failed ? state.legacyRecoveryDeleteFailedPaths : state.legacyRecoveryFiles
                    VStack(alignment: .leading, spacing: 8) {
                        Notice(
                            tone: .warn,
                            title: failed ? "旧明文恢复码删除失败，请手动删除" : "检测到旧版明文恢复码文件",
                            bodyText: failed
                                ? "以下明文文件未能自动删除，请手动删除：\n\(shownPaths.joined(separator: "\n"))"
                                : "已停用自动读取旧明文文件，且不会在未确认前自动删除。请先查看、复制或导出备份后再手动删除（如曾开启 iCloud 备份请一并清理）：\n\(shownPaths.joined(separator: "\n"))"
                        )
                        Button(failed ? "查看并重试删除" : "查看 / 导出并清理") {
                            state.openLegacyRecoveryMigration()
                        }
                        .buttonStyle(TintedButtonStyle(size: 13, minHeight: 36))
                        .padding(.horizontal, 16)
                    }
                    .padding(.top, 8)
                    .padding(.bottom, 6)
                    .background(Tokens.surface)
                }
                if VaultAuthFlow.shouldShowBiometricSealBanner(
                    isUnlocked: state.vaultExists && state.unlocked,
                    isOnboarding: state.needsSecurityOnboarding,
                    canFingerprint: state.canFingerprint,
                    uiTesting: AppState.uiTesting
                ) {
                    BiometricSealBanner()
                }
                if !state.vaultExists {
                    SetupView()
                } else if !state.unlocked {
                    UnlockView()
                } else if state.needsSecurityOnboarding {
                    SetupSecurityView()
                } else {
                    MainTabView()
                }
            }
            .sheet(isPresented: $state.legacyRecoverySheetPresented, onDismiss: {
                state.closeLegacyRecoveryMigration()
            }) {
                LegacyRecoveryMigrationSheet()
                    .onAppear { state.holdVaultForSheet() }
                    .onDisappear { state.releaseVaultForSheet() }
            }

            // toast（.toast：深色胶囊，底部浮层）
            if !state.toast.isEmpty {
                VStack {
                    Spacer()
                    Text(state.toast)
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(.white)
                        .padding(.horizontal, 18)
                        .padding(.vertical, 10)
                        .background(Tokens.fg)
                        .clipShape(Capsule())
                        .shadow(color: .black.opacity(0.12), radius: 16, y: 6)
                        .padding(.bottom, 96)
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                }
                .animation(.easeOut(duration: 0.22), value: state.toast)
            }
        }
        // 切后台/切多任务：盖住内容（对应安卓 FLAG_SECURE + 自动上锁）。
        .overlay {
            if scenePhase != .active {
                Tokens.surface.ignoresSafeArea()
            }
        }
    }
}
