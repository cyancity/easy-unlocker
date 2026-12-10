import XCTest
@testable import EasyUnlocker

final class EasyUnlockerTests: XCTestCase {

    func testWritesToDiskIsFailClosedForMalformedAndNonEphemeralDeliveries() {
        let json = """
        [
          {"request_id":"r-missing","item":"K1","mode":"write","target":"/srv/.env"},
          {"request_id":"r-null","item":"K2","mode":"write","delivery":null,"target":"/srv/.env"},
          {"request_id":"r-num","item":"K3","mode":"write","delivery":123,"target":"/srv/.env"},
          {"request_id":"r-bool","item":"K4","mode":"write","delivery":true,"target":"/srv/.env"},
          {"request_id":"r-obj","item":"K5","mode":"write","delivery":{"kind":"ephemeral"},"target":"/srv/.env"},
          {"request_id":"r-arr","item":"K6","mode":"write","delivery":["ephemeral"],"target":"/srv/.env"},
          {"request_id":"r-unknown","item":"K7","mode":"write","delivery":"env_file","target":"/srv/.env#KEY"},
          {"request_id":"r-file","item":"K8","mode":"write","delivery":"file","target":"/srv/.env"},
          {"request_id":"r-eph","item":"K9","mode":"write","delivery":"ephemeral"},
          {"request_id":"r-sign","item":"ca","mode":"sign","delivery":""},
          {"request_id":"r-list","item":"#items","mode":"write","delivery":""}
        ]
        """
        let parsed = Dictionary(
            uniqueKeysWithValues: BrokerClient.parsePendingData(Data(json.utf8)).map { ($0.requestId, $0) }
        )

        for id in ["r-missing", "r-null", "r-num", "r-bool", "r-obj", "r-arr", "r-unknown", "r-file"] {
            let req = try! XCTUnwrap(parsed[id], "missing \(id)")
            XCTAssertTrue(req.writesToDisk, "expected \(id) to be disk-write")
        }
        XCTAssertFalse(try! XCTUnwrap(parsed["r-eph"]).writesToDisk)
        XCTAssertFalse(try! XCTUnwrap(parsed["r-sign"]).writesToDisk)
        XCTAssertFalse(try! XCTUnwrap(parsed["r-list"]).writesToDisk)
    }

