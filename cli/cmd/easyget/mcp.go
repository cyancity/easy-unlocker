package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const mcpListStaleAfter = 24 * time.Hour

type easygetMCPHandler struct {
	settings   cli.Settings
	configPath string
	requester  string
	ttl        int

	handleMu   sync.Mutex
	handles    map[string]*mcpHandle
	fillRunner cli.FillCommandRunner // nil = real ego-browser runner (tests inject a fake)
}

func runMCP(settings cli.Settings, configPath string, args []string) error {
	flags := newCommonFlags("easyGet mcp", settings)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if len(flags.Args()) != 0 {
		return errors.New("easyGet mcp 不接受位置参数")
	}
	flags.applyTo(&settings)
	handler := &easygetMCPHandler{
		settings:   settings,
		configPath: configPath,
		requester:  flags.requester,
		ttl:        flags.ttl,
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.ServeMCP(sigCtx, os.Stdin, os.Stdout, handler, "easyGet", version)
}

func (h *easygetMCPHandler) Tools() []cli.MCPTool {
	return []cli.MCPTool{
		mcpCredentialsListTool(),
		mcpCredentialsRequestTool(),
		mcpCredentialsExecTool(),
		mcpCredentialsWriteFileTool(),
		mcpCredentialsPutTool(),
		mcpCredentialsFillTool(),
	}
}

func mcpCredentialsListTool() cli.MCPTool {
	return cli.MCPTool{
		Name: "credentials_list",
		Description: "List vault item names, aliases, and active local revocable lease metadata. " +
			"This never returns secret values. Set refresh=true only when the cache may be stale; refreshing asks the phone for one approval.",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"refresh": map[string]any{
					"type":        "boolean",
					"description": "Ask the phone for a fresh item-name list before answering (costs one approval).",
				},
				"purpose": map[string]any{
					"type":        "string",
					"description": "Optional reason shown on the phone when refresh=true.",
				},
			},
		},
	}
}

func mcpCredentialsRequestTool() cli.MCPTool {
	return cli.MCPTool{
		Name: "credentials_request",
		Description: "Resolve vault credentials (local lease first, phone approval for the rest) and return short-lived opaque handles. " +
			"This never returns secret values; pass handles to credentials_exec. Purpose is required and shown on the phone for approvals.",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"items", "purpose"},
			"properties": map[string]any{
				"items": map[string]any{
					"type":        "array",
					"description": "Credentials to resolve (1..16). Each entry: item (required), field (password|note, optional), env (suggested env var name for later exec, optional). No value field exists.",
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"item"},
						"properties": map[string]any{
							"item":  map[string]any{"type": "string"},
							"field": map[string]any{"type": "string", "enum": []string{"password", "note"}},
							"env":   map[string]any{"type": "string"},
						},
					},
				},
				"purpose":   map[string]any{"type": "string", "description": "Reason shown on the phone when approval is needed."},
				"lease":     map[string]any{"type": "string", "description": "Revocable lease duration for approvals, e.g. \"30d\", \"2h\", or \"0\" for once-only. Default: machine config."},
				"scope_dir": map[string]any{"type": "string", "description": "Directory scope for local leases. Default: MCP process working directory."},
			},
		},
	}
}

func (h *easygetMCPHandler) CallTool(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	h.pruneHandles()
	switch name {
	case "credentials_list":
		return h.callCredentialsList(ctx, arguments)
	case "credentials_request":
		return h.callCredentialsRequest(ctx, arguments)
	case "credentials_exec":
		return h.callCredentialsExec(ctx, arguments)
	case "credentials_write_file":
		return h.callCredentialsWriteFile(ctx, arguments)
	case "credentials_put":
		return h.callCredentialsPut(ctx, arguments)
	case "credentials_fill":
		return h.callCredentialsFill(ctx, arguments)
	default:
		return nil, errors.New("unknown tool")
	}
}

type mcpListItem struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases,omitempty"`
}

type mcpLease struct {
	ID               string `json:"id"`
	Item             string `json:"item"`
	RequestedField   string `json:"requested_field,omitempty"`
	Field            string `json:"field,omitempty"`
	ScopeDir         string `json:"scope_dir,omitempty"`
	ExpiresAt        string `json:"expires_at"`
	RemainingSeconds int    `json:"remaining_seconds"`
}

