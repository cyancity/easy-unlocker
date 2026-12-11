package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func randomTestShare(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func testLeaseDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "eu-cfg")
}

func TestLeaseStoreRoundTripAndNoPlaintextOrBrokerShareOnDisk(t *testing.T) {
	dir := testLeaseDir(t)
	cfgPath := filepath.Join(dir, "config")
	store := NewLeaseStore(cfgPath)
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	const secret = "SUPER_SECRET_30D_VALUE_9911"
	const leaseID = "0123456789abcdef0123456789abcdef"
	brokerShare := randomTestShare(t)
	scope := LeaseScopeID("https://broker.example.com", "dev-token-1")
	exp := now.Add(30 * 24 * time.Hour)

	secretBuf := []byte(secret)
	err := store.Put(RevocableLeasePutInput{
		Delivery:       protocol.DeliveryEphemeral,
		BrokerScope:    scope,
		LeaseID:        leaseID,
		Item:           "openai",
		RequestedField: protocol.FieldPassword,
		Field:          protocol.FieldPassword,
		BrokerShare:    brokerShare,
		ExpiresAt:      exp,
		Secret:         secretBuf,
	})
	if err != nil {
		t.Fatalf("Put failed: %v", err)
	}
	ClearBytes(secretBuf)
	for i, b := range secretBuf {
		if b != 0 {
			t.Fatalf("secretBuf[%d] not zeroed: %d", i, b)
		}
	}

	rawOnDisk, err := os.ReadFile(store.Path)
	if err != nil {
		t.Fatalf("read leases.enc: %v", err)
	}
	if bytes.Contains(rawOnDisk, []byte(secret)) {
		t.Fatal("leases.enc leaked plaintext secret on disk")
	}
	if bytes.Contains(rawOnDisk, []byte(brokerShare)) {
		t.Fatal("leases.enc persisted broker_share on disk")
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(store.Path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("leases.enc mode=%o err=%v, want 0600", info.Mode().Perm(), err)
		}
		dirInfo, err := os.Stat(dir)
		if err != nil || dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("config dir mode=%o err=%v, want 0700", dirInfo.Mode().Perm(), err)
		}
	}

	rec, found, err := store.Find(scope, protocol.DeliveryEphemeral, "openai", protocol.FieldPassword, "")
	if err != nil || !found {
		t.Fatalf("Find = (%+v, %v, %v), want found", rec, found, err)
	}
	plain, err := store.Decrypt(rec, protocol.DeliveryEphemeral, scope, brokerShare, exp.Format(time.RFC3339))
	if err != nil {
		t.Fatalf("Decrypt failed: %v", err)
	}
	defer ClearBytes(plain)
	if string(plain) != secret {
		t.Fatalf("decrypted = %q, want %q", string(plain), secret)
	}

	// Wrong broker_share must fail authentication.
	if _, err := store.Decrypt(rec, protocol.DeliveryEphemeral, scope, randomTestShare(t), exp.Format(time.RFC3339)); err == nil {
		t.Fatal("Decrypt succeeded with wrong broker_share")
	}
}

