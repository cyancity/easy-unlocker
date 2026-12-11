package cli

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const leaseStoreVersion = 3

// ErrLeaseOnlyEphemeral is returned whenever non-ephemeral delivery (e.g. --write-to)
// attempts to read or write 2-of-2 revocable leases.
var ErrLeaseOnlyEphemeral = errors.New("revocable leases are only allowed for ephemeral delivery")

// LeaseStorePath returns the encrypted local lease store path alongside the config file.
func LeaseStorePath(configPath string) string {
	resolved := DefaultConfigPath(configPath)
	if resolved == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(resolved), "leases.enc")
}

// RevocableLeaseRecord is one ciphertext record persisted in leases.enc.
// Neither plaintext secrets nor broker_share are ever written to disk.
type RevocableLeaseRecord struct {
	ID                string `json:"id"`
	BrokerScope       string `json:"broker_scope"`
	Item              string `json:"item"`
	RequestedField    string `json:"requested_field,omitempty"`
	Field             string `json:"field,omitempty"`
	Mode              string `json:"mode"`
	ScopeDir          string `json:"scope_dir,omitempty"`
	CreatedAt         string `json:"created_at"`
	ExpiresAt         string `json:"expires_at"`
	WrappedLocalShare string `json:"wrapped_local_share"`
	Ciphertext        string `json:"ciphertext"`
}

type leaseStoreFile struct {
	Version int                    `json:"v"`
	Records []RevocableLeaseRecord `json:"records"`
}

// RevocableLeasePutInput carries verified approval material to encrypt and store locally.
type RevocableLeasePutInput struct {
	Delivery       string
	BrokerScope    string
	LeaseID        string
	Item           string
	RequestedField string
	Field          string
	ScopeDir       string
	BrokerShare    string
	ExpiresAt      time.Time
	Secret         []byte
}

// RevocableLeaseSummary is the non-secret metadata displayed by `easyGet lease ls`.
type RevocableLeaseSummary struct {
	ID               string
	Item             string
	RequestedField   string
	Field            string
	ScopeDir         string
	ExpiresAt        string
	RemainingSeconds int
}

// LeaseStore manages the local 2-of-2 encrypted lease file (`leases.enc`).
type LeaseStore struct {
	Path string
	Now  func() time.Time
}

// NewLeaseStore creates a LeaseStore alongside configPath.
func NewLeaseStore(configPath string) LeaseStore {
	return LeaseStore{Path: LeaseStorePath(configPath)}
}

