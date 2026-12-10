package broker

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	joinIDLength          = 26
	joinRequestTTL        = 10 * time.Minute
	joinGrantTTL          = 5 * time.Minute
	joinTerminalRetention = 10 * time.Minute
	joinMaxPendingPerLink = 3
	joinMaxPerLinkPerHour = 10
	joinMaxPerIPPerHour   = 10
	joinRateWindow        = time.Hour
	maxTrackedJoinIPs     = 4096
	joinStatusPending     = "pending"
	joinStatusApproved    = "approved"
	joinStatusDenied      = "denied"
	joinStatusExpired     = "expired"
)

// RFC 7748 Curve25519 low-order points (masked to 255 bits) that produce an all-zero shared secret.
var curve25519LowOrderPoints = [][32]byte{
	{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
	{0xe0, 0xeb, 0x7a, 0x7c, 0x3b, 0x41, 0xb8, 0xae, 0x16, 0x56, 0xe3, 0xfa, 0xf1, 0x9f, 0xc4, 0x6a, 0xda, 0x09, 0x8d, 0xeb, 0x9c, 0x32, 0xb1, 0xfd, 0x86, 0x62, 0x05, 0x16, 0x5f, 0x49, 0xb8, 0x00},
	{0x5f, 0x9c, 0x95, 0xbc, 0xa3, 0x50, 0x8c, 0x24, 0xb1, 0xd0, 0xb1, 0x55, 0x9c, 0x83, 0xef, 0x5b, 0x04, 0x44, 0x5c, 0xc4, 0x58, 0x1c, 0x8e, 0x86, 0xd8, 0x22, 0x4e, 0xdd, 0xd0, 0x9f, 0x11, 0x57},
	{0xec, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
	{0xed, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
	{0xee, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f},
}

type joinLinkRecord struct {
	Hash      string    `json:"hash"`
	Tenant    string    `json:"tenant"`
	CreatedAt time.Time `json:"created_at"`
}

type joinRequestRecord struct {
	ID             string
	Session        string
	Pub            string
	Name           string
	RemoteIP       string
	Tenant         string
	JoinHash       string
	ReceivedAt     time.Time
	ExpiresAt      time.Time
	GrantExpiresAt time.Time
	TerminalAt     time.Time
	Status         string
	Envelope       string
}

type joinState struct {
	linksByHash  map[string]joinLinkRecord
	hashByTenant map[string]string
	reqByID      map[string]*joinRequestRecord
	reqBySession map[string]*joinRequestRecord
	linkRateHits map[string][]time.Time
	ipRateHits   map[string][]time.Time
	nowFn        func() time.Time
}

func newJoinState() *joinState {
	return &joinState{
		linksByHash:  make(map[string]joinLinkRecord),
		hashByTenant: make(map[string]string),
		reqByID:      make(map[string]*joinRequestRecord),
		reqBySession: make(map[string]*joinRequestRecord),
		linkRateHits: make(map[string][]time.Time),
		ipRateHits:   make(map[string][]time.Time),
		nowFn:        func() time.Time { return time.Now().UTC() },
	}
}

func (s *Server) joinNow() time.Time {
	if s.join != nil && s.join.nowFn != nil {
		return s.join.nowFn()
	}
	return time.Now().UTC()
}

func hashJoinID(joinID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(joinID)))
	return hex.EncodeToString(sum[:])
}

func generateJoinID() (string, error) {
	raw := make([]byte, joinIDLength)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, joinIDLength)
	for i, b := range raw {
		out[i] = pairCodeAlphabet[int(b)%len(pairCodeAlphabet)]
	}
	return string(out), nil
}