    func testApprovalPolicyRejectsNonBiometricAndBundleAndCardSwitch() {
        var diskReq = PendingRequest()
        diskReq.requestId = "req-disk"
        diskReq.item = "WEBHOOK_SECRET"
        diskReq.mode = "write"
        diskReq.delivery = Delivery.file.rawValue
        diskReq.target = "/srv/.env"

        var ephReq = PendingRequest()
        ephReq.requestId = "req-eph"
        ephReq.item = "API_KEY"
        ephReq.mode = "write"
        ephReq.delivery = Delivery.ephemeral.rawValue

        var bundleReq = PendingRequest()
        bundleReq.requestId = "req-bundle"
        bundleReq.item = ReservedItem.bundle
        bundleReq.mode = "write"
        bundleReq.delivery = Delivery.ephemeral.rawValue

        // Disk-write must only accept verified hardware biometry keys.
        XCTAssertNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "faceid"))
        XCTAssertNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "touchid"))
        XCTAssertNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "opticid"))
        XCTAssertNotNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: ""))
        XCTAssertNotNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "none"))
        XCTAssertNotNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "password"))
        XCTAssertNotNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "biometric"))
        XCTAssertNotNil(ApprovalPolicy.checkApprovalAllowed(diskReq, via: "device_credential"))

        // Bundle is always blocked on iOS.
        XCTAssertNotNil(ApprovalPolicy.checkApprovalAllowed(bundleReq, via: "faceid"))

        // Non-disk ephemeral allows password or empty via.
        XCTAssertNil(ApprovalPolicy.checkApprovalAllowed(ephReq, via: "password"))
        XCTAssertNil(ApprovalPolicy.checkApprovalAllowed(ephReq, via: ""))

        // Target binding prevents TOCTOU card switch.
        XCTAssertEqual(
            ApprovalPolicy.resolveDisplayedPending([ephReq, diskReq], selectedId: "req-disk")?.requestId,
            "req-disk"
        )
        XCTAssertNil(
            ApprovalPolicy.verifyApprovalTarget(
                currentPending: [diskReq],
                currentSelectedId: "req-disk",
                expectedRequestId: "req-eph"
            )
        )
        XCTAssertNil(
            ApprovalPolicy.verifyApprovalTarget(
                currentPending: [ephReq],
                currentSelectedId: "req-disk",
                expectedRequestId: "req-disk"
            )
        )
        XCTAssertEqual(
            ApprovalPolicy.verifyApprovalTarget(
                currentPending: [ephReq, diskReq],
                currentSelectedId: "req-disk",
                expectedRequestId: "req-disk"
            )?.requestId,
            "req-disk"
        )
    }

    @MainActor
    func testAppStateRejectsDiskWriteApprovalWithoutBiometryOrWithSwitchedCard() {
        let state = AppState()
        var diskReq = PendingRequest()
        diskReq.requestId = "req-disk-1"
        diskReq.item = "WEBHOOK_SECRET"
        diskReq.mode = "write"
        diskReq.delivery = Delivery.file.rawValue
        diskReq.target = "/srv/.env"

        state.pending = [diskReq]
        state.selectedPending = diskReq

        // Switched card / wrong request_id must be rejected.
        state.approveRequest(expectedRequestId: "req-other", via: "faceid")
        XCTAssertTrue(state.toast.contains("已变化"))
        XCTAssertNil(state.result)

        // Forged "biometric" or empty via or password must be rejected for disk-write.
        for badVia in ["", "password", "biometric", "device_credential"] {
            state.toast = ""
            state.approveRequest(expectedRequestId: "req-disk-1", via: badVia)
            XCTAssertTrue(state.toast.contains("落盘请求"), "expected rejection for via=\(badVia), got: \(state.toast)")
            XCTAssertNil(state.result)
        }
    }

    func testVaultRepositoryTwoPhaseLegacyMigrationAndBackupExclusion() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        let baseDir = root.appendingPathComponent("app-support", isDirectory: true)
        let docsDir = root.appendingPathComponent("docs", isDirectory: true)
        try FileManager.default.createDirectory(at: docsDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }

        let repo = VaultRepository(baseDir: baseDir, publicDocsDir: docsDir)
        let rv = try baseDir.resourceValues(forKeys: [.isExcludedFromBackupKey])
        XCTAssertEqual(rv.isExcludedFromBackup, true)

        let code = VaultCrypto.newRecoveryCode()
        try repo.create(recoveryCode: code)
        XCTAssertTrue(repo.exists())
        XCTAssertFalse(repo.inspectLegacyRecoveryFiles().hasLegacyFiles)

        // Simulate legacy plaintext files from an older version.
        let extFile = docsDir.appendingPathComponent("easy-unlocker-recovery.txt")
        let intFile = baseDir.appendingPathComponent("recovery.txt")
        try (code + "\n").write(to: extFile, atomically: true, encoding: .utf8)
        try code.write(to: intFile, atomically: true, encoding: .utf8)

        // Phase 1: inspect must NOT delete legacy files.
        let status = repo.inspectLegacyRecoveryFiles()
        XCTAssertEqual(status.paths.count, 2)
        XCTAssertTrue(FileManager.default.fileExists(atPath: extFile.path))
        XCTAssertTrue(FileManager.default.fileExists(atPath: intFile.path))
        XCTAssertEqual(repo.readLegacyRecoveryCode(), code)

        // Phase 2: explicit delete wipes and removes both files while preserving vault.eu1.
        let result = repo.deleteLegacyRecoveryFiles()
        XCTAssertTrue(result.removedAny)
        XCTAssertTrue(result.failedPaths.isEmpty)
        XCTAssertFalse(FileManager.default.fileExists(atPath: extFile.path))
        XCTAssertFalse(FileManager.default.fileExists(atPath: intFile.path))
        XCTAssertFalse(repo.inspectLegacyRecoveryFiles().hasLegacyFiles)
        XCTAssertTrue(repo.exists())
    }

    @MainActor
    func testLegacyRecoveryGateRejectsLockedWithPasswordOrBiometryAndAllowsRecoveryOnly() {
        // Locked with password or biometry: must forbid viewing in locked state.
        XCTAssertEqual(
            LegacyRecoveryGate.evaluateAccess(isUnlocked: false, hasPassword: true, canFingerprint: false),
            .requireVaultUnlock
        )
        XCTAssertEqual(
            LegacyRecoveryGate.evaluateAccess(isUnlocked: false, hasPassword: false, canFingerprint: true),
            .requireVaultUnlock
        )
        if case .reject = LegacyRecoveryGate.resolveDecision(
            isUnlocked: false,
            hasPassword: true,
            canFingerprint: false,
            authVia: LegacyRecoveryGate.authLocal
        ) {} else {
            XCTFail("expected reject when locked with password")
        }
        if case .reject = LegacyRecoveryGate.resolveDecision(
            isUnlocked: false,
            hasPassword: true,
            canFingerprint: false,
            authVia: LegacyRecoveryGate.authNone
        ) {} else {
            XCTFail("expected reject when locked with password and empty authVia")
        }
        if case .reject = LegacyRecoveryGate.resolveDecision(
            isUnlocked: false,
            hasPassword: false,
            canFingerprint: true,
            authVia: LegacyRecoveryGate.authLocal
        ) {} else {
            XCTFail("expected reject when locked with biometry")
        }

        // Locked with recovery code as the sole unlock path: allow local auth or no-lockscreen fallback with note.
        XCTAssertEqual(
            LegacyRecoveryGate.evaluateAccess(isUnlocked: false, hasPassword: false, canFingerprint: false),
            .requireLocalAuth
        )
        XCTAssertEqual(
            LegacyRecoveryGate.resolveDecision(
                isUnlocked: false,
                hasPassword: false,
                canFingerprint: false,
                authVia: LegacyRecoveryGate.authLocal
            ),
            .allow(noLockscreenNote: false)
        )
        XCTAssertEqual(
            LegacyRecoveryGate.resolveDecision(
                isUnlocked: false,
                hasPassword: false,
                canFingerprint: false,
                authVia: LegacyRecoveryGate.authNone
            ),
            .allow(noLockscreenNote: true)
        )
        if case .reject = LegacyRecoveryGate.resolveDecision(
            isUnlocked: false,
            hasPassword: false,
            canFingerprint: false,
            authVia: "unexpected"
        ) {} else {
            XCTFail("expected reject for unrecognized authVia")
        }

        // Unlocked vault: allow directly without no-lockscreen warning.
        XCTAssertEqual(
            LegacyRecoveryGate.evaluateAccess(isUnlocked: true, hasPassword: true, canFingerprint: true),
            .allowDirect
        )
        XCTAssertEqual(
            LegacyRecoveryGate.resolveDecision(
                isUnlocked: true,
                hasPassword: true,
                canFingerprint: true,
                authVia: LegacyRecoveryGate.authNone
            ),
            .allow(noLockscreenNote: false)
        )

        // Orchestration layer check on AppState.
        let state = AppState()
        state.unlocked = false
        state.hasPassword = true
        state.canFingerprint = false
        state.openLegacyRecoveryMigrationWithAuth(LegacyRecoveryGate.authLocal)
        XCTAssertFalse(state.legacyRecoverySheetPresented)
        XCTAssertEqual(state.legacyRecoveryCodeRevealed, "")
        XCTAssertTrue(state.toast.contains("解锁"))

        state.toast = ""
        state.hasPassword = false
        state.canFingerprint = true
        state.openLegacyRecoveryMigrationWithAuth(LegacyRecoveryGate.authNone)
        XCTAssertFalse(state.legacyRecoverySheetPresented)
        XCTAssertEqual(state.legacyRecoveryCodeRevealed, "")
        XCTAssertTrue(state.toast.contains("解锁"))

        state.toast = ""
        state.hasPassword = false
        state.canFingerprint = false
        state.openLegacyRecoveryMigrationWithAuth("forged")
        XCTAssertFalse(state.legacyRecoverySheetPresented)
        XCTAssertTrue(state.toast.contains("本机认证未通过"))

        // Recovery-only path passes the gate for both authLocal and authNone.
        state.toast = ""
        state.openLegacyRecoveryMigrationWithAuth(LegacyRecoveryGate.authLocal)
        XCTAssertFalse(state.toast.contains("解锁"))
        XCTAssertFalse(state.toast.contains("本机认证未通过"))

        state.toast = ""
        state.openLegacyRecoveryMigrationWithAuth(LegacyRecoveryGate.authNone)
        XCTAssertFalse(state.toast.contains("解锁"))
        XCTAssertFalse(state.toast.contains("本机认证未通过"))
    }

    private final class FakeKeyWrap: VaultKeyWrapping {
        var wrapped: Data? = nil
        var failNextWrapWith: String? = nil

        func hasWrap() -> Bool { wrapped != nil }

        func wrapKey(_ vaultKey: Data) throws {
            if let reason = failNextWrapWith {
                failNextWrapWith = nil
                throw EuError.crypto(reason)
            }
            wrapped = vaultKey
        }

        func unwrap(prompt: String) throws -> Data {
            guard let wrapped else { throw EuError.crypto("no wrap") }
            return wrapped
        }

        func clear() {
            wrapped = nil
        }
    }

    func testUnlockScreenPlanMatchesAllFourStates() {
        let bioAndPw = VaultAuthFlow.resolveUnlockScreen(canFingerprint: true, hasPassword: true, biometryName: "Face ID")
        XCTAssertEqual(bioAndPw.primaryMethod, .biometric)
        XCTAssertTrue(bioAndPw.showBiometricPrimary)
        XCTAssertEqual(bioAndPw.biometricUnavailableHint, "")
        XCTAssertTrue(bioAndPw.showPasswordOption)
        XCTAssertFalse(bioAndPw.passwordIsPrimary)
        XCTAssertFalse(bioAndPw.expandRecoveryByDefault)

        let bioOnly = VaultAuthFlow.resolveUnlockScreen(canFingerprint: true, hasPassword: false, biometryName: "Touch ID")
        XCTAssertEqual(bioOnly.primaryMethod, .biometric)
        XCTAssertTrue(bioOnly.showBiometricPrimary)
        XCTAssertFalse(bioOnly.showPasswordOption)
        XCTAssertFalse(bioOnly.expandRecoveryByDefault)

        let pwOnly = VaultAuthFlow.resolveUnlockScreen(canFingerprint: false, hasPassword: true, biometryName: "Face ID")
        XCTAssertEqual(pwOnly.primaryMethod, .password)
        XCTAssertFalse(pwOnly.showBiometricPrimary)
        XCTAssertTrue(pwOnly.biometricUnavailableHint.contains("尚未启用 Face ID 封存"))
        XCTAssertTrue(pwOnly.showPasswordOption)
        XCTAssertTrue(pwOnly.passwordIsPrimary)
        XCTAssertFalse(pwOnly.expandRecoveryByDefault)

        let recoveryOnly = VaultAuthFlow.resolveUnlockScreen(canFingerprint: false, hasPassword: false, biometryName: "Face ID")
        XCTAssertEqual(recoveryOnly.primaryMethod, .recovery)
        XCTAssertFalse(recoveryOnly.showBiometricPrimary)
        XCTAssertTrue(recoveryOnly.biometricUnavailableHint.contains("尚未启用 Face ID 封存"))
        XCTAssertFalse(recoveryOnly.showPasswordOption)
        XCTAssertFalse(recoveryOnly.passwordIsPrimary)
        XCTAssertTrue(recoveryOnly.expandRecoveryByDefault)
        XCTAssertTrue(recoveryOnly.recoveryIsPrimary)
    }

    func testBiometricSealFailuresNeverSwallowAndUnlockDecisionsChainProperly() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        let baseDir = root.appendingPathComponent("app-support", isDirectory: true)
        let docsDir = root.appendingPathComponent("docs", isDirectory: true)
        try FileManager.default.createDirectory(at: docsDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }

        let wrap = FakeKeyWrap()
        let repo = VaultRepository(baseDir: baseDir, publicDocsDir: docsDir, wrap: wrap)
        let code = VaultCrypto.newRecoveryCode()

        // Create with Keychain failure surfaces explicit error instead of pretending success.
        wrap.failNextWrapWith = "Keychain 封存失败（-25293）"
        let createOutcome = try repo.create(recoveryCode: code, sealBiometric: true)
        if case .failed(let detail) = createOutcome {
            XCTAssertTrue(detail.contains("-25293"))
        } else {
            XCTFail("expected .failed outcome when Keychain wrap fails")
        }
        XCTAssertFalse(repo.canFingerprint())

        let createDecision = VaultAuthFlow.decideAfterCreate(
            sealOutcome: createOutcome,
            authSucceeded: true,
            biometryName: "Face ID"
        )
        XCTAssertEqual(createDecision.destination, .securityOnboarding)
        XCTAssertEqual(createDecision.onboardingSource, .create)
        XCTAssertTrue(createDecision.biometricSealError.contains("立即启用 Face ID 封存"))

        // Password unlock without biometric wrap triggers auto biometric seal guidance.
        try repo.setPassword("secret123")
        repo.lock()
        try repo.unlockWithPassword("secret123")
        XCTAssertFalse(repo.canFingerprint())
        let pwDecision = VaultAuthFlow.decideAfterUnlock(
            via: .password,
            canFingerprint: repo.canFingerprint(),
            hasPassword: repo.hasPassword(),
            hasPending: false
        )
        XCTAssertEqual(pwDecision.destination, .mainVault)
        XCTAssertTrue(pwDecision.shouldAutoPromptBiometricSeal)
        XCTAssertTrue(
            VaultAuthFlow.shouldShowBiometricSealBanner(
                isUnlocked: true,
                isOnboarding: false,
                canFingerprint: false,
                uiTesting: false
            )
        )

        // Retry seal succeeds cleanly.
        let retryOutcome = repo.sealBiometricWrap()
        XCTAssertEqual(retryOutcome, .sealed)
        XCTAssertTrue(repo.canFingerprint())
        XCTAssertFalse(
            VaultAuthFlow.shouldShowBiometricSealBanner(
                isUnlocked: true,
                isOnboarding: false,
                canFingerprint: true,
                uiTesting: false
            )
        )

        // Recovery unlock without password enters onboarding + auto seal when no urgent pending.
        repo.clearPassword()
        wrap.clear()
        repo.lock()
        try repo.unlock(recoveryCode: code)
        let recDecision = VaultAuthFlow.decideAfterUnlock(
            via: .recovery,
            canFingerprint: repo.canFingerprint(),
            hasPassword: repo.hasPassword(),
            hasPending: false
        )
        XCTAssertEqual(recDecision.destination, .securityOnboarding)
        XCTAssertEqual(recDecision.onboardingSource, .recoveryUnlock)
        XCTAssertTrue(recDecision.shouldAutoPromptBiometricSeal)

        // Password validation checks length, whitespace, and confirmation match.
        XCTAssertNotNil(VaultAuthFlow.validatePassword("", confirm: ""))
        XCTAssertNotNil(VaultAuthFlow.validatePassword("      ", confirm: "      "))
        XCTAssertNotNil(VaultAuthFlow.validatePassword("12345", confirm: "12345"))
        XCTAssertNotNil(VaultAuthFlow.validatePassword("123456", confirm: "123457"))
        XCTAssertNil(VaultAuthFlow.validatePassword("123456", confirm: "123456"))
    }

    @MainActor
    func testAppStateOnboardingAndSealOutcomeStateTransitions() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        let baseDir = root.appendingPathComponent("app-support", isDirectory: true)
        let docsDir = root.appendingPathComponent("docs", isDirectory: true)
        try FileManager.default.createDirectory(at: docsDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }

        let wrap = FakeKeyWrap()
        let repo = VaultRepository(baseDir: baseDir, publicDocsDir: docsDir, wrap: wrap)
        let state = AppState(repo: repo)

        // Short/mismatched onboarding password returns error without exiting onboarding.
        state.needsSecurityOnboarding = true
        XCTAssertNotNil(state.completeOnboardingWithPassword("12345", confirm: "12345"))
        XCTAssertTrue(state.needsSecurityOnboarding)
        XCTAssertNotNil(state.completeOnboardingWithPassword("123456", confirm: "654321"))
        XCTAssertTrue(state.needsSecurityOnboarding)

        // Failed biometric seal sets clear error and toast.
        state.applyBiometricSealOutcome(.failed("Keychain error"))
        XCTAssertTrue(state.biometricSealError.contains("立即启用"))
        XCTAssertTrue(state.toast.contains("封存失败"))

        // Explicit skip leaves onboarding with clear guidance toast.
        state.skipOnboardingPassword()
        XCTAssertFalse(state.needsSecurityOnboarding)
        XCTAssertTrue(state.toast.contains("设置"))

        // Locked vault rejects onboarding password submission.
        XCTAssertNotNil(state.completeOnboardingWithPassword("secret123", confirm: "secret123"))

        // Deferred lock during active hold fires immediately when hold is released.
        let code = VaultCrypto.newRecoveryCode()
        try repo.create(recoveryCode: code, sealBiometric: false)
        state.unlocked = true
        state.needsSecurityOnboarding = true
        state.holdVaultForSheet()
        state.lock()
        XCTAssertTrue(state.unlocked, "lock should defer while vaultHold > 0")
        XCTAssertTrue(repo.isUnlocked())
        state.releaseVaultForSheet()
        XCTAssertFalse(state.unlocked, "deferred lock must fire immediately once vaultHold reaches 0")
        XCTAssertFalse(state.needsSecurityOnboarding)
        XCTAssertFalse(repo.isUnlocked())
    }

    func testVaultRepositorySetPasswordValidationAndConcurrentLockSafety() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        let baseDir = root.appendingPathComponent("app-support", isDirectory: true)
        let docsDir = root.appendingPathComponent("docs", isDirectory: true)
        try FileManager.default.createDirectory(at: docsDir, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }

        let wrap = FakeKeyWrap()
        let repo = VaultRepository(baseDir: baseDir, publicDocsDir: docsDir, wrap: wrap)
        let code = VaultCrypto.newRecoveryCode()
        try repo.create(recoveryCode: code, sealBiometric: false)

        // setPassword rejects empty, whitespace-only, and short (< 6) passwords.
        XCTAssertThrowsError(try repo.setPassword(""))
        XCTAssertThrowsError(try repo.setPassword("      "))
        XCTAssertThrowsError(try repo.setPassword("12345"))
        XCTAssertFalse(repo.hasPassword())

        // Valid >= 6 char password succeeds and unlocks cleanly.
        XCTAssertNoThrow(try repo.setPassword("secret123"))
        XCTAssertTrue(repo.hasPassword())
        XCTAssertTrue(repo.verifyPassword("secret123"))
        repo.lock()
        XCTAssertNoThrow(try repo.unlockWithPassword("secret123"))
        XCTAssertTrue(repo.isUnlocked())

        // Concurrent lock/read/seal stress test must not crash or leave unlocked state after final lock.
        let group = DispatchGroup()
        let queue = DispatchQueue(label: "vault-concurrency-test", attributes: .concurrent)
        for i in 0..<24 {
            group.enter()
            queue.async {
                defer { group.leave() }
                if i % 3 == 0 {
                    repo.lock()
                } else if i % 3 == 1 {
                    _ = repo.isUnlocked()
                    _ = repo.items()
                    _ = repo.vaultId()
                } else {
                    _ = repo.sealBiometricWrap()
                }
            }
        }
        XCTAssertEqual(group.wait(timeout: .now() + 10), .success)
        repo.lock()
        XCTAssertFalse(repo.isUnlocked())
        if case .failed = repo.sealBiometricWrap() {
            // expected when locked
        } else {
            XCTFail("sealBiometricWrap must fail when locked")
        }
    }
}