func (s LeaseStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Put encrypts secret under HKDF(local_share || broker_share) + AES-256-GCM and persists
// only ciphertext and platform-wrapped local_share to leases.enc.
func (s LeaseStore) Put(in RevocableLeasePutInput) error {
	if in.Delivery != protocol.DeliveryEphemeral {
		return ErrLeaseOnlyEphemeral
	}
	if strings.TrimSpace(s.Path) == "" {
		return errors.New("lease store path is empty")
	}
	if !protocol.IsValidLeaseID(in.LeaseID) {
		return errors.New("invalid lease_id")
	}
	if strings.TrimSpace(in.BrokerScope) == "" {
		return errors.New("broker_scope is required")
	}
	if protocol.TrimSpaceOrFormat(in.Item) == "" || len(in.Item) > 256 || protocol.IsReservedItemName(in.Item) {
		return errors.New("invalid lease item")
	}
	reqField, err := normalizeLeaseField(in.RequestedField)
	if err != nil {
		return err
	}
	relField, err := normalizeLeaseField(in.Field)
	if err != nil {
		return err
	}
	now := s.now()
	exp := in.ExpiresAt.UTC().Truncate(time.Second)
	if !exp.After(now) {
		return errors.New("lease expires_at must be in the future")
	}
	if exp.After(now.Add(time.Duration(protocol.MaxRevocableLeaseTTLSeconds+leaseClockSkewGraceSec) * time.Second)) {
		return errors.New("lease expires_at exceeds 30d limit")
	}
	brokerShare, err := decodeShare(in.BrokerShare)
	if err != nil {
		return err
	}
	defer ClearBytes(brokerShare)

	dir := filepath.Dir(s.Path)
	unlock, err := lockLeaseStore(dir)
	if err != nil {
		return err
	}
	defer unlock()

	masterKey, err := loadOrCreateLocalMasterKey(dir, true)
	if err != nil {
		return err
	}
	defer ClearBytes(masterKey)

	localShare := make([]byte, leaseShareBytes)
	if _, err := rand.Read(localShare); err != nil {
		ClearBytes(localShare)
		return errors.New("failed to generate local lease share")
	}
	defer ClearBytes(localShare)

	rec := RevocableLeaseRecord{
		ID:             in.LeaseID,
		BrokerScope:    in.BrokerScope,
		Item:           in.Item,
		RequestedField: reqField,
		Field:          relField,
		Mode:           protocol.LeaseModeNoDisk,
		ScopeDir:       cleanScopeDir(in.ScopeDir),
		CreatedAt:      now.Format(time.RFC3339),
		ExpiresAt:      exp.Format(time.RFC3339),
	}
	wrapped, err := wrapLocalShare(masterKey, localShare, rec.ID, rec.BrokerScope)
	if err != nil {
		return err
	}
	rec.WrappedLocalShare = wrapped

	aad := buildLeaseAAD(rec, exp.Unix())
	ct, err := sealLeaseSecret(localShare, brokerShare, aad, in.Secret)
	if err != nil {
		return err
	}
	rec.Ciphertext = ct

	store, err := s.readStoreUnlocked()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	kept := make([]RevocableLeaseRecord, 0, len(store.Records)+1)
	for _, existing := range store.Records {
		if existingExp, perr := parseRecordExpiry(existing.ExpiresAt); perr != nil || !existingExp.After(now) {
			continue
		}
		if existing.ID == rec.ID {
			continue
		}
		if existing.BrokerScope == rec.BrokerScope && existing.Item == rec.Item && existing.RequestedField == rec.RequestedField {
			continue
		}
		kept = append(kept, existing)
	}
	kept = append(kept, rec)
	return s.writeStoreUnlocked(leaseStoreFile{Version: leaseStoreVersion, Records: kept})
}

// Find returns the newest unexpired 2-of-2 lease matching (brokerScope, item, requestedField, cwd).
// Calling Find with delivery != DeliveryEphemeral always returns ErrLeaseOnlyEphemeral.
func (s LeaseStore) Find(brokerScope, delivery, item, requestedField, cwd string) (RevocableLeaseRecord, bool, error) {
	if delivery != protocol.DeliveryEphemeral {
		return RevocableLeaseRecord{}, false, ErrLeaseOnlyEphemeral
	}
	if strings.TrimSpace(s.Path) == "" || strings.TrimSpace(brokerScope) == "" || item == "" {
		return RevocableLeaseRecord{}, false, nil
	}
	qField, err := normalizeLeaseField(requestedField)
	if err != nil {
		return RevocableLeaseRecord{}, false, err
	}
	store, err := s.readStoreUnlocked()
	if errors.Is(err, os.ErrNotExist) {
		return RevocableLeaseRecord{}, false, nil
	}
	if err != nil {
		return RevocableLeaseRecord{}, false, err
	}
	now := s.now()
	cleanCwd := cleanScopeDir(cwd)
	var best RevocableLeaseRecord
	var bestExp time.Time
	found := false
	for _, rec := range store.Records {
		if rec.Mode != protocol.LeaseModeNoDisk || rec.BrokerScope != brokerScope || rec.Item != item {
			continue
		}
		if !revocableFieldMatches(rec, qField) {
			continue
		}
		if !withinScopeDir(rec.ScopeDir, cleanCwd) {
			continue
		}
		exp, perr := parseRecordExpiry(rec.ExpiresAt)
		if perr != nil || !exp.After(now) {
			continue
		}
		if !found || exp.After(bestExp) {
			best = rec
			bestExp = exp
			found = true
		}
	}
	return best, found, nil
}

// Decrypt combines the local wrapped share with broker's online broker_share to open
// the AES-256-GCM ciphertext. Any AAD metadata tampering fails authentication.
func (s LeaseStore) Decrypt(rec RevocableLeaseRecord, delivery, brokerScope, brokerShareB64, serverExpiresAt string) ([]byte, error) {
	if delivery != protocol.DeliveryEphemeral {
		return nil, ErrLeaseOnlyEphemeral
	}
	if rec.Mode != protocol.LeaseModeNoDisk {
		return nil, errors.New("lease mode must be no_disk")
	}
	if rec.BrokerScope == "" || rec.BrokerScope != brokerScope {
		return nil, errors.New("lease broker_scope mismatch")
	}
	if !protocol.IsValidLeaseID(rec.ID) {
		return nil, errors.New("invalid lease_id")
	}
	now := s.now()
	localExp, err := parseRecordExpiry(rec.ExpiresAt)
	if err != nil || !localExp.After(now) {
		return nil, errors.New("local lease expired")
	}
	if strings.TrimSpace(serverExpiresAt) != "" {
		serverExp, serr := time.Parse(time.RFC3339Nano, strings.TrimSpace(serverExpiresAt))
		if serr != nil || !serverExp.UTC().After(now) {
			return nil, errors.New("server lease expired")
		}
	}
	brokerShare, err := decodeShare(brokerShareB64)
	if err != nil {
		return nil, err
	}
	defer ClearBytes(brokerShare)

	dir := filepath.Dir(s.Path)
	masterKey, err := loadOrCreateLocalMasterKey(dir, false)
	if err != nil {
		return nil, err
	}
	defer ClearBytes(masterKey)

	localShare, err := unwrapLocalShare(masterKey, rec.WrappedLocalShare, rec.ID, rec.BrokerScope)
	if err != nil {
		return nil, err
	}
	defer ClearBytes(localShare)

	aad := buildLeaseAAD(rec, localExp.Unix())
	plain, err := openLeaseSecret(localShare, brokerShare, aad, rec.Ciphertext)
	if err != nil {
		return nil, err
	}
	return plain, nil
}

// List returns non-expired revocable lease metadata. When brokerScope != "", only
// records belonging to that brokerScope are returned.
func (s LeaseStore) List(brokerScope string) ([]RevocableLeaseSummary, error) {
	if strings.TrimSpace(s.Path) == "" {
		return nil, nil
	}
	store, err := s.readStoreUnlocked()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]RevocableLeaseSummary, 0, len(store.Records))
	for _, rec := range store.Records {
		if brokerScope != "" && rec.BrokerScope != brokerScope {
			continue
		}
		exp, perr := parseRecordExpiry(rec.ExpiresAt)
		if perr != nil || !exp.After(now) {
			continue
		}
		rem := int(exp.Sub(now).Seconds())
		if rem < 1 {
			rem = 1
		}
		out = append(out, RevocableLeaseSummary{
			ID:               rec.ID,
			Item:             rec.Item,
			RequestedField:   rec.RequestedField,
			Field:            rec.Field,
			ScopeDir:         rec.ScopeDir,
			ExpiresAt:        rec.ExpiresAt,
			RemainingSeconds: rem,
		})
	}
	return out, nil
}