func isValidJoinSession(session string) bool {
	if len(session) < 16 || len(session) > 128 {
		return false
	}
	for i := 0; i < len(session); i++ {
		c := session[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func isLowOrderX25519Key(pubB64 string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(raw) != 32 {
		return true
	}
	var masked [32]byte
	copy(masked[:], raw)
	masked[31] &= 0x7f
	for i := range curve25519LowOrderPoints {
		if subtle.ConstantTimeCompare(masked[:], curve25519LowOrderPoints[i][:]) == 1 {
			return true
		}
	}
	return false
}

func pruneWindow(hits []time.Time, cutoff time.Time) []time.Time {
	kept := hits[:0]
	for _, ts := range hits {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	return kept
}

func saveRateHits(m map[string][]time.Time, key string, hits []time.Time) {
	if len(hits) == 0 {
		delete(m, key)
		return
	}
	m[key] = hits
}

func parseValidIP(raw string) (string, bool) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return "", false
	}
	if addr, err := netip.ParseAddr(candidate); err == nil {
		return addr.Unmap().String(), true
	}
	if host, _, err := net.SplitHostPort(candidate); err == nil {
		if addr, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
			return addr.Unmap().String(), true
		}
	}
	return "", false
}

// clientIP resolves the requester IP safely:
//   - By default (trustProxyHeader == ""), proxy headers are completely ignored.
//   - When trustProxyHeader is set: for X-Forwarded-For, take the RIGHTMOST hop appended
//     by the trusted reverse proxy (never the attacker-controlled leftmost value);
//     validate with netip.ParseAddr and fall back to r.RemoteAddr on invalid values.
func (s *Server) clientIP(r *http.Request) string {
	if hdr := strings.TrimSpace(s.trustProxyHeader); hdr != "" {
		if val := strings.TrimSpace(r.Header.Get(hdr)); val != "" {
			candidate := val
			if strings.EqualFold(hdr, "X-Forwarded-For") {
				parts := strings.Split(val, ",")
				candidate = strings.TrimSpace(parts[len(parts)-1])
			}
			if ip, ok := parseValidIP(candidate); ok {
				return ip
			}
		}
	}
	if ip, ok := parseValidIP(r.RemoteAddr); ok {
		return ip
	}
	return "unknown"
}

func (s *Server) pruneJoinStateLocked(now time.Time) {
	cutoff := now.Add(-joinRateWindow)
	for k, hits := range s.join.linkRateHits {
		saveRateHits(s.join.linkRateHits, k, pruneWindow(hits, cutoff))
	}
	for k, hits := range s.join.ipRateHits {
		saveRateHits(s.join.ipRateHits, k, pruneWindow(hits, cutoff))
	}
	for id, rec := range s.join.reqByID {
		switch rec.Status {
		case joinStatusPending:
			if !rec.ExpiresAt.After(now) {
				rec.Status = joinStatusExpired
				rec.TerminalAt = rec.ExpiresAt
			}
		case joinStatusApproved:
			if !rec.GrantExpiresAt.After(now) {
				rec.Envelope = ""
				delete(s.join.reqBySession, rec.Session)
				delete(s.join.reqByID, id)
				continue
			}
		}
		if rec.Status == joinStatusDenied || rec.Status == joinStatusExpired {
			ref := rec.TerminalAt
			if ref.IsZero() {
				ref = rec.ExpiresAt
			}
			if now.Sub(ref) >= joinTerminalRetention {
				delete(s.join.reqBySession, rec.Session)
				delete(s.join.reqByID, id)
			}
		}
	}
}

func (s *Server) recordIPHitLocked(remoteIP string, ipHits []time.Time, now time.Time) {
	updated := append(ipHits, now)
	if _, exists := s.join.ipRateHits[remoteIP]; !exists && len(s.join.ipRateHits) >= maxTrackedJoinIPs {
		// Evict oldest tracked IP entries to keep memory strictly bounded.
		type ipAge struct {
			ip   string
			last time.Time
		}
		ages := make([]ipAge, 0, len(s.join.ipRateHits))
		for k, v := range s.join.ipRateHits {
			var last time.Time
			if len(v) > 0 {
				last = v[len(v)-1]
			}
			ages = append(ages, ipAge{ip: k, last: last})
		}
		sort.Slice(ages, func(i, j int) bool { return ages[i].last.Before(ages[j].last) })
		evict := len(s.join.ipRateHits) - maxTrackedJoinIPs + 1
		for i := 0; i < evict && i < len(ages); i++ {
			delete(s.join.ipRateHits, ages[i].ip)
		}
	}
	s.join.ipRateHits[remoteIP] = updated
}

func (s *Server) expirePendingForLinkLocked(tenant, oldHash string, now time.Time) {
	delete(s.join.linkRateHits, oldHash)
	for _, rec := range s.join.reqByID {
		if rec.Tenant == tenant && rec.JoinHash == oldHash && rec.Status == joinStatusPending {
			rec.Status = joinStatusExpired
			rec.TerminalAt = now
		}
	}
}

func (s *Server) loadJoinLinks() {
	if s.joinLinksFile == "" {
		return
	}
	raw, err := os.ReadFile(s.joinLinksFile)
	if err != nil {
		return
	}
	var list []joinLinkRecord
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range list {
		if rec.Hash == "" || rec.Tenant == "" {
			continue
		}
		s.join.linksByHash[rec.Hash] = rec
		s.join.hashByTenant[rec.Tenant] = rec.Hash
	}
}

func (s *Server) saveJoinLinksLocked() error {
	if s.joinLinksFile == "" {
		return nil
	}
	list := make([]joinLinkRecord, 0, len(s.join.linksByHash))
	for _, rec := range s.join.linksByHash {
		list = append(list, rec)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Tenant < list[j].Tenant })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.joinLinksFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".join-links-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, s.joinLinksFile); err != nil {
		return err
	}
	cleanup = false
	return nil
}