func TestLeaseStoreAADTamperRejectionAllFields(t *testing.T) {
	dir := testLeaseDir(t)
	store := NewLeaseStore(filepath.Join(dir, "config"))
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	const leaseID = "abcdef0123456789abcdef0123456789"
	brokerShare := randomTestShare(t)
	scope := LeaseScopeID("https://broker.example.com", "dev-token-aad")
	exp := now.Add(7 * 24 * time.Hour)

	if err := store.Put(RevocableLeasePutInput{
		Delivery:       protocol.DeliveryEphemeral,
		BrokerScope:    scope,
		LeaseID:        leaseID,
		Item:           "stripe",
		RequestedField: protocol.FieldPassword,
		Field:          protocol.FieldPassword,
		ScopeDir:       dir,
		BrokerShare:    brokerShare,
		ExpiresAt:      exp,
		Secret:         []byte("sk_live_aad_test"),
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	base, found, err := store.Find(scope, protocol.DeliveryEphemeral, "stripe", protocol.FieldPassword, dir)
	if err != nil || !found {
		t.Fatalf("Find base: found=%v err=%v", found, err)
	}

	tamperCases := []struct {
		name   string
		mutate func(*RevocableLeaseRecord, *string)
	}{
		{"tamper_lease_id", func(r *RevocableLeaseRecord, _ *string) { r.ID = "ffffffffffffffffffffffffffffffff" }},
		{"tamper_broker_scope", func(r *RevocableLeaseRecord, sc *string) {
			r.BrokerScope = LeaseScopeID("https://evil.example.com", "other-token")
			*sc = r.BrokerScope
		}},
		{"tamper_item", func(r *RevocableLeaseRecord, _ *string) { r.Item = "other-item" }},
		{"tamper_requested_field", func(r *RevocableLeaseRecord, _ *string) { r.RequestedField = protocol.FieldNote }},
		{"tamper_released_field", func(r *RevocableLeaseRecord, _ *string) { r.Field = protocol.FieldNote }},
		{"tamper_mode", func(r *RevocableLeaseRecord, _ *string) { r.Mode = "file" }},
		{"tamper_scope_dir", func(r *RevocableLeaseRecord, _ *string) { r.ScopeDir = "" }},
		{"tamper_expires_at", func(r *RevocableLeaseRecord, _ *string) {
			r.ExpiresAt = exp.Add(time.Hour).Format(time.RFC3339)
		}},
		{"tamper_ciphertext", func(r *RevocableLeaseRecord, _ *string) {
			raw, _ := base64.RawURLEncoding.DecodeString(r.Ciphertext)
			raw[len(raw)-1] ^= 0xff
			r.Ciphertext = base64.RawURLEncoding.EncodeToString(raw)
		}},
		{"tamper_wrapped_local_share", func(r *RevocableLeaseRecord, _ *string) {
			raw, _ := base64.RawURLEncoding.DecodeString(r.WrappedLocalShare)
			raw[len(raw)-1] ^= 0xff
			r.WrappedLocalShare = base64.RawURLEncoding.EncodeToString(raw)
		}},
	}

	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			mod := base
			sc := scope
			tc.mutate(&mod, &sc)
			if _, err := store.Decrypt(mod, protocol.DeliveryEphemeral, sc, brokerShare, ""); err == nil {
				t.Fatalf("%s: tampered record unexpectedly decrypted", tc.name)
			}
		})
	}
}

