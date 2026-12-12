package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// credentials_request never returns secret values. It resolves each requested
// item (local revocable lease first, phone approval for the rest) and returns
// short-lived opaque handles. Lease-backed handles keep no plaintext in the
// MCP process: credentials_exec re-unlocks at use time. Approval-backed
// handles hold the value in memory only, for this MCP session, single-use.

const mcpHandleTTL = 5 * time.Minute

type mcpItemRequest struct {
	Item  string `json:"item"`
	Field string `json:"field,omitempty"`
	Env   string `json:"env,omitempty"`
}

type mcpHandle struct {
	Ref          string
	Item         string
	Field        string
	Env          string
	Source       string // "lease" | "approved"
	LeaseID      string
	ScopeDir     string
	ExpiresAt    time.Time
	AllowedTools []string // tools permitted to consume this handle
	value        []byte   // approved-only, in-memory, cleared on consume/expiry
	resolvedAt   time.Time
}

const mcpMaxOutstandingHandles = 64

type mcpHandleInfo struct {
	Ref       string `json:"ref"`
	Item      string `json:"item"`
	Field     string `json:"field,omitempty"`
	Env       string `json:"env,omitempty"`
	Source    string `json:"source"`
	ExpiresAt string `json:"expires_at"`
	LeaseID   string `json:"lease_id,omitempty"`
}

type mcpRequestResult struct {
	Handles []mcpHandleInfo `json:"handles"`
}

type mcpResolved struct {
	req       mcpItemRequest
	value     []byte // owned by caller
	source    string
	leaseID   string
	expiresAt time.Time
}

func (h *easygetMCPHandler) initHandlesLocked() {
	if h.handles == nil {
		h.handles = map[string]*mcpHandle{}
	}
}

func (h *easygetMCPHandler) pruneHandlesLocked(now time.Time) {
	for ref, handle := range h.handles {
		if now.After(handle.ExpiresAt) {
			cli.ClearBytes(handle.value)
			delete(h.handles, ref)
		}
	}
}

func newMCPHandleRef() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", errors.New("无法生成凭据引用句柄")
	}
	return "eu_ref_" + hex.EncodeToString(buf), nil
}

// pruneHandles drops expired handles; called on every tool entry so
// approved plaintext does not linger past its TTL between calls.
func (h *easygetMCPHandler) pruneHandles() {
	h.handleMu.Lock()
	defer h.handleMu.Unlock()
	h.initHandlesLocked()
	h.pruneHandlesLocked(time.Now())
}

// takeHandleFor consumes a handle exactly once, only for an allowed tool.
func (h *easygetMCPHandler) takeHandleFor(ref, tool string) (*mcpHandle, bool) {
	h.handleMu.Lock()
	defer h.handleMu.Unlock()
	h.initHandlesLocked()
	h.pruneHandlesLocked(time.Now())
	handle, ok := h.handles[ref]
	if !ok {
		return nil, false
	}
	allowed := false
	for _, name := range handle.AllowedTools {
		if name == tool {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, false
	}
	delete(h.handles, ref)
	return handle, true
}

func parseMCPLeaseArg(raw json.RawMessage, present bool, settingsTTL int) (int, error) {
	if !present {
		return settingsTTL, nil
	}
	var lease string
	if err := json.Unmarshal(raw, &lease); err != nil {
		return 0, errors.New("lease must be a duration string like \"30d\" or \"0\"")
	}
	return cli.ParseLeaseDurationWithMode(lease, protocol.LeaseModeRevocable)
}

func parseMCPRequestArguments(raw json.RawMessage) ([]mcpItemRequest, string, string, bool, json.RawMessage, error) {
	var purpose, scopeDir string
	var leaseRaw json.RawMessage
	leasePresent := false
	if len(raw) == 0 || string(raw) == "null" {
		return nil, "", "", false, nil, errors.New("credentials_request requires items and purpose")
	}
	fields, err := protocol.ParseStrictJSONObject(raw, map[string]bool{
		"items": true, "purpose": true, "lease": true, "scope_dir": true,
	})
	if err != nil {
		return nil, "", "", false, nil, errors.New("credentials_request arguments must be a strict object with only items/purpose/lease/scope_dir")
	}
	itemsRaw, ok := fields["items"]
	if !ok {
		return nil, "", "", false, nil, errors.New("credentials_request requires items")
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(itemsRaw, &rawItems); err != nil || len(rawItems) == 0 || len(rawItems) > 16 {
		return nil, "", "", false, nil, errors.New("credentials_request items must be an array of 1..16 objects")
	}
	items := make([]mcpItemRequest, 0, len(rawItems))
	for _, rawItem := range rawItems {
		itemFields, err := protocol.ParseStrictJSONObject(rawItem, map[string]bool{"item": true, "field": true, "env": true})
		if err != nil {
			return nil, "", "", false, nil, errors.New("credentials_request items entries must be strict objects with only item/field/env (no value field)")
		}
		var it mcpItemRequest
		for key, dst := range map[string]*string{"item": &it.Item, "field": &it.Field, "env": &it.Env} {
			value, present := itemFields[key]
			if !present {
				continue
			}
			if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, dst) != nil {
				return nil, "", "", false, nil, fmt.Errorf("credentials_request items %s must be a string", key)
			}
		}
		it.Item = strings.TrimSpace(it.Item)
		if it.Item == "" || len(it.Item) > 256 || strings.IndexFunc(it.Item, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, "", "", false, nil, errors.New("credentials_request item name is invalid")
		}
		field, err := resolveField(it.Field)
		if err != nil {
			return nil, "", "", false, nil, err
		}
		it.Field = field
		if strings.TrimSpace(it.Env) != "" && protocol.ValidateEnvName(strings.TrimSpace(it.Env)) != nil {
			return nil, "", "", false, nil, errors.New("credentials_request env name is invalid")
		}
		items = append(items, it)
	}
	if value, present := fields["purpose"]; present {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &purpose) != nil {
			return nil, "", "", false, nil, errors.New("credentials_request purpose must be a string")
		}
	}
	if len(purpose) > 1024 || strings.TrimSpace(purpose) == "" {
		return nil, "", "", false, nil, errors.New("credentials_request requires a purpose (shown on the phone)")
	}
	if value, present := fields["scope_dir"]; present {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &scopeDir) != nil {
			return nil, "", "", false, nil, errors.New("credentials_request scope_dir must be a string")
		}
		if len(scopeDir) > 1024 {
			return nil, "", "", false, nil, errors.New("credentials_request scope_dir is too long")
		}
	}
	if value, present := fields["lease"]; present {
		leasePresent = true
		leaseRaw = value
	}
	return items, purpose, scopeDir, leasePresent, leaseRaw, nil
}

