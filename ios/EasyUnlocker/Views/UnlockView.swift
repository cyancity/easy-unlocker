import SwiftUI
import UniformTypeIdentifiers

private struct RecoveryTextDocument: FileDocument {
    static var readableContentTypes: [UTType] { [.plainText] }
    var text: String
    init(text: String) { self.text = text }
    init(configuration: ReadConfiguration) throws {
        text = String(data: configuration.file.regularFileContents ?? Data(), encoding: .utf8) ?? ""
    }
    func fileWrapper(configuration: WriteConfiguration) throws -> FileWrapper {
        .init(regularFileWithContents: Data(text.utf8))
    }
}

/// 首次使用：展示恢复码，确认后建库。恢复码是保险库唯一钥匙——丢了就打不开。
struct SetupView: View {
    @EnvironmentObject var state: AppState
    @State private var copied = false
    @State private var exporting = false
    @State private var exportDoc: RecoveryTextDocument? = nil
    @State private var savedConfirmed = false

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Text("easy-unlocker")
                    .font(.system(size: 34, weight: .bold))
                    .tracking(-0.5)
                Spacer()
            }
            .padding(.horizontal, 16)
            .padding(.top, 10)

            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    KVLabel("恢复码 · 只出现这一次") {
                        CopyButton(text: state.recoveryPreview, copied: $copied)
                    }
                    KVCard {
                        Text(state.recoveryPreview)
                            .font(.mono(14))
                            .lineSpacing(5)
                            .foregroundStyle(Tokens.fg)
                            .textSelection(.enabled)
                    }
                    Button {
                        exportDoc = RecoveryTextDocument(text: state.recoveryPreview + "\n")
                        exporting = true
                    } label: {
                        Label("导出恢复码文件", systemImage: "square.and.arrow.up")
                    }
                    .buttonStyle(TintedButtonStyle(size: 14, minHeight: 40))
                    .padding(.horizontal, 16)
                    .padding(.top, 12)
                    FootNote(text: "保险库只能用恢复码解开，创建后不再显示，也不会自动写入外部文件。请先抄下、复制或自行导出到安全位置。", alignLeft: true)
                    FootNote(text: "下一步将引导启用 \(state.biometryName) 封存并设置解锁密码，完成后日常打开与批准无需反复输入恢复码（落盘请求仍需 \(state.biometryName)）。", alignLeft: true)
                    IGroup {
                        Toggle(isOn: $savedConfirmed) {
                            Text("我已抄写或导出这份恢复码")
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(Tokens.fg)
                        }
                        .accessibilityIdentifier("setup.confirmRecovery")
                        .padding(.horizontal, 16)
                        .frame(minHeight: 48)
                    }
                    .padding(.top, 14)
                }
            }

            VStack(spacing: 10) {
                Button {
                    state.createVault()
                } label: {
                    Label("创建保险库", systemImage: "lock.shield")
                }
                .buttonStyle(PillButtonStyle(disabled: !savedConfirmed))
                .disabled(!savedConfirmed)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 14)
        }
        .background(Tokens.surface)
        .fileExporter(isPresented: $exporting, document: exportDoc, contentType: .plainText, defaultFilename: "easy-unlocker-recovery.txt") { result in
            if case .success = result {
                state.showToast("恢复码已导出，请妥善保管")
            }
        }
    }
}