func TestLeaseStoreHardBlocksNonEphemeralAndIsolatesItemsFieldsScopes(t *testing.T) {
	dir := testLeaseDir(t)
	store := NewLeaseStore(filepath.Join(dir, "config"))
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	scopeA := LeaseScopeID("https://broker-a.example.com", "tok-a")
	scopeB := LeaseScopeID("https://broker-b.example.com", "tok-b")
	share := randomTestShare(t)
	exp := now.Add(24 * time.Hour)
	workDir := filepath.Join(dir, "proj")
	otherDir := filepath.Join(dir, "other")

	// Non-ephemeral Put must always fail with ErrLeaseOnlyEphemeral.
	for _, del := range []string{"", protocol.DeliveryFile, "disk"} {
		err := store.Put(RevocableLeasePutInput{
			Delivery:    del,
			BrokerScope: scopeA,
			LeaseID:     "11111111111111111111111111111111",
			Item:        "db",
			BrokerShare: share,
			ExpiresAt:   exp,
			Secret:      []byte("val"),
		})
		if !errors.Is(err, ErrLeaseOnlyEphemeral) {
			t.Fatalf("Put(delivery=%q) err=%v, want ErrLeaseOnlyEphemeral", del, err)
		}
	}

	// Store a password lease scoped to workDir under scopeA.
	if err := store.Put(RevocableLeasePutInput{
		Delivery:       protocol.DeliveryEphemeral,
		BrokerScope:    scopeA,
		LeaseID:        "22222222222222222222222222222222",
		Item:           "db",
		RequestedField: protocol.FieldPassword,
		Field:          protocol.FieldPassword,
		ScopeDir:       workDir,
		BrokerShare:    share,
		ExpiresAt:      exp,
		Secret:         []byte("db-pass-val"),
	}); err != nil {
		t.Fatal(err)
	}

	// Non-ephemeral Find & Decrypt must always fail with ErrLeaseOnlyEphemeral.
	if _, _, err := store.Find(scopeA, protocol.DeliveryFile, "db", protocol.FieldPassword, workDir); !errors.Is(err, ErrLeaseOnlyEphemeral) {
		t.Fatalf("Find(file) err=%v, want ErrLeaseOnlyEphemeral", err)
	}
	rec, ok, err := store.Find(scopeA, protocol.DeliveryEphemeral, "db", protocol.FieldPassword, workDir)
	if err != nil || !ok {
		t.Fatalf("Find(ephemeral) = (%v, %v)", ok, err)
	}
	if _, err := store.Decrypt(rec, protocol.DeliveryFile, scopeA, share, ""); !errors.Is(err, ErrLeaseOnlyEphemeral) {
		t.Fatalf("Decrypt(file) err=%v, want ErrLeaseOnlyEphemeral", err)
	}

	// Cross-field, cross-item, cross-scope, cross-directory misses.
	if _, ok, _ := store.Find(scopeA, protocol.DeliveryEphemeral, "db", protocol.FieldNote, workDir); ok {
		t.Fatal("password lease matched note field")
	}
	if _, ok, _ := store.Find(scopeA, protocol.DeliveryEphemeral, "db", "", workDir); ok {
		t.Fatal("explicit password lease matched unspecified field")
	}
	if _, ok, _ := store.Find(scopeA, protocol.DeliveryEphemeral, "other-db", protocol.FieldPassword, workDir); ok {
		t.Fatal("lease matched different item")
	}
	if _, ok, _ := store.Find(scopeB, protocol.DeliveryEphemeral, "db", protocol.FieldPassword, workDir); ok {
		t.Fatal("lease matched different broker_scope")
	}
	if _, ok, _ := store.Find(scopeA, protocol.DeliveryEphemeral, "db", protocol.FieldPassword, otherDir); ok {
		t.Fatal("scoped lease matched outside directory")
	}

	// Expired locally or on server must not be returned or decrypted.
	store.Now = func() time.Time { return exp.Add(time.Second) }
	if _, ok, _ := store.Find(scopeA, protocol.DeliveryEphemeral, "db", protocol.FieldPassword, workDir); ok {
		t.Fatal("expired lease was returned by Find")
	}
	if _, err := store.Decrypt(rec, protocol.DeliveryEphemeral, scopeA, share, ""); err == nil {
		t.Fatal("expired lease decrypted")
	}
}