func (h *easygetMCPHandler) callCredentialsRequest(ctx context.Context, arguments json.RawMessage) (mcpRequestResult, error) {
	items, purpose, scopeDir, leasePresent, leaseRaw, err := parseMCPRequestArguments(arguments)
	if err != nil {
		return mcpRequestResult{}, err
	}
	leaseTTL, err := parseMCPLeaseArg(leaseRaw, leasePresent, h.settings.LeaseTTL)
	if err != nil {
		return mcpRequestResult{}, err
	}
	if scopeDir == "" {
		scopeDir, _ = os.Getwd()
	}
	// The approver must see the exec threat model on the card itself, not
	// only in agent-facing tool docs: prefix every MCP approval purpose.
	purpose = "MCP request（批准后凭据将交给后续 exec 命令在本机执行，无沙箱；脱敏只防意外回显）: " + purpose
	resolved, err := h.resolveMCPItems(ctx, items, purpose, leaseTTL, scopeDir, "")
	if err != nil {
		clearResolved(resolved)
		return mcpRequestResult{}, err
	}

	now := time.Now()
	result := mcpRequestResult{Handles: make([]mcpHandleInfo, 0, len(resolved))}
	h.handleMu.Lock()
	defer h.handleMu.Unlock()
	h.initHandlesLocked()
	h.pruneHandlesLocked(now)
	if len(h.handles)+len(resolved) > mcpMaxOutstandingHandles {
		clearResolved(resolved)
		return mcpRequestResult{}, errors.New("too many outstanding credential handles (request fewer, or consume/expire existing ones first)")
	}
	for _, r := range resolved {
		ref, err := newMCPHandleRef()
		if err != nil {
			clearResolved(resolved)
			return mcpRequestResult{}, err
		}
		handle := &mcpHandle{
			Ref:          ref,
			Item:         r.req.Item,
			Field:        r.req.Field,
			Env:          r.req.Env,
			Source:       r.source,
			LeaseID:      r.leaseID,
			ScopeDir:     scopeDir,
			ExpiresAt:    now.Add(mcpHandleTTL),
			AllowedTools: []string{"credentials_exec"},
			resolvedAt:   now,
		}
		if r.source == "lease" {
			// Never retain lease plaintext in the MCP process; exec re-unlocks.
			cli.ClearBytes(r.value)
		} else {
			handle.value = r.value
		}
		h.handles[ref] = handle
		result.Handles = append(result.Handles, mcpHandleInfo{
			Ref:       ref,
			Item:      handle.Item,
			Field:     handle.Field,
			Env:       handle.Env,
			Source:    handle.Source,
			ExpiresAt: handle.ExpiresAt.UTC().Format(time.RFC3339),
			LeaseID:   handle.LeaseID,
		})
	}
	return result, nil
}

func clearResolved(resolved []mcpResolved) {
	for i := range resolved {
		cli.ClearBytes(resolved[i].value)
	}
}

