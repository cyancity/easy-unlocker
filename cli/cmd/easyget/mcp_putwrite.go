package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// credentials_write_file is the MCP form of `easyGet env --write-to`: permanent
// on-disk delivery always costs one fresh phone approval (delivery=file, no
// lease possible) and is reported to the disk-write audit after writing.

type mcpWriteFileResult struct {
	Status        string `json:"status"`
	TargetPath    string `json:"target_path"`
	AuditReported bool   `json:"audit_reported"`
}

func (h *easygetMCPHandler) callCredentialsWriteFile(ctx context.Context, arguments json.RawMessage) (mcpWriteFileResult, error) {
	item, field, targetPath, envKey, purpose, err := parseMCPWriteFileArguments(arguments)
	if err != nil {
		return mcpWriteFileResult{}, err
	}
	// The approval card shows Target; resolve it to the absolute path that
	// will really be written (symlinked parents followed) so the approver
	// never sees a relative or link path that lands somewhere else.
	requestedPath := targetPath
	targetPath, err = mcpResolveWritePath(requestedPath)
	if err != nil {
		return mcpWriteFileResult{}, err
	}
	req := protocol.Request{
		Item:      item,
		Mode:      protocol.ModeWrite,
		Purpose:   purpose,
		TTL:       h.ttl,
		Target:    targetPath,
		Requester: h.requester,
		Delivery:  protocol.DeliveryFile,
		Field:     field,
		LeaseTTL:  0,
	}
	value, resp, err := releaseWithResponseContext(ctx, h.settings, req)
	if err != nil {
		return mcpWriteFileResult{}, err
	}
	defer cli.ClearBytes(value)
	// The phone approval can take a while; if a parent directory was swapped
	// for a symlink meanwhile, the write would land somewhere other than the
	// approved path. Re-resolve and refuse on any difference.
	if again, rerr := mcpResolveWritePath(requestedPath); rerr != nil || again != targetPath {
		return mcpWriteFileResult{}, errors.New("credentials_write_file target path changed while waiting for approval; nothing was written")
	}
	if envKey != "" {
		if err := cli.WriteEnvKey(targetPath, envKey, value); err != nil {
			return mcpWriteFileResult{}, err
		}
	} else if err := cli.WriteSecret(targetPath, value); err != nil {
		return mcpWriteFileResult{}, err
	}
	auditReported := reportDiskWriteAuditResult(h.settings, resp.RequestID, targetPath, envKey)
	return mcpWriteFileResult{Status: "written", TargetPath: targetPath, AuditReported: auditReported}, nil
}

func parseMCPWriteFileArguments(raw json.RawMessage) (item, field, targetPath, envKey, purpose string, err error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", "", "", "", "", errors.New("credentials_write_file requires item, target_path and purpose")
	}
	fields, perr := protocol.ParseStrictJSONObject(raw, map[string]bool{
		"item": true, "field": true, "target_path": true, "env_key": true, "purpose": true,
	})
	if perr != nil {
		return "", "", "", "", "", errors.New("credentials_write_file arguments must be a strict object with only item/field/target_path/env_key/purpose")
	}
	get := func(key string, dst *string) error {
		value, present := fields[key]
		if !present {
			return nil
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, dst) != nil {
			return fmt.Errorf("credentials_write_file %s must be a string", key)
		}
		return nil
	}
	for key, dst := range map[string]*string{
		"item": &item, "field": &field, "target_path": &targetPath, "env_key": &envKey, "purpose": &purpose,
	} {
		if err := get(key, dst); err != nil {
			return "", "", "", "", "", err
		}
	}
	item = strings.TrimSpace(item)
	if item == "" || len(item) > 256 {
		return "", "", "", "", "", errors.New("credentials_write_file item is invalid")
	}
	field, err = resolveField(field)
	if err != nil {
		return "", "", "", "", "", err
	}
	targetPath = strings.TrimSpace(targetPath)
	if targetPath == "" || len(targetPath) > 1024 {
		return "", "", "", "", "", errors.New("credentials_write_file target_path is required")
	}
	envKey = strings.TrimSpace(envKey)
	if envKey != "" && protocol.ValidateEnvName(envKey) != nil {
		return "", "", "", "", "", errors.New("credentials_write_file env_key is invalid")
	}
	if len(purpose) > 1024 || strings.TrimSpace(purpose) == "" {
		return "", "", "", "", "", errors.New("credentials_write_file requires a purpose (shown on the phone)")
	}
	return item, field, targetPath, envKey, purpose, nil
}

