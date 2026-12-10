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
}
