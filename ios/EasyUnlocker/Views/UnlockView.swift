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
                    FootNote(text: "批准请求时用 \(state.biometryName) 确认本人；也可以在「设置 → 解锁密码」设一个密码兜底（落盘请求仍需 \(state.biometryName)）。", alignLeft: true)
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

/// 解锁：中间是 app 无背景 logo；底部主按钮走生物识别（自动弹出），
/// 「解锁密码 / 恢复码」降级入口同一行，点谁才展开谁的输入框。
struct UnlockView: View {
    @EnvironmentObject var state: AppState
    @State private var input = ""
    @State private var mode: Mode? = nil
    @State private var attempted = false

    enum Mode { case password, recovery }

    var body: some View {
        VStack(spacing: 0) {
            if !state.message.isEmpty {
                Notice(tone: .info, title: "有请求待批准", bodyText: "解锁后会直接带你过去。")
                    .padding(.horizontal, 16)
                    .padding(.top, 10)
            }

            Spacer()

            Image("logo-mark")
                .resizable()
                .scaledToFit()
                .frame(width: 128, height: 128)

            Spacer()

            VStack(spacing: 10) {
                // 降级输入框：点了「用解锁密码/恢复码」才出现
                if mode == .password {
                    HStack(spacing: 8) {
                        SecureField("解锁密码", text: $input)
                            .accessibilityIdentifier("unlock.pw")
                            .textContentType(.password)
                            .padding(.horizontal, 14)
                            .frame(minHeight: 44)
                            .background(Tokens.bg)
                            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                            .clipShape(RoundedRectangle(cornerRadius: 12))
                        Button("确认") { state.unlockWithPassword(input); input = "" }
                            .buttonStyle(QuietButtonStyle())
                            .frame(width: 86)
                            .background(Tokens.bg)
                            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                            .clipShape(RoundedRectangle(cornerRadius: 12))
                    }
                    .padding(.horizontal, 16)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                } else if mode == .recovery {
                    HStack(spacing: 8) {
                        TextField("xxxx-xxxx-xxxx-…", text: $input)
                            .accessibilityIdentifier("unlock.recovery")
                            .font(.mono(15))
                            .autocorrectionDisabled()
                            .textInputAutocapitalization(.never)
                            .padding(.horizontal, 14)
                            .frame(minHeight: 44)
                            .background(Tokens.bg)
                            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                            .clipShape(RoundedRectangle(cornerRadius: 12))
                        Button("解锁") { state.unlock(recoveryCode: input); input = "" }
                            .buttonStyle(QuietButtonStyle())
                            .frame(width: 86)
                            .background(Tokens.bg)
                            .overlay(RoundedRectangle(cornerRadius: 12).stroke(Tokens.border))
                            .clipShape(RoundedRectangle(cornerRadius: 12))
                    }
                    .padding(.horizontal, 16)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }

                // 主解锁按钮：生物识别优先，80% 宽居中
                if state.canFingerprint {
                    Button {
                        attempted = true
                        state.unlockWithFingerprint()
                    } label: {
                        Label("用 \(state.biometryName) 解锁", systemImage: state.biometryIcon)
                    }
                    .buttonStyle(PillButtonStyle())
                    .containerRelativeFrame(.horizontal) { length, _ in length * 0.8 }
                }

                // 降级入口同一行：与主按钮同宽（80%），小字矮钮
                HStack(spacing: 10) {
                    if state.hasPassword {
                        Button(mode == .password ? "收起密码" : "用解锁密码") {
                            withAnimation(.easeOut(duration: 0.18)) {
                                mode = mode == .password ? nil : .password
                                input = ""
                            }
                        }
                        .buttonStyle(TintedButtonStyle(size: 13, minHeight: 38))
                        .frame(maxWidth: .infinity)
                    }
                    Button(mode == .recovery ? "收起恢复码" : "用恢复码") {
                        withAnimation(.easeOut(duration: 0.18)) {
                            mode = mode == .recovery ? nil : .recovery
                            input = ""
                        }
                    }
                    .buttonStyle(TintedButtonStyle(size: 13, minHeight: 38))
                    .frame(maxWidth: .infinity)
                }
                .containerRelativeFrame(.horizontal) { length, _ in length * 0.8 }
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
}