// Delete removes the specified lease IDs from leases.enc and returns the count removed.
func (s LeaseStore) Delete(ids ...string) (int, error) {
	if strings.TrimSpace(s.Path) == "" || len(ids) == 0 {
		return 0, nil
	}
	dir := filepath.Dir(s.Path)
	if err := checkPrivateLeaseDir(dir, false); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	unlock, err := lockLeaseStore(dir)
	if err != nil {
		return 0, err
	}
	defer unlock()

	store, err := s.readStoreUnlocked()
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	drop := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		drop[id] = struct{}{}
	}
	kept := make([]RevocableLeaseRecord, 0, len(store.Records))
	removed := 0
	for _, rec := range store.Records {
		if _, ok := drop[rec.ID]; ok {
			removed++
			continue
		}
		kept = append(kept, rec)
	}
	if removed == 0 {
		return 0, nil
	}
	if err := s.writeStoreUnlocked(leaseStoreFile{Version: leaseStoreVersion, Records: kept}); err != nil {
		return 0, err
	}
	return removed, nil
}

// DeleteAll removes all leases matching brokerScope (or all leases when brokerScope == "")
// and returns the list of removed lease IDs so the caller can invoke broker self-revoke.
func (s LeaseStore) DeleteAll(brokerScope string) ([]string, error) {
	if strings.TrimSpace(s.Path) == "" {
		return nil, nil
	}
	dir := filepath.Dir(s.Path)
	if err := checkPrivateLeaseDir(dir, false); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	unlock, err := lockLeaseStore(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()

	store, err := s.readStoreUnlocked()
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	kept := make([]RevocableLeaseRecord, 0, len(store.Records))
	var removedIDs []string
	for _, rec := range store.Records {
		if brokerScope == "" || rec.BrokerScope == brokerScope {
			removedIDs = append(removedIDs, rec.ID)
			continue
		}
		kept = append(kept, rec)
	}
	if len(removedIDs) == 0 {
		return nil, nil
	}
	if err := s.writeStoreUnlocked(leaseStoreFile{Version: leaseStoreVersion, Records: kept}); err != nil {
		return nil, err
	}
	return removedIDs, nil
}

func (s LeaseStore) readStoreUnlocked() (leaseStoreFile, error) {
	raw, err := readPrivateNoFollow(s.Path)
	if err != nil {
		return leaseStoreFile{}, err
	}
	var store leaseStoreFile
	if err := json.Unmarshal(raw, &store); err != nil {
		return leaseStoreFile{}, errors.New("corrupted leases.enc")
	}
	if store.Version != leaseStoreVersion {
		return leaseStoreFile{}, fmt.Errorf("unsupported leases.enc version %d", store.Version)
	}
	return store, nil
}

func (s LeaseStore) writeStoreUnlocked(store leaseStoreFile) error {
	raw, err := json.Marshal(store)
	if err != nil {
		return err
	}
	return writePrivateAtomic(s.Path, raw)
}

func revocableFieldMatches(rec RevocableLeaseRecord, qField string) bool {
	if rec.RequestedField != "" {
		return qField == rec.RequestedField
	}
	return qField == "" || (rec.Field != "" && qField == rec.Field)
}

func parseRecordExpiry(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}