// credentials_put is the MCP form of `easyGet put`. The schema deliberately
// has no value field: secrets enter only from a local file or an environment
// variable, exactly like the CLI. Stdin sources are not offered (the MCP
// stdio channel is the protocol transport).

type mcpPutResult struct {
	Status            string `json:"status"`
	Item              string `json:"item"`
	Field             string `json:"field"`
	Bytes             int    `json:"bytes"`
	SourceDeleted     bool   `json:"source_deleted"`
	IntakeFingerprint string `json:"intake_fingerprint,omitempty"`
	Warning           string `json:"warning,omitempty"`
}

func (h *easygetMCPHandler) callCredentialsPut(ctx context.Context, arguments json.RawMessage) (mcpPutResult, error) {
	input, sourcePath, deleteSource, err := parseMCPPutArguments(arguments)
	if err != nil {
		return mcpPutResult{}, err
	}
	var value []byte
	var sourceIdentity string
	var sourceFile *os.File
	if sourcePath != "" {
		value, sourceIdentity, sourceFile, err = readPutFileWithIdentity(sourcePath)
		if err != nil {
			return mcpPutResult{}, err
		}
		defer sourceFile.Close()
	} else {
		value, err = readPutEnv(input.envName)
		if err != nil {
			return mcpPutResult{}, err
		}
	}
	defer cli.ClearBytes(value)
	if !utf8.Valid(value) {
		return mcpPutResult{}, errors.New("credentials_put source must be valid UTF-8 (binary file credentials are not supported)")
	}
	if input.field == "" || input.field == "auto" {
		input.field = autoPutField(value)
	}
	if input.filename == "" && sourcePath != "" {
		input.filename = filepath.Base(sourcePath)
	}
	if input.contentType == "" && input.filename != "" {
		input.contentType = mime.TypeByExtension(strings.ToLower(filepath.Ext(input.filename)))
	}

	result, err := cli.SubmitPut(ctx, h.settings, h.configPath, cli.PutInput{
		Item: input.item, Aliases: input.aliases, Category: input.category,
		Field: input.field, Value: string(value), Filename: input.filename,
		ContentType: input.contentType, OnConflict: input.onConflict,
		Purpose: input.purpose, Requester: h.requester, TTL: h.ttl,
	})
	if err != nil {
		return mcpPutResult{}, err
	}
	out := mcpPutResult{
		Item:              input.item,
		Field:             input.field,
		Bytes:             len(value),
		IntakeFingerprint: result.IntakeFingerprint,
	}
	if result.Action == protocol.PutActionSkipped {
		out.Status = "skipped"
		if deleteSource {
			out.Warning = "skipped; source file not deleted"
		}
		return out, nil
	}
	if result.Action != protocol.PutActionAdded && result.Action != protocol.PutActionUpdated {
		return mcpPutResult{}, errors.New("批准端返回了未知入库动作")
	}
	out.Status = "stored"
	if err := updateItemsCacheAfterPut(h.configPath, input.item, input.aliases); err != nil {
		fmt.Fprintf(os.Stderr, "easyGet: 更新本机条目名缓存失败（%v）；不影响已完成的入库\n", err)
	}
	if deleteSource {
		if derr := deletePutSourceIfUnchanged(sourcePath, sourceFile, sourceIdentity, value); derr != nil {
			out.Warning = "stored, but best-effort source erase failed; remove the source manually"
			return out, nil
		}
		out.SourceDeleted = true
	}
	return out, nil
}

type mcpPutInput struct {
	item        string
	aliases     []string
	category    string
	field       string
	filename    string
	contentType string
	onConflict  string
	purpose     string
	envName     string
}