type mcpListResult struct {
	Items           []mcpListItem `json:"items"`
	FetchedAt       string        `json:"fetched_at,omitempty"`
	CacheMissing    bool          `json:"cache_missing,omitempty"`
	CacheAgeSeconds int           `json:"cache_age_seconds,omitempty"`
	Stale           bool          `json:"stale"`
	Refreshed       bool          `json:"refreshed"`
	ActiveLeases    []mcpLease    `json:"active_leases"`
}

func (h *easygetMCPHandler) callCredentialsList(ctx context.Context, arguments json.RawMessage) (mcpListResult, error) {
	refresh, purpose, err := parseMCPListArguments(arguments)
	if err != nil {
		return mcpListResult{}, err
	}
	cachePath := cli.ItemsCachePath(h.configPath)
	refreshed := false
	if refresh {
		if strings.TrimSpace(purpose) == "" {
			purpose = listPurpose
		}
		if err := h.refreshItemsCache(ctx, cachePath, purpose); err != nil {
			return mcpListResult{}, err
		}
		refreshed = true
	}
	result := mcpListResult{Items: []mcpListItem{}, ActiveLeases: []mcpLease{}, Refreshed: refreshed}
	list, err := cli.LoadItems(cachePath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		result.CacheMissing = true
		result.Stale = true
	case err != nil:
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			return mcpListResult{}, errors.New("读取本机条目名缓存失败")
		}
		return mcpListResult{}, err
	default:
		result.FetchedAt = list.FetchedAt
		for _, entry := range list.Items {
			result.Items = append(result.Items, mcpListItem{Name: entry.Name, Aliases: entry.Aliases})
		}
		if fetched, perr := time.Parse(time.RFC3339, list.FetchedAt); perr == nil {
			age := time.Since(fetched)
			if age >= 0 {
				result.CacheAgeSeconds = int(age.Seconds())
				result.Stale = age > mcpListStaleAfter
			} else {
				result.Stale = true
			}
		} else {
			result.Stale = true
		}
	}
	scope := cli.LeaseScopeID(h.settings.BrokerURL, h.settings.PairingToken)
	leases, err := cli.NewLeaseStore(h.configPath).List(scope)
	if err != nil {
		return mcpListResult{}, errors.New("读取本机租约列表失败")
	}
	for _, lease := range leases {
		result.ActiveLeases = append(result.ActiveLeases, mcpLease{
			ID:               lease.ID,
			Item:             lease.Item,
			RequestedField:   lease.RequestedField,
			Field:            lease.Field,
			ScopeDir:         lease.ScopeDir,
			ExpiresAt:        lease.ExpiresAt,
			RemainingSeconds: lease.RemainingSeconds,
		})
	}
	return result, nil
}

func (h *easygetMCPHandler) refreshItemsCache(ctx context.Context, cachePath, purpose string) error {
	settings := h.settings
	request := protocol.Request{
		Item:      cli.ReservedListItem,
		Mode:      protocol.ModeWrite,
		Purpose:   purpose,
		TTL:       h.ttl,
		Requester: h.requester,
		Delivery:  protocol.DeliveryEphemeral,
	}
	payload, _, err := releaseWithResponseContext(ctx, settings, request)
	if err != nil {
		return err
	}
	defer cli.ClearBytes(payload)
	list, err := cli.ParseItemList(payload)
	if err != nil {
		return fmt.Errorf("手机回的载荷不像是条目名名单（%v）：已丢弃，没有落盘也没有返回", err)
	}
	list.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	return cli.SaveItems(cachePath, list)
}

func parseMCPListArguments(raw json.RawMessage) (bool, string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return false, "", nil
	}
	fields, err := protocol.ParseStrictJSONObject(raw, map[string]bool{"refresh": true, "purpose": true})
	if err != nil {
		return false, "", errors.New("credentials_list arguments must be a strict object with only refresh/purpose")
	}
	refresh := false
	if value, ok := fields["refresh"]; ok {
		switch strings.TrimSpace(string(value)) {
		case "true":
			refresh = true
		case "false":
		default:
			return false, "", errors.New("credentials_list refresh must be a boolean")
		}
	}
	purpose := ""
	if value, ok := fields["purpose"]; ok {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return false, "", errors.New("credentials_list purpose must be a string")
		}
		if err := json.Unmarshal(value, &purpose); err != nil {
			return false, "", errors.New("credentials_list purpose must be a string")
		}
		if len(purpose) > 1024 {
			return false, "", errors.New("credentials_list purpose is too long")
		}
	}
	return refresh, purpose, nil
}
