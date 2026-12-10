package broker

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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
	joinPruneInterval     = 30 * time.Second
	maxTrackedJoinIPs     = 4096
	maxJoinLinkBodyBytes  = 4096
	joinStatusPending     = "pending"
	joinStatusApproving   = "approving"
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
	mu           sync.Mutex
	linksByHash  map[string]joinLinkRecord
	hashByTenant map[string]string
	reqByID      map[string]*joinRequestRecord
	reqBySession map[string]*joinRequestRecord
	linkRateHits map[string][]time.Time
	ipRateHits   map[string][]time.Time
	lastPrune    time.Time
	lastIPSweep  time.Time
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

func parseTrustProxyCIDRs(cidrs []string) ([]netip.Prefix, error) {
	if len(cidrs) == 0 {
		return nil, nil
	}
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, raw := range cidrs {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			out = append(out, p)
			continue
		}
		if addr, err := netip.ParseAddr(item); err == nil {
			unmapped := addr.Unmap()
			out = append(out, netip.PrefixFrom(unmapped, unmapped.BitLen()))
			continue
		}
		return nil, fmt.Errorf("invalid trust proxy CIDR or IP: %q", item)
	}
	return out, nil
}

func parseAddr(raw string) (netip.Addr, bool) {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(candidate); err == nil {
		return addr.Unmap(), true
	}
	if host, _, err := net.SplitHostPort(candidate); err == nil {
		if addr, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
			return addr.Unmap(), true
		}
	}
	return netip.Addr{}, false
}

func (s *Server) isTrustedProxy(addr netip.Addr) bool {
	if !addr.IsValid() || len(s.trustProxyPrefixes) == 0 {
		return false
	}
	for _, p := range s.trustProxyPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// clientIP resolves the requester IP safely:
//   - Requires both trustProxyHeader and matching trustProxyPrefixes for r.RemoteAddr.
//     When trustProxyPrefixes is empty (default), forwarded headers are never trusted.
//   - Reads ALL header lines (r.Header.Values) and takes the RIGHTMOST non-empty hop
//     so multi-line X-Forwarded-For spoofing cannot bypass rate limits.
func (s *Server) clientIP(r *http.Request) string {
	remoteAddr, remoteOK := parseAddr(r.RemoteAddr)
	if hdr := strings.TrimSpace(s.trustProxyHeader); hdr != "" && remoteOK && s.isTrustedProxy(remoteAddr) {
		lines := r.Header.Values(hdr)
		isXFF := strings.EqualFold(hdr, "X-Forwarded-For")
		for i := len(lines) - 1; i >= 0; i-- {
			if isXFF {
				parts := strings.Split(lines[i], ",")
				for j := len(parts) - 1; j >= 0; j-- {
					if addr, ok := parseAddr(parts[j]); ok {
						return addr.String()
					}
				}
			} else if addr, ok := parseAddr(lines[i]); ok {
				return addr.String()
			}
		}
	}
	if remoteOK {
		return remoteAddr.String()
	}
	return "unknown"
}

func (s *Server) sweepExpiredIPHitsLocked(now time.Time) {
	cutoff := now.Add(-joinRateWindow)
	for k, hits := range s.join.ipRateHits {
		saveRateHits(s.join.ipRateHits, k, pruneWindow(hits, cutoff))
	}
	s.join.lastIPSweep = now
}

func (s *Server) pruneJoinStateLocked(now time.Time, force bool) {
	if !force && !s.join.lastPrune.IsZero() && now.Sub(s.join.lastPrune) < joinPruneInterval {
		return
	}
	cutoff := now.Add(-joinRateWindow)
	for k, hits := range s.join.linkRateHits {
		saveRateHits(s.join.linkRateHits, k, pruneWindow(hits, cutoff))
	}
	s.sweepExpiredIPHitsLocked(now)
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
	s.join.lastPrune = now
}

// checkIPQuotaLocked checks per-IP hourly quota and table capacity BEFORE join_id lookup.
// When the tracked IP table is at capacity (4096 active entries), unexpired and blocked IPs
// are never evicted; new IPs fail closed with 429 until existing windows naturally expire.
func (s *Server) checkIPQuotaLocked(remoteIP string, now time.Time) ([]time.Time, bool, string) {
	cutoff := now.Add(-joinRateWindow)
	rawHits, exists := s.join.ipRateHits[remoteIP]
	ipHits := pruneWindow(rawHits, cutoff)
	if len(ipHits) >= joinMaxPerIPPerHour {
		saveRateHits(s.join.ipRateHits, remoteIP, ipHits)
		return ipHits, false, "ip"
	}
	if exists && len(ipHits) == 0 {
		delete(s.join.ipRateHits, remoteIP)
		exists = false
	}
	if !exists && len(s.join.ipRateHits) >= maxTrackedJoinIPs {
		if s.join.lastIPSweep.IsZero() || now.Sub(s.join.lastIPSweep) >= joinPruneInterval {
			s.sweepExpiredIPHitsLocked(now)
		}
		if len(s.join.ipRateHits) >= maxTrackedJoinIPs {
			return nil, false, "ip_table_full"
		}
	}
	return ipHits, true, ""
}

func (s *Server) recordIPHitLocked(remoteIP string, ipHits []time.Time, now time.Time) {
	s.join.ipRateHits[remoteIP] = append(ipHits, now)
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
	s.join.mu.Lock()
	defer s.join.mu.Unlock()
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

func (s *Server) authorizeApprover(authHeader string) (deviceRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	caller, ok := s.authorizedDeviceLocked(authHeader)
	if !ok || caller.role() != deviceRoleApprover {
		return deviceRecord{}, false
	}
	return caller, true
}

func decodeOptionalJSON(r *http.Request, out *struct {
	Rotate bool `json:"rotate"`
}) error {
	if r.Body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxJoinLinkBodyBytes+1))
	if err != nil || len(raw) > maxJoinLinkBodyBytes {
		return io.ErrUnexpectedEOF
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}