func parseMCPPutArguments(raw json.RawMessage) (mcpPutInput, string, bool, error) {
	var input mcpPutInput
	if len(raw) == 0 || string(raw) == "null" {
		return input, "", false, errors.New("credentials_put requires item, source and purpose")
	}
	fields, perr := protocol.ParseStrictJSONObject(raw, map[string]bool{
		"item": true, "source": true, "field": true, "aliases": true, "category": true,
		"filename": true, "content_type": true, "on_conflict": true, "delete_source": true, "purpose": true,
	})
	if perr != nil {
		return input, "", false, errors.New("credentials_put arguments must be a strict object with only item/source/field/aliases/category/filename/content_type/on_conflict/delete_source/purpose (there is deliberately no value field)")
	}
	getString := func(key string, dst *string) error {
		value, present := fields[key]
		if !present {
			return nil
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, dst) != nil {
			return fmt.Errorf("credentials_put %s must be a string", key)
		}
		return nil
	}
	for key, dst := range map[string]*string{
		"item": &input.item, "field": &input.field, "category": &input.category,
		"filename": &input.filename, "content_type": &input.contentType, "on_conflict": &input.onConflict, "purpose": &input.purpose,
	} {
		if err := getString(key, dst); err != nil {
			return input, "", false, err
		}
	}
	if value, present := fields["aliases"]; present {
		var aliases []string
		if err := json.Unmarshal(value, &aliases); err != nil || len(aliases) > 8 {
			return input, "", false, errors.New("credentials_put aliases must be an array of at most 8 strings")
		}
		for _, alias := range aliases {
			if strings.TrimSpace(alias) == "" || strings.Contains(alias, ",") {
				return input, "", false, errors.New("credentials_put alias is invalid")
			}
		}
		input.aliases = aliases
	}
	deleteSource := false
	if value, present := fields["delete_source"]; present {
		switch strings.TrimSpace(string(value)) {
		case "true":
			// MCP must never become a confused-deputy deleter of arbitrary
			// files: source removal stays a human/CLI decision.
			return input, "", false, errors.New("credentials_put delete_source is not available via MCP; remove the source yourself after a confirmed store")
		case "false":
		default:
			return input, "", false, errors.New("credentials_put delete_source must be a boolean")
		}
	}
	input.item = strings.TrimSpace(input.item)
	if input.item == "" || len(input.item) > 256 {
		return input, "", false, errors.New("credentials_put item is invalid")
	}
	if len(input.purpose) > 1024 || strings.TrimSpace(input.purpose) == "" {
		return input, "", false, errors.New("credentials_put requires a purpose (shown on the phone)")
	}
	input.onConflict = strings.ToLower(strings.TrimSpace(input.onConflict))
	if input.onConflict == "" {
		input.onConflict = protocol.PutConflictFail
	}
	switch input.onConflict {
	case protocol.PutConflictFail, protocol.PutConflictSkip, protocol.PutConflictOverwrite:
	default:
		return input, "", false, errors.New("credentials_put on_conflict must be fail, skip or overwrite")
	}
	input.field = strings.ToLower(strings.TrimSpace(input.field))
	if input.field != "" && input.field != "auto" {
		field, err := resolveField(input.field)
		if err != nil {
			return input, "", false, err
		}
		input.field = field
	}
	input.category = strings.ToLower(strings.TrimSpace(input.category))
	input.filename = strings.TrimSpace(input.filename)
	input.contentType = strings.TrimSpace(input.contentType)

	sourceRaw, ok := fields["source"]
	if !ok {
		return input, "", false, errors.New("credentials_put requires source {kind:\"file\",path} or {kind:\"env\",env_name}")
	}
	sourceFields, err := protocol.ParseStrictJSONObject(sourceRaw, map[string]bool{"kind": true, "path": true, "env_name": true})
	if err != nil {
		return input, "", false, errors.New("credentials_put source must be a strict object with only kind/path/env_name")
	}
	var kind, path, envName string
	for key, dst := range map[string]*string{"kind": &kind, "path": &path, "env_name": &envName} {
		value, present := sourceFields[key]
		if !present {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, dst) != nil {
			return input, "", false, fmt.Errorf("credentials_put source %s must be a string", key)
		}
	}
	switch strings.TrimSpace(kind) {
	case "file":
		path = strings.TrimSpace(path)
		if path == "" || len(path) > 1024 || envName != "" {
			return input, "", false, errors.New("credentials_put source kind=file requires only path")
		}
		confined, cerr := mcpPutConfinedPath(path)
		if cerr != nil {
			return input, "", false, cerr
		}
		return input, confined, deleteSource, nil
	case "env":
		envName = strings.TrimSpace(envName)
		if envName == "" || path != "" || protocol.ValidateEnvName(envName) != nil {
			return input, "", false, errors.New("credentials_put source kind=env requires only a valid env_name")
		}
		if !strings.HasPrefix(envName, "EU_MCP_") {
			return input, "", false, errors.New("credentials_put env sources must use the EU_MCP_ prefix (no reading arbitrary MCP-process environment variables)")
		}
		input.envName = envName
		return input, "", false, nil
	default:
		return input, "", false, errors.New("credentials_put source kind must be \"file\" or \"env\"")
	}
}