func TestLeaseStoreUnixPermissionAndSymlinkRejection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode/symlink checks are Unix-specific")
	}
	dir := testLeaseDir(t)
	store := NewLeaseStore(filepath.Join(dir, "config"))
	scope := LeaseScopeID("https://broker.example.com", "tok")
	exp := time.Now().UTC().Add(time.Hour)

	if err := store.Put(RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: scope,
		LeaseID:     "33333333333333333333333333333333",
		Item:        "api",
		BrokerShare: randomTestShare(t),
		ExpiresAt:   exp,
		Secret:      []byte("val"),
	}); err != nil {
		t.Fatal(err)
	}

	// Widening leases.enc to 0644 must be rejected on read.
	if err := os.Chmod(store.Path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Find(scope, protocol.DeliveryEphemeral, "api", "", ""); err == nil {
		t.Fatal("Find accepted 0644 leases.enc")
	}
	_ = os.Chmod(store.Path, 0o600)

	// Symlink leases.enc must be rejected (O_NOFOLLOW).
	realPath := filepath.Join(t.TempDir(), "real.enc")
	raw, _ := os.ReadFile(store.Path)
	_ = os.WriteFile(realPath, raw, 0o600)
	_ = os.Remove(store.Path)
	if err := os.Symlink(realPath, store.Path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Find(scope, protocol.DeliveryEphemeral, "api", "", ""); err == nil {
		t.Fatal("Find followed symlink leases.enc")
	}
}

func TestValidateIssuedLeaseRejectsMaliciousBroker(t *testing.T) {
	now := time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC)
	goodShare := randomTestShare(t)
	valid := protocol.LeaseIssued{
		ID:          "44444444444444444444444444444444",
		Item:        "openai",
		Field:       protocol.FieldPassword,
		BrokerShare: goodShare,
		ExpiresAt:   now.Add(24 * time.Hour).Format(time.RFC3339Nano),
	}
	if _, err := ValidateIssuedLease(valid, "openai", protocol.FieldPassword, 86400, now); err != nil {
		t.Fatalf("valid lease rejected: %v", err)
	}
	// Extended expires_at beyond approved TTL + 120s skew must fail.
	extended := valid
	extended.ExpiresAt = now.Add(24*time.Hour + 180*time.Second).Format(time.RFC3339)
	if _, err := ValidateIssuedLease(extended, "openai", protocol.FieldPassword, 86400, now); err == nil {
		t.Fatal("extended expires_at accepted")
	}
	// Item mismatch must fail.
	if _, err := ValidateIssuedLease(valid, "other", protocol.FieldPassword, 86400, now); err == nil {
		t.Fatal("mismatched item accepted")
	}
	// Field mismatch must fail.
	if _, err := ValidateIssuedLease(valid, "openai", protocol.FieldNote, 86400, now); err == nil {
		t.Fatal("mismatched field accepted")
	}
	// Invalid share length must fail.
	badShare := valid
	badShare.BrokerShare = base64.RawURLEncoding.EncodeToString([]byte("short"))
	if _, err := ValidateIssuedLease(badShare, "openai", protocol.FieldPassword, 86400, now); err == nil {
		t.Fatal("short broker_share accepted")
	}
}

func TestParseLeaseDurationModesAndConfig30d(t *testing.T) {
	// Legacy ParseLeaseDuration must still enforce 8h cap (cli/manifest_test.go:108).
	if _, err := ParseLeaseDuration("9h"); err == nil {
		t.Fatal("ParseLeaseDuration(9h) must fail")
	}
	if _, err := ParseLeaseDuration("1d"); err == nil {
		t.Fatal("ParseLeaseDuration(1d) must fail without revocable mode")
	}
	if sec, err := ParseLeaseDuration("8h"); err != nil || sec != 28800 {
		t.Fatalf("ParseLeaseDuration(8h) = (%d, %v)", sec, err)
	}

	// Revocable mode supports 1d/7d/30d up to MaxRevocableLeaseTTLSeconds.
	cases := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"0", 0, false},
		{"once", 0, false},
		{"15m", 900, false},
		{"1d", 86400, false},
		{"7d", 604800, false},
		{"1d12h", 129600, false},
		{"30d", protocol.MaxRevocableLeaseTTLSeconds, false},
		{"31d", 0, true},
		{"-1d", 0, true},
		{"1.5d", 0, true},
		{"d", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseLeaseDurationWithMode(tc.raw, protocol.LeaseModeRevocable)
		if (err != nil) != tc.wantErr || (!tc.wantErr && got != tc.want) {
			t.Fatalf("ParseLeaseDurationWithMode(%q, revocable) = (%d, %v), want (%d, err=%v)", tc.raw, got, err, tc.want, tc.wantErr)
		}
	}

	// Config file supports `lease = 30d`.
	cfg := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(cfg, []byte("broker_url=https://broker.example.com\npairing_token=tok\nlease = 30d\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EASY_UNLOCKER_BROKER_URL", "")
	t.Setenv("EASY_UNLOCKER_PAIRING_TOKEN", "")
	settings, err := LoadSettings(cfg)
	if err != nil || settings.LeaseTTL != protocol.MaxRevocableLeaseTTLSeconds {
		t.Fatalf("LoadSettings(lease=30d) = (%d, %v)", settings.LeaseTTL, err)
	}

	// Verify leases.enc JSON never stores raw secret keys in plaintext.
	var dummy leaseStoreFile
	raw, _ := json.Marshal(dummy)
	if strings.Contains(string(raw), "broker_share") {
		t.Fatal("leaseStoreFile schema must never contain broker_share")
	}
}

