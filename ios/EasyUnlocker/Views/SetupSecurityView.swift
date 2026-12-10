import SwiftUI

/// 建库/恢复码解锁后的安全配置闭环页：展示生物识别封存状态（失败/取消时明确提示并提供一键启用），
/// 并默认引导设置解锁密码（允许显式跳过并提示可在设置补设）。
struct SetupSecurityView: View {
    @EnvironmentObject var state: AppState
    @State private var pw1 = ""
    @State private var pw2 = ""
    @State private var formError = ""

    private var step1Label: String {
        switch state.onboardingSource {
        case .create: return "1 恢复码 ✓"
        case .recoveryUnlock: return "1 恢复码解锁 ✓"
        }
    }

    private var inlineError: String {
        if !formError.isEmpty { return formError }
        if !pw2.isEmpty && pw1 != pw2 { return "两次输入的密码不一致" }
        if !pw1.isEmpty && pw1.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return "解锁密码不能全是空格"
        }
        if !pw1.isEmpty && pw1.count < VaultAuthFlow.minPasswordLength {
            return "解锁密码至少 \(VaultAuthFlow.minPasswordLength) 位"
        }
        return ""
    }

    private var canSubmit: Bool {
        VaultAuthFlow.validatePassword(pw1, confirm: pw2) == nil
    }

    var body: some View {
        VStack(spacing: 0) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 8) {
                        Chip(text: step1Label, tone: .ok)
                        Chip(
                            text: state.canFingerprint ? "2 \(state.biometryName) ✓" : "2 \(state.biometryName)",
                            tone: state.canFingerprint ? .ok : .warn
                        )
                        Chip(text: "3 设置密码", tone: .info)
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 16)

                    Text("完成解锁配置")
                        .font(.system(size: 30, weight: .bold))
                        .foregroundStyle(Tokens.fg)
                        .padding(.horizontal, 16)
                        .padding(.top, 14)

                    Text("配好 \(state.biometryName) 封存与解锁密码后，日常打开和批准请求都无需再输恢复码。")
                        .font(.system(size: 13))
                        .foregroundStyle(Tokens.muted)
                        .lineSpacing(2)
                        .padding(.horizontal, 16)
                        .padding(.top, 6)

                    if state.canFingerprint {
                        Notice(
                            tone: .info,
                            title: "\(state.biometryName) 封存已启用",
                            bodyText: "保险库密钥已封存至系统 Keychain，下次打开可直接用 \(state.biometryName) 解锁。"
                        )
                    } else {
                        VStack(alignment: .leading, spacing: 8) {
                            Notice(
                                tone: .warn,
                                title: "尚未启用 \(state.biometryName) 封存",
                                bodyText: state.biometricSealError.isEmpty
                                    ? "完成一次 \(state.biometryName) 验证即可封存密钥，之后日常打开无需重复输恢复码。"
                                    : state.biometricSealError
                            )
                            Button {
                                state.enableBiometricSeal(auto: false)
                            } label: {
                                Label("立即启用 \(state.biometryName) 封存", systemImage: state.biometryIcon)
                            }
                            .buttonStyle(TintedButtonStyle(size: 14, minHeight: 40))
                            .padding(.horizontal, 16)
                        }
                    }

                    KVLabel("设置解锁密码 · 至少 \(VaultAuthFlow.minPasswordLength) 位")
                    IGroup {
                        SecureField("解锁密码（至少 \(VaultAuthFlow.minPasswordLength) 位）", text: $pw1)
                            .accessibilityIdentifier("onboarding.pw1")
                            .textContentType(.newPassword)
                            .padding(.horizontal, 16)
                            .frame(minHeight: 48)
                            .onChange(of: pw1) { _, _ in formError = "" }
                        RowSeparator()
                        SecureField("再输入一次解锁密码", text: $pw2)
                            .accessibilityIdentifier("onboarding.pw2")
                            .textContentType(.newPassword)
                            .padding(.horizontal, 16)
                            .frame(minHeight: 48)
                            .onChange(of: pw2) { _, _ in formError = "" }
                    }

                    if !inlineError.isEmpty {
                        Text(inlineError)
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(Tokens.danger)
                            .padding(.horizontal, 20)
                            .padding(.top, 8)
                    }

                    FootNote(
                        text: "解锁密码仅在本机通过 Argon2id + AES-GCM 封存钥匙，不上传明文；也可在 \(state.biometryName) 不可用时解锁与批准不落盘请求。",
                        alignLeft: true
                    )
                }
                .padding(.bottom, 16)
            }

            VStack(spacing: 8) {
                Button("保存密码并进入保险库") {
                    let p1 = pw1
                    let p2 = pw2
                    if let err = state.completeOnboardingWithPassword(p1, confirm: p2) {
                        formError = err
                        return
                    }
                    pw1 = ""
                    pw2 = ""
                    formError = ""
                    dismissKeyboard()
                }
                .accessibilityIdentifier("onboarding.savePassword")
                .buttonStyle(PillButtonStyle(disabled: !canSubmit))
                .disabled(!canSubmit)

                Button("稍后设置密码") {
                    pw1 = ""
                    pw2 = ""
                    formError = ""
                    dismissKeyboard()
                    state.skipOnboardingPassword()
                }
                .accessibilityIdentifier("onboarding.skipPassword")
                .buttonStyle(QuietButtonStyle())

                Text("跳过后仍可随时在「设置 → 解锁密码」中补设。")
                    .font(.system(size: 11))
                    .foregroundStyle(Tokens.muted)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
        }
        .background(Tokens.surface)
    }
}

/// 解锁后若未完成生物识别封存，置顶给出明确提示与一键启用入口，绝不静默假装已启用。
struct BiometricSealBanner: View {
    @EnvironmentObject var state: AppState

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Notice(
                tone: .warn,
                title: "尚未启用 \(state.biometryName) 封存",
                bodyText: state.biometricSealError.isEmpty
                    ? "当前尚未封存生物识别密钥，下次打开将无法直接刷 \(state.biometryName)。"
                    : state.biometricSealError
            )
            Button {
                state.enableBiometricSeal(auto: false)
            } label: {
                Label("立即启用 \(state.biometryName) 封存", systemImage: state.biometryIcon)
            }
            .buttonStyle(TintedButtonStyle(size: 13, minHeight: 36))
            .padding(.horizontal, 16)
        }
        .padding(.bottom, 6)
        .background(Tokens.surface)
    }
}