/// 两阶段旧明文恢复码迁移面板：用户先查看/复制/导出，再勾选确认后清零删除旧文件。
struct LegacyRecoveryMigrationSheet: View {
    @EnvironmentObject var state: AppState
    @State private var copied = false
    @State private var exporting = false
    @State private var exportDoc: RecoveryTextDocument? = nil
    @State private var savedConfirmed = false

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if state.legacyRecoveryNoLockscreenNote {
                        Notice(
                            tone: .warn,
                            title: "无锁屏应急查看",
                            bodyText: "当前设备未设置系统锁屏，且保险库没有解锁密码或生物识别封存；为避免被锁死在库外（旧版本可直接读取此文件），已允许查看旧恢复码。请尽快抄写或导出并删除旧文件，同时建议开启设备锁屏。"
                        )
                    }
                    FootNote(text: "请先抄写、复制或导出下方恢复码到安全位置，再勾选确认并清零删除旧明文文件。如曾开启 iCloud 备份，请一并清理历史备份中的旧副本。", alignLeft: true)
                    KVLabel("旧文件中的恢复码") {
                        if !state.legacyRecoveryCodeRevealed.isEmpty {
                            CopyButton(text: state.legacyRecoveryCodeRevealed, copied: $copied)
                        }
                    }
                    KVCard {
                        Text(state.legacyRecoveryCodeRevealed.isEmpty ? "旧文件内容为空或无法读取" : state.legacyRecoveryCodeRevealed)
                            .font(.mono(14))
                            .lineSpacing(5)
                            .foregroundStyle(state.legacyRecoveryCodeRevealed.isEmpty ? Tokens.muted : Tokens.fg)
                            .textSelection(.enabled)
                    }
                    if !state.legacyRecoveryCodeRevealed.isEmpty {
                        Button {
                            exportDoc = RecoveryTextDocument(text: state.legacyRecoveryCodeRevealed + "\n")
                            exporting = true
                        } label: {
                            Label("导出恢复码文件", systemImage: "square.and.arrow.up")
                        }
                        .buttonStyle(TintedButtonStyle(size: 14, minHeight: 40))
                        .padding(.horizontal, 16)
                    }
                    if !state.legacyRecoveryFiles.isEmpty {
                        FootNote(text: "待清理文件：\n\(state.legacyRecoveryFiles.joined(separator: "\n"))", mono: true, alignLeft: true)
                    }
                    if !state.legacyRecoveryDeleteFailedPaths.isEmpty {
                        Notice(tone: .warn, title: "上次删除失败",
                               bodyText: "以下文件未能删除，请检查权限或在「文件」App 中手动删除：\n\(state.legacyRecoveryDeleteFailedPaths.joined(separator: "\n"))")
                    }
                    IGroup {
                        Toggle(isOn: $savedConfirmed) {
                            Text("我已抄写或导出这份恢复码")
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(Tokens.fg)
                        }
                        .padding(.horizontal, 16)
                        .frame(minHeight: 48)
                    }
                    VStack(spacing: 10) {
                        Button {
                            state.confirmDeleteLegacyRecoveryFiles()
                        } label: {
                            Label("清零并删除旧明文文件", systemImage: "trash")
                        }
                        .buttonStyle(PillButtonStyle(disabled: !savedConfirmed))
                        .disabled(!savedConfirmed)

                        Button("稍后处理") {
                            state.closeLegacyRecoveryMigration()
                        }
                        .buttonStyle(TintedButtonStyle(size: 14, minHeight: 42))
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 6)
                }
                .padding(.vertical, 12)
            }
            .background(Tokens.surface)
            .navigationTitle("清理旧明文恢复码")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("关闭") { state.closeLegacyRecoveryMigration() }
                }
            }
            .fileExporter(isPresented: $exporting, document: exportDoc, contentType: .plainText, defaultFilename: "easy-unlocker-recovery.txt") { result in
                if case .success = result {
                    state.showToast("恢复码已导出，请妥善保管")
                }
            }
        }
    }
}

/// 解锁：按实际可用状态动态呈现首屏主入口（生物识别 → 密码 → 恢复码）；
/// 未启用生物识别封存时不展示误导性生物识别主按钮，仅给弱提示说明登录后可自动启用。
struct UnlockView: View {
    @EnvironmentObject var state: AppState
    @State private var passwordInput = ""
    @State private var recoveryInput = ""
    @State private var expandedSecondary: SecondaryMode? = nil
    @State private var attempted = false

    enum SecondaryMode { case password, recovery }

    private var plan: UnlockScreenPlan {
        VaultAuthFlow.resolveUnlockScreen(
            canFingerprint: state.canFingerprint,
            hasPassword: state.hasPassword,
            biometryName: state.biometryName
        )
    }