func TestLeaseStoreWideDirWithoutFileAllowsFallbackButRejectsSymlinkOrExistingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX 0755/symlink semantics tested on Unix; Windows covered in lease_key_windows_test.go")
	}
	scope := LeaseScopeID("https://broker.example.com", "dev-tok")

	// 1) 0755 config directory with NO leases.enc must return not-found without error.
	wideDir := filepath.Join(t.TempDir(), "wide-cfg")
	if err := os.MkdirAll(wideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wideStore := NewLeaseStore(filepath.Join(wideDir, "config"))
	if _, found, err := wideStore.Find(scope, protocol.DeliveryEphemeral, "openai", "", ""); err != nil || found {
		t.Fatalf("Find on 0755 dir without leases.enc = (found=%v, err=%v), want (false, nil)", found, err)
	}
	if list, err := wideStore.List(scope); err != nil || len(list) != 0 {
		t.Fatalf("List on 0755 dir without leases.enc = (%d, %v), want (0, nil)", len(list), err)
	}

	// 2) Symlink config directory must STILL be hard-rejected even without leases.enc.
	realDir := filepath.Join(t.TempDir(), "real-cfg")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(t.TempDir(), "sym-cfg")
	if err := os.Symlink(realDir, symDir); err != nil {
		t.Fatal(err)
	}
	symStore := NewLeaseStore(filepath.Join(symDir, "config"))
	if _, _, err := symStore.Find(scope, protocol.DeliveryEphemeral, "openai", "", ""); err == nil {
		t.Fatal("Find accepted symlink config directory")
	}

	// 3) 0755 directory WITH an existing leases.enc must STILL be hard-rejected.
	privDir := testLeaseDir(t)
	privStore := NewLeaseStore(filepath.Join(privDir, "config"))
	if err := privStore.Put(RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: scope,
		LeaseID:     "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Item:        "openai",
		BrokerShare: randomTestShare(t),
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
		Secret:      []byte("secret"),
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(privDir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(privDir, 0o700) }()
	if _, _, err := privStore.Find(scope, protocol.DeliveryEphemeral, "openai", "", ""); err == nil {
		t.Fatal("Find accepted existing leases.enc inside 0755 directory")
	}

	// 4) Symlink at leases.lock must be rejected via O_NOFOLLOW during Put/lockLeaseStore.
	lockDir := testLeaseDir(t)
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "lock-target")
	_ = os.WriteFile(target, nil, 0o600)
	if err := os.Symlink(target, filepath.Join(lockDir, "leases.lock")); err != nil {
		t.Fatal(err)
	}
	lockStore := NewLeaseStore(filepath.Join(lockDir, "config"))
	if err := lockStore.Put(RevocableLeasePutInput{
		Delivery:    protocol.DeliveryEphemeral,
		BrokerScope: scope,
		LeaseID:     "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Item:        "openai",
		BrokerShare: randomTestShare(t),
		ExpiresAt:   time.Now().UTC().Add(time.Hour),
		Secret:      []byte("secret"),
	}); err == nil {
		t.Fatal("Put followed symlink leases.lock")
	}
}