// mcpPutConfinedPath restricts file sources to the MCP working directory
// (symlinks resolved on the directory), so credentials_put cannot be used as
// a confused deputy to read arbitrary files outside the agent's workspace.
func mcpPutConfinedPath(path string) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", errors.New("credentials_put cannot resolve the working directory")
	}
	evalCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		evalCwd = cwd
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("credentials_put source path is invalid")
	}
	evalDir, err := filepath.EvalSymlinks(filepath.Dir(absPath))
	if err != nil {
		return "", errors.New("credentials_put source directory cannot be resolved")
	}
	resolved := filepath.Join(evalDir, filepath.Base(absPath))
	rel, err := filepath.Rel(evalCwd, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("credentials_put file source must be inside the MCP working directory")
	}
	return resolved, nil
}

func mcpCredentialsWriteFileTool() cli.MCPTool {
	return cli.MCPTool{
		Name: "credentials_write_file",
		Description: "Write a credential to a local file (whole file, or one key of a .env file). Always costs one fresh phone approval (delivery=file, leases are impossible for on-disk delivery) and is reported to the disk-write audit. The value is never returned.",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"item", "target_path", "purpose"},
			"properties": map[string]any{
				"item":        map[string]any{"type": "string"},
				"field":       map[string]any{"type": "string", "enum": []string{"password", "note"}},
				"target_path": map[string]any{"type": "string"},
				"env_key":     map[string]any{"type": "string", "description": "When set, atomically update only this key in the target .env file."},
				"purpose":     map[string]any{"type": "string"},
			},
		},
	}
}

func mcpCredentialsPutTool() cli.MCPTool {
	return cli.MCPTool{
		Name: "credentials_put",
		Description: "Store a credential into the vault (new items auto-add with a phone audit push; overwrites need phone biometric approval). " +
			"There is deliberately no value field: the secret is read from a file inside the MCP working directory or an EU_MCP_-prefixed environment variable only, and MCP never deletes the source. Brand-new items never need approval; on_conflict defaults to fail.",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"item", "source", "purpose"},
			"properties": map[string]any{
				"item": map[string]any{"type": "string"},
				"source": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"kind"},
					"properties": map[string]any{
						"kind":     map[string]any{"type": "string", "enum": []string{"file", "env"}},
						"path":     map[string]any{"type": "string"},
						"env_name": map[string]any{"type": "string"},
					},
				},
				"field":         map[string]any{"type": "string", "enum": []string{"auto", "password", "note"}},
				"aliases":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"category":      map[string]any{"type": "string"},
				"filename":      map[string]any{"type": "string"},
				"content_type":  map[string]any{"type": "string"},
				"on_conflict":   map[string]any{"type": "string", "enum": []string{"fail", "skip", "overwrite"}},
				"delete_source": map[string]any{"type": "boolean", "description": "Must be false/absent via MCP: source deletion is never performed by credentials_put."},
				"purpose":       map[string]any{"type": "string"},
			},
		},
	}
}

// mcpResolveWritePath returns the absolute target with every existing parent
// directory's symlinks resolved. Missing trailing directories are kept as
// given under the nearest existing (resolved) ancestor.
func mcpResolveWritePath(target string) (string, error) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", errors.New("credentials_write_file target_path is invalid")
	}
	dir, base := filepath.Dir(abs), filepath.Base(abs)
	var rest []string
	for {
		resolved, rerr := filepath.EvalSymlinks(dir)
		if rerr == nil {
			parts := append([]string{resolved}, rest...)
			return filepath.Join(append(parts, base)...), nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("credentials_write_file target directory cannot be resolved")
		}
		rest = append([]string{filepath.Base(dir)}, rest...)
		dir = parent
	}
}