    var body: some View {
        VStack(spacing: 0) {
            if !state.message.isEmpty {
                Notice(tone: .info, title: "有请求待批准", bodyText: "解锁后会直接带你过去。")
                    .padding(.horizontal, 16)
                    .padding(.top, 10)
            }

            Spacer()

            VStack(spacing: 12) {
                Image("logo-mark")
                    .resizable()
                    .scaledToFit()
                    .frame(width: 112, height: 112)

                if !plan.biometricUnavailableHint.isEmpty {
                    Text(plan.biometricUnavailableHint)
                        .font(.system(size: 13))
                        .foregroundStyle(Tokens.muted)
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 28)
                }
            }

            Spacer()

            VStack(spacing: 10) {
                if plan.showBiometricPrimary {
                    if expandedSecondary == .password {
                        passwordRow(isPrimary: false)
                    } else if expandedSecondary == .recovery {
                        recoveryRow(isPrimary: false)
                    }

                    Button {
                        attempted = true
                        state.unlockWithFingerprint()
                    } label: {
                        Label("用 \(state.biometryName) 解锁", systemImage: state.biometryIcon)
                    }
                    .buttonStyle(PillButtonStyle())
                    .containerRelativeFrame(.horizontal) { length, _ in length * 0.8 }

                    HStack(spacing: 10) {
                        if plan.showPasswordOption {
                            Button(expandedSecondary == .password ? "收起密码" : "用解锁密码") {
                                withAnimation(.easeOut(duration: 0.18)) {
                                    expandedSecondary = expandedSecondary == .password ? nil : .password
                                    passwordInput = ""
                                }
                            }
                            .buttonStyle(TintedButtonStyle(size: 13, minHeight: 38))
                            .frame(maxWidth: .infinity)
                        }
                        Button(expandedSecondary == .recovery ? "收起恢复码" : "用恢复码") {
                            withAnimation(.easeOut(duration: 0.18)) {
                                expandedSecondary = expandedSecondary == .recovery ? nil : .recovery
                                recoveryInput = ""
                            }
                        }
                        .buttonStyle(TintedButtonStyle(size: 13, minHeight: 38))
                        .frame(maxWidth: .infinity)
                    }
                    .containerRelativeFrame(.horizontal) { length, _ in length * 0.8 }
                } else if plan.passwordIsPrimary {
                    passwordRow(isPrimary: true)

                    if expandedSecondary == .recovery {
                        recoveryRow(isPrimary: false)
                    }

                    Button(expandedSecondary == .recovery ? "收起恢复码" : "用恢复码") {
                        withAnimation(.easeOut(duration: 0.18)) {
                            expandedSecondary = expandedSecondary == .recovery ? nil : .recovery
                            recoveryInput = ""
                        }
                    }
                    .buttonStyle(TintedButtonStyle(size: 13, minHeight: 38))
                    .containerRelativeFrame(.horizontal) { length, _ in length * 0.8 }
                } else {
                    recoveryRow(isPrimary: true)
                }
            }
            .padding(.bottom, 14)

            FootNote(text: "认证只在本机完成，解锁的是本机保险库。")
                .padding(.bottom, 8)
        }
        .background(Tokens.surface)
        .onAppear {
            if state.canFingerprint && !attempted {
                attempted = true
                state.unlockWithFingerprint()
            }
        }
    }

    @ViewBuilder
    private func passwordRow(isPrimary: Bool) -> some View {
        if isPrimary {
            VStack(spacing: 10) {
                SecureField("解锁密码", text: $passwordInput)
                    .accessibilityIdentifier("unlock.pw")
                    .textContentType(.password)
                    .padding(.horizontal, 14)
                    .frame(minHeight: 46)
                    .background(Tokens.bg)
                    .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                    .clipShape(RoundedRectangle(cornerRadius: 12))
                Button("密码解锁") {
                    let pw = passwordInput
                    passwordInput = ""
                    state.unlockWithPassword(pw)
                }
                .accessibilityIdentifier("unlock.pw.submit")
                .buttonStyle(PillButtonStyle(disabled: passwordInput.isEmpty))
                .disabled(passwordInput.isEmpty)
            }
            .padding(.horizontal, 16)
        } else {
            HStack(spacing: 8) {
                SecureField("解锁密码", text: $passwordInput)
                    .accessibilityIdentifier("unlock.pw")
                    .textContentType(.password)
                    .padding(.horizontal, 14)
                    .frame(minHeight: 44)
                    .background(Tokens.bg)
                    .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                    .clipShape(RoundedRectangle(cornerRadius: 12))
                Button("确认") {
                    let pw = passwordInput
                    passwordInput = ""
                    state.unlockWithPassword(pw)
                }
                .accessibilityIdentifier("unlock.pw.submit")
                .buttonStyle(QuietButtonStyle())
                .frame(width: 86)
                .background(Tokens.bg)
                .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                .clipShape(RoundedRectangle(cornerRadius: 12))
            }
            .padding(.horizontal, 16)
            .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }

    @ViewBuilder
    private func recoveryRow(isPrimary: Bool) -> some View {
        if isPrimary {
            VStack(spacing: 10) {
                TextField("xxxx-xxxx-xxxx-…", text: $recoveryInput)
                    .accessibilityIdentifier("unlock.recovery")
                    .font(.mono(15))
                    .autocorrectionDisabled()
                    .textInputAutocapitalization(.never)
                    .padding(.horizontal, 14)
                    .frame(minHeight: 46)
                    .background(Tokens.bg)
                    .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                    .clipShape(RoundedRectangle(cornerRadius: 12))
                Button("用恢复码解锁") {
                    let code = recoveryInput
                    recoveryInput = ""
                    state.unlock(recoveryCode: code)
                }
                .accessibilityIdentifier("unlock.recovery.submit")
                .buttonStyle(PillButtonStyle(disabled: recoveryInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty))
                .disabled(recoveryInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
            .padding(.horizontal, 16)
        } else {
            HStack(spacing: 8) {
                TextField("xxxx-xxxx-xxxx-…", text: $recoveryInput)
                    .accessibilityIdentifier("unlock.recovery")
                    .font(.mono(15))
                    .autocorrectionDisabled()
                    .textInputAutocapitalization(.never)
                    .padding(.horizontal, 14)
                    .frame(minHeight: 44)
                    .background(Tokens.bg)
                    .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                    .clipShape(RoundedRectangle(cornerRadius: 12))
                Button("解锁") {
                    let code = recoveryInput
                    recoveryInput = ""
                    state.unlock(recoveryCode: code)
                }
                .accessibilityIdentifier("unlock.recovery.submit")
                .buttonStyle(QuietButtonStyle())
                .frame(width: 86)
                .background(Tokens.bg)
                .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                .clipShape(RoundedRectangle(cornerRadius: 12))
            }
            .padding(.horizontal, 16)
            .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }
}
