import SwiftUI

/// 根路由：建库 → 解锁 → 主界面（三个 tab）。覆盖 toast 与切后台遮罩。
struct RootView: View {
    @EnvironmentObject var state: AppState
    @Environment(\.scenePhase) private var scenePhase

    var body: some View {
        ZStack {
            VStack(spacing: 0) {
                if state.legacyRecoveryNoticePending && state.vaultExists {
                    VStack(alignment: .leading, spacing: 8) {
                        Notice(tone: .warn, title: "已删除旧版明文恢复码文件",
                               bodyText: "应用已自动删除之前存放在外部 Documents 或本地的明文恢复码文件，请确认你自己已另外抄写或留存恢复码。")
                        Button("我已确认留存") { state.dismissLegacyRecoveryNotice() }
                            .buttonStyle(TintedButtonStyle(size: 13, minHeight: 36))
                            .padding(.horizontal, 16)
                    }
                    .padding(.top, 8)
                    .padding(.bottom, 6)
                    .background(Tokens.surface)
                }
                if !state.vaultExists {
                    SetupView()
                } else if !state.unlocked {
                    UnlockView()
                } else {
                    MainTabView()
                }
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
