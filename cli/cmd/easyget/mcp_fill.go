package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// credentials_fill mirrors `easyGet fill`: the secret is fetched by phone
// approval and handed only to the loopback fill bridge; the MCP result is the
// fill whitelist metadata and never contains the value.

func (h *easygetMCPHandler) callCredentialsFill(ctx context.Context, arguments json.RawMessage) (cli.FillResult, error) {
	item, origin, frameOrigin, selector, submitSelector, spaceID, pageLabel, purpose, field, allowNonPassword, allowOTP, egoServerName, err := parseMCPFillArguments(arguments)
	if err != nil {
		return cli.FillResult{}, err
	}
	opts := cli.FillOptions{
		Item:             item,
		Purpose:          purpose,
		TTL:              h.ttl,
		Requester:        h.requester,
		Field:            field,
		Origin:           origin,
		FrameOrigin:      frameOrigin,
		Selector:         selector,
		SubmitSelector:   submitSelector,
		SpaceID:          spaceID,
		PageLabel:        pageLabel,
		EgoServerName:    egoServerName,
		AllowNonPassword: allowNonPassword,
		AllowOTP:         allowOTP,
		CommandRunner:    h.fillRunner,
	}
	fetcher := func(fetchCtx context.Context, req protocol.Request) ([]byte, error) {
		payload, _, ferr := releaseWithResponseContext(fetchCtx, h.settings, req)
		return payload, ferr
	}
	return cli.Fill(ctx, opts, fetcher)
}

func parseMCPFillArguments(raw json.RawMessage) (item, origin, frameOrigin, selector, submitSelector, spaceID, pageLabel, purpose, field, egoServerName string, allowNonPassword, allowOTP bool, err error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", "", "", "", "", "", "", "", "", "", false, false, errors.New("credentials_fill requires item, origin, selector, space_id and purpose")
	}
	fields, perr := protocol.ParseStrictJSONObject(raw, map[string]bool{
		"item": true, "origin": true, "frame_origin": true, "selector": true,
		"submit_selector": true, "space_id": true, "page_label": true, "purpose": true,
		"field": true, "allow_non_password": true, "allow_otp": true, "ego_server_name": true,
	})
	if perr != nil {
		return "", "", "", "", "", "", "", "", "", "", false, false, errors.New("credentials_fill arguments must be a strict object (item/origin/frame_origin/selector/submit_selector/space_id/page_label/purpose/field/allow_non_password/allow_otp/ego_server_name)")
	}
	getString := func(key string, dst *string) error {
		value, present := fields[key]
		if !present {
			return nil
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, dst) != nil {
			return fmt.Errorf("credentials_fill %s must be a string", key)
		}
		return nil
	}
	for key, dst := range map[string]*string{
		"item": &item, "origin": &origin, "frame_origin": &frameOrigin, "selector": &selector,
		"submit_selector": &submitSelector, "space_id": &spaceID, "page_label": &pageLabel,
		"purpose": &purpose, "field": &field, "ego_server_name": &egoServerName,
	} {
		if err := getString(key, dst); err != nil {
			return "", "", "", "", "", "", "", "", "", "", false, false, err
		}
	}
	getBool := func(key string, dst *bool) error {
		value, present := fields[key]
		if !present {
			return nil
		}
		switch strings.TrimSpace(string(value)) {
		case "true":
			*dst = true
		case "false":
		default:
			return fmt.Errorf("credentials_fill %s must be a boolean", key)
		}
		return nil
	}
	if err := getBool("allow_non_password", &allowNonPassword); err != nil {
		return "", "", "", "", "", "", "", "", "", "", false, false, err
	}
	if err := getBool("allow_otp", &allowOTP); err != nil {
		return "", "", "", "", "", "", "", "", "", "", false, false, err
	}
	item = strings.TrimSpace(item)
	if item == "" || len(item) > 256 {
		return "", "", "", "", "", "", "", "", "", "", false, false, errors.New("credentials_fill item is invalid")
	}
	if strings.TrimSpace(origin) == "" || strings.TrimSpace(selector) == "" || strings.TrimSpace(spaceID) == "" {
		return "", "", "", "", "", "", "", "", "", "", false, false, errors.New("credentials_fill requires origin, selector and space_id")
	}
	if len(purpose) > 1024 || strings.TrimSpace(purpose) == "" {
		return "", "", "", "", "", "", "", "", "", "", false, false, errors.New("credentials_fill requires a purpose (shown on the phone)")
	}
	field, err = resolveField(field)
	if err != nil {
		return "", "", "", "", "", "", "", "", "", "", false, false, err
	}
	if strings.TrimSpace(pageLabel) == "" {
		pageLabel = "p1"
	}
	return item, origin, frameOrigin, selector, submitSelector, spaceID, pageLabel, purpose, field, egoServerName, allowNonPassword, allowOTP, nil
}

func mcpCredentialsFillTool() cli.MCPTool {
	return cli.MCPTool{
		Name: "credentials_fill",
		Description: "Fill a credential directly into an already-open Ego Lite page (the agent navigates first; only password/2FA/captcha/payment and system-dialog hard blocks go to the human). " +
			"The secret travels only over the one-time loopback bridge; the result is whitelist metadata and never contains the value.",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"item", "origin", "selector", "space_id", "purpose"},
			"properties": map[string]any{
				"item":            map[string]any{"type": "string"},
				"origin":          map[string]any{"type": "string", "description": "Exact page origin, scheme://host[:port]."},
				"frame_origin":    map[string]any{"type": "string"},
				"selector":        map[string]any{"type": "string", "description": "CSS selector matching exactly one visible editable control."},
				"submit_selector": map[string]any{"type": "string"},
				"space_id":        map[string]any{"type": "string", "description": "Ego Lite task space ID (agent-owned)."},
				"page_label":      map[string]any{"type": "string"},
				"purpose":         map[string]any{"type": "string"},
				"field":           map[string]any{"type": "string", "enum": []string{"password", "note"}},
				"allow_non_password": map[string]any{"type": "boolean"},
				"allow_otp":       map[string]any{"type": "boolean"},
				"ego_server_name": map[string]any{"type": "string"},
			},
		},
	}
}