// resolveMCPItems mirrors the env/run resolution order: local revocable lease,
// legacy memory-agent cache, then one bundle approval for everything missing.
func (h *easygetMCPHandler) resolveMCPItems(ctx context.Context, items []mcpItemRequest, purpose string, leaseTTL int, scopeDir string, commandDisplay string) ([]mcpResolved, error) {
	resolved := make([]mcpResolved, len(items))
	for i, it := range items {
		resolved[i].req = it
	}
	var missing []int
	for i, it := range items {
		if rec, found, ferr := cli.NewLeaseStore(h.configPath).Find(
			cli.LeaseScopeID(h.settings.BrokerURL, h.settings.PairingToken),
			protocol.DeliveryEphemeral, it.Item, it.Field, scopeDir,
		); ferr == nil && found {
			resolved[i].leaseID = rec.ID
			if exp, perr := time.Parse(time.RFC3339, rec.ExpiresAt); perr == nil {
				resolved[i].expiresAt = exp
			}
		}
		unlocked, hit, uerr := tryUnlockRevocableLease(h.settings, h.configPath, protocol.DeliveryEphemeral, it.Item, it.Field, scopeDir, purpose)
		if uerr != nil {
			clearResolved(resolved)
			return nil, uerr
		}
		if hit {
			resolved[i].value = unlocked
			resolved[i].source = "lease"
			continue
		}
		missing = append(missing, i)
	}
	if len(missing) == 0 {
		return resolved, nil
	}
	agent := cli.NewAgentClientWithScope(h.configPath, h.settings.BrokerURL, h.settings.PairingToken)
	queries := make([]cli.LeaseQuery, 0, len(missing))
	for _, i := range missing {
		queries = append(queries, cli.LeaseQuery{Env: mcpPlaceholderEnv(i), Item: items[i].Item, Field: items[i].Field})
	}
	if cached, cerr := agent.Get(queries, scopeDir); cerr == nil {
		for _, i := range missing {
			if hitVal, ok := cached[mcpPlaceholderEnv(i)]; ok {
				resolved[i].value = []byte(hitVal)
				resolved[i].source = "lease"
			}
		}
	}
	missing = missing[:0]
	for i := range resolved {
		if resolved[i].source == "" {
			missing = append(missing, i)
		}
	}
	if len(missing) == 0 {
		return resolved, nil
	}

	bundleItems := make([]protocol.BundleItem, 0, len(missing))
	for _, i := range missing {
		bundleItems = append(bundleItems, protocol.BundleItem{
			Env:   mcpPlaceholderEnv(i),
			Item:  items[i].Item,
			Field: items[i].Field,
		})
	}
	req := protocol.Request{
		Item:           protocol.ReservedBundleItem,
		Mode:           protocol.ModeWrite,
		Purpose:        purpose,
		TTL:            h.ttl,
		Requester:      h.requester,
		Delivery:       protocol.DeliveryEphemeral,
		Items:          bundleItems,
		LeaseTTL:       leaseTTL,
		CommandDisplay: commandDisplay,
	}
	if leaseTTL > 0 {
		req.LeaseMode = protocol.LeaseModeRevocable
	}
	raw, resp, err := releaseWithResponseContext(ctx, h.settings, req)
	if err != nil {
		clearResolved(resolved)
		return nil, err
	}
	defer cli.ClearBytes(raw)
	bundle, err := protocol.DecodeBundlePayload(raw, leaseTTL)
	if err != nil {
		clearResolved(resolved)
		return nil, fmt.Errorf("手机回的载荷不是合法的批量载荷（%v）：已丢弃，没有落盘也没有打印", err)
	}
	byEnv := make(map[string]protocol.BundlePayloadItem, len(bundle.Items))
	for _, bi := range bundle.Items {
		byEnv[bi.Env] = bi
	}
	var entries []revocableSaveEntry
	for _, i := range missing {
		bi, ok := byEnv[mcpPlaceholderEnv(i)]
		if !ok {
			clearResolved(resolved)
			return nil, fmt.Errorf("手机未放行条目 %s，已取消", items[i].Item)
		}
		resolved[i].value = []byte(bi.Value)
		resolved[i].source = "approved"
		resolved[i].leaseID = bi.LeaseID
		entries = append(entries, revocableSaveEntry{
			Env:            mcpPlaceholderEnv(i),
			Item:           items[i].Item,
			RequestedField: items[i].Field,
			ReleasedField:  bi.Field,
			LeaseID:        bi.LeaseID,
			Value:          bi.Value,
		})
	}
	if bundle.LeaseTTL > 0 && len(entries) > 0 {
		legacy := saveRevocableLeases(h.settings, h.configPath, protocol.DeliveryEphemeral, scopeDir, bundle.LeaseTTL, resp.Leases, entries)
		if len(legacy) > 0 {
			_, _, _ = agent.EnsureAndPut(h.configPath, legacy, bundle.LeaseTTL, h.requester, scopeDir)
		}
	}
	return resolved, nil
}

func mcpPlaceholderEnv(index int) string {
	return "EU_MCP_" + strconv.Itoa(index)
}
