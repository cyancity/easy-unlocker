package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// credentials_exec runs an argv array directly (never through a shell) with
// credentials injected as environment variables or private-tempdir file
// mounts, captures bounded output, redacts every injected secret (and its
// common encodings) from that output, and returns only exit status + the
// redacted output.
//
// Threat model (read before approving): the agent chooses argv and the child
// can read its own environment/files, so approving an exec with a credential
// is approving that the command may access that credential. The command ban
// list (shells, env/printenv, cat/base64/...) and output redaction only
// reduce accidental leakage into transcripts; they cannot stop a determined
// command from encoding, splitting, writing out, or networking the secret
// away. There is no sandbox. Only inject credentials into commands whose
// behavior the approver trusts; the phone approval shows the purpose.

const (
	mcpExecDefaultTimeoutSeconds = 300
	mcpExecMaxTimeoutSeconds     = 3600
	mcpExecMaxOutputBytes        = 1 << 20
	mcpExecMaxArgv               = 128
	mcpExecMaxArgBytes           = 8192
)

var mcpExecBannedCommands = map[string]bool{
	// shells
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ash": true,
	"cmd": true, "powershell": true, "pwsh": true,
	// direct value dumpers
	"env": true, "printenv": true, "set": true, "export": true,
	"cat": true, "head": true, "tail": true, "less": true, "more": true,
	"base64": true, "xxd": true, "od": true, "hexdump": true, "strings": true,
}

type mcpExecBinding struct {
	Ref           string `json:"ref,omitempty"`
	Item          string `json:"item,omitempty"`
	Field         string `json:"field,omitempty"`
	Env           string `json:"env,omitempty"`
	MountFilename string `json:"mount_filename,omitempty"`
}

type mcpExecResult struct {
	ExitCode       int    `json:"exit_code"`
	Stdout         string `json:"stdout"`
	Stderr         string `json:"stderr"`
	Truncated      bool   `json:"truncated"`
	RedactedCount  int    `json:"redacted_count"`
	LeaseUsed      bool   `json:"lease_used"`
	TimedOut       bool   `json:"timed_out,omitempty"`
}

// mcpExecInheritedEnvKeys is the exact allowlist of parent variables a child
// may inherit (matched case-insensitively). Everything else from the MCP
// process environment (cloud credentials, tokens, proxy secrets) is withheld;
// injected credential variables are added on top.
var mcpExecInheritedEnvKeys = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TERM": true, "TZ": true,
	"TMPDIR": true, "TMP": true, "TEMP": true,
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "PATHEXT": true,
	"COMSPEC": true, "USERPROFILE": true, "APPDATA": true, "LOCALAPPDATA": true,
}

func mcpExecBaseEnv() []string {
	env := make([]string, 0, 8)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if mcpExecInheritedEnvKeys[strings.ToUpper(key)] {
			env = append(env, kv)
		}
	}
	return env
}

type mcpExecInjection struct {
	env       string
	item      string
	value     []byte // owned; cleared after run
	mountFile string
	source    string
}

type limitedCapture struct {
	buf       bytes.Buffer
	total     int
	truncated bool
}

func (w *limitedCapture) Write(p []byte) (int, error) {
	w.total += len(p)
	if w.buf.Len() < mcpExecMaxOutputBytes {
		room := mcpExecMaxOutputBytes - w.buf.Len()
		if len(p) > room {
			w.buf.Write(p[:room])
			w.truncated = true
		} else {
			w.buf.Write(p)
		}
	} else {
		w.truncated = true
	}
	return len(p), nil
}

func parseMCPExecArguments(raw json.RawMessage) (argv []string, bindings []mcpExecBinding, purpose, cwd, scopeDir string, timeoutSeconds int, leaseTTL int, leasePresent bool, leaseRaw json.RawMessage, err error) {
	timeoutSeconds = mcpExecDefaultTimeoutSeconds
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec requires argv")
	}
	fields, perr := protocol.ParseStrictJSONObject(raw, map[string]bool{
		"argv": true, "bindings": true, "cwd": true, "timeout_sec": true,
		"purpose": true, "lease": true, "scope_dir": true,
	})
	if perr != nil {
		return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec arguments must be a strict object with only argv/bindings/cwd/timeout_sec/purpose/lease/scope_dir")
	}
	argvRaw, ok := fields["argv"]
	if !ok {
		return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec requires argv")
	}
	if uerr := json.Unmarshal(argvRaw, &argv); uerr != nil || len(argv) == 0 || len(argv) > mcpExecMaxArgv {
		return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec argv must be an array of 1..128 strings")
	}
	for _, arg := range argv {
		if len(arg) > mcpExecMaxArgBytes {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec argv entry is too long")
		}
	}
	if command := mcpExecBaseCommand(argv[0]); command == "" || mcpExecBannedCommands[command] || mcpExecShellScriptTarget(argv[0]) {
		return nil, nil, "", "", "", 0, 0, false, nil, fmt.Errorf("credentials_exec refuses command %q (shells, shell scripts and direct-dump commands are not allowed)", argv[0])
	}
	if value, present := fields["bindings"]; present {
		var rawBindings []json.RawMessage
		if uerr := json.Unmarshal(value, &rawBindings); uerr != nil || len(rawBindings) > 16 {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec bindings must be an array of at most 16 objects")
		}
		for _, rawBinding := range rawBindings {
			bindingFields, ferr := protocol.ParseStrictJSONObject(rawBinding, map[string]bool{
				"ref": true, "item": true, "field": true, "env": true, "mount_filename": true,
			})
			if ferr != nil {
				return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec bindings entries must be strict objects with only ref/item/field/env/mount_filename")
			}
			var b mcpExecBinding
			for key, dst := range map[string]*string{
				"ref": &b.Ref, "item": &b.Item, "field": &b.Field, "env": &b.Env, "mount_filename": &b.MountFilename,
			} {
				v, present := bindingFields[key]
				if !present {
					continue
				}
				if bytes.Equal(bytes.TrimSpace(v), []byte("null")) || json.Unmarshal(v, dst) != nil {
					return nil, nil, "", "", "", 0, 0, false, nil, fmt.Errorf("credentials_exec bindings %s must be a string", key)
				}
			}
			b.Ref, b.Item, b.Env = strings.TrimSpace(b.Ref), strings.TrimSpace(b.Item), strings.TrimSpace(b.Env)
			if (b.Ref == "") == (b.Item == "") {
				return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec each binding needs exactly one of ref or item")
			}
			if b.Item != "" {
				field, ferr := resolveField(b.Field)
				if ferr != nil {
					return nil, nil, "", "", "", 0, 0, false, nil, ferr
				}
				b.Field = field
				if len(b.Item) > 256 {
					return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec binding item is too long")
				}
			}
			if b.Env != "" && protocol.ValidateEnvName(b.Env) != nil {
				return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec binding env name is invalid")
			}
			if b.MountFilename != "" {
				if err := cli.ValidateMountFilename(b.MountFilename); err != nil {
					return nil, nil, "", "", "", 0, 0, false, nil, fmt.Errorf("credentials_exec mount_filename is invalid")
				}
			}
			bindings = append(bindings, b)
		}
	}
	if value, present := fields["purpose"]; present {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &purpose) != nil {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec purpose must be a string")
		}
		if len(purpose) > 1024 {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec purpose is too long")
		}
		// The purpose is shown after the real command on the approval card;
		// line breaks or bidi/zero-width characters could fake a second
		// command line there.
		for _, r := range purpose {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec purpose contains control or format characters")
			}
		}
	}
	if value, present := fields["cwd"]; present {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &cwd) != nil || len(cwd) > 1024 {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec cwd must be a short string")
		}
	}
	if value, present := fields["scope_dir"]; present {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, &scopeDir) != nil || len(scopeDir) > 1024 {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec scope_dir must be a short string")
		}
	}
	if value, present := fields["timeout_sec"]; present {
		seconds, cerr := strconv.Atoi(strings.TrimSpace(string(value)))
		if cerr != nil || seconds < 1 || seconds > mcpExecMaxTimeoutSeconds {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec timeout_sec must be an integer in 1..3600")
		}
		timeoutSeconds = seconds
	}
	if value, present := fields["lease"]; present {
		leasePresent = true
		leaseRaw = value
	}
	if len(bindings) == 0 {
		return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec needs at least one binding (it only runs commands that use a credential)")
	}
	if _, derr := mcpExecCommandDisplay(argv); derr != nil {
		return nil, nil, "", "", "", 0, 0, false, nil, derr
	}
	for _, b := range bindings {
		if b.Item != "" && strings.TrimSpace(purpose) == "" {
			return nil, nil, "", "", "", 0, 0, false, nil, errors.New("credentials_exec requires purpose when a binding names an item directly (shown on the phone)")
		}
	}
	return argv, bindings, purpose, cwd, scopeDir, timeoutSeconds, 0, leasePresent, leaseRaw, nil
}

// mcpExecCommandDisplayLimit keeps the full argv rendering plus the exec
// threat prefix and the agent's purpose inside the protocol's 4096-byte
// purpose field, so the approval card always shows the whole command.
const mcpExecCommandDisplayLimit = 2560

// mcpExecCommandDisplay renders the full argv (each argument Go-quoted so
// boundaries are unambiguous and control/format characters are escaped).
// A command too long to show in full is refused instead of truncated: the
// approver must never consent to a command whose tail is hidden.
func mcpExecCommandDisplay(argv []string) (string, error) {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = strconv.Quote(arg)
	}
	display := strings.Join(parts, " ")
	if len(display) > mcpExecCommandDisplayLimit {
		return "", fmt.Errorf("credentials_exec argv is too long to show in full on the approval card (%d > %d bytes)", len(display), mcpExecCommandDisplayLimit)
	}
	return display, nil
}

// mcpExecApprovalPurpose is what the phone shows for an exec approval: the
// threat model, the exact command, then the agent's stated purpose.
// Approver apps do not render command_display yet, so the command must be
// in the purpose text itself.
func mcpExecApprovalPurpose(display, purpose string) string {
	return "MCP exec（批准即允许该命令读取凭据值，无沙箱）命令: " + display + "；用途: " + purpose
}

func mcpExecBaseCommand(argv0 string) string {
	trimmed := strings.TrimSpace(argv0)
	var base string
	if runtime.GOOS == "windows" {
		// filepath.Base splits on both / and \ on Windows.
		base = filepath.Base(trimmed)
	} else {
		base = path.Base(trimmed)
	}
	if base == "." || base == "/" || base == `\` {
		return ""
	}
	base = strings.ToLower(base)
	for _, ext := range []string{".exe", ".com"} {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

// mcpExecShellScriptTarget reports argv[0] values that Windows runs through
// cmd.exe or a script host, which would re-introduce shell interpretation of
// the arguments.
func mcpExecShellScriptTarget(argv0 string) bool {
	lower := strings.ToLower(strings.TrimSpace(argv0))
	for _, ext := range []string{".bat", ".cmd", ".ps1", ".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh", ".hta"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func (h *easygetMCPHandler) callCredentialsExec(ctx context.Context, arguments json.RawMessage) (mcpExecResult, error) {
	argv, bindings, purpose, cwd, scopeDir, timeoutSeconds, _, leasePresent, leaseRaw, err := parseMCPExecArguments(arguments)
	if err != nil {
		return mcpExecResult{}, err
	}
	leaseTTL, err := parseMCPLeaseArg(leaseRaw, leasePresent, h.settings.LeaseTTL)
	if err != nil {
		return mcpExecResult{}, err
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if info, serr := os.Stat(cwd); serr != nil || !info.IsDir() {
		return mcpExecResult{}, errors.New("credentials_exec cwd is not an existing directory")
	}
	if scopeDir == "" {
		scopeDir = cwd
	}
	// A bare name can resolve through PATHEXT to a .cmd/.bat shim (npm, npx,
	// yarn, ...) that Windows runs through cmd.exe; refuse it before asking
	// the phone, exactly like a literal script path.
	// A relative path with a separator runs relative to cwd (the child's
	// Dir), so resolve it there. An unresolvable command is refused here
	// rather than letting the child's own lookup pick a script.
	lookup := argv[0]
	if !filepath.IsAbs(lookup) && strings.ContainsAny(lookup, `/\`) {
		lookup = filepath.Join(cwd, lookup)
	}
	resolved, lerr := exec.LookPath(lookup)
	if lerr != nil {
		return mcpExecResult{}, fmt.Errorf("credentials_exec cannot find command %q", argv[0])
	}
	if mcpExecShellScriptTarget(resolved) {
		return mcpExecResult{}, fmt.Errorf("credentials_exec refuses command %q: it resolves to a shell script (%s)", argv[0], filepath.Base(resolved))
	}

	var injections []mcpExecInjection
	clearInjections := func() {
		for i := range injections {
			cli.ClearBytes(injections[i].value)
		}
	}
	defer clearInjections()

	// Item bindings resolve in one batch (lease-first, one approval).
	var itemBindings []mcpExecBinding
	var itemPositions []int
	for _, b := range bindings {
		if b.Item != "" {
			itemBindings = append(itemBindings, b)
			itemPositions = append(itemPositions, len(injections))
			injections = append(injections, mcpExecInjection{env: b.Env, item: b.Item, mountFile: b.MountFilename})
		} else {
			injections = append(injections, mcpExecInjection{env: b.Env, mountFile: b.MountFilename})
		}
	}
	if len(itemBindings) > 0 {
		reqs := make([]mcpItemRequest, len(itemBindings))
		for i, b := range itemBindings {
			reqs[i] = mcpItemRequest{Item: b.Item, Field: b.Field, Env: b.Env}
		}
		display, derr := mcpExecCommandDisplay(argv)
		if derr != nil {
			return mcpExecResult{}, derr
		}
		execPurpose := mcpExecApprovalPurpose(display, purpose)
		resolved, rerr := h.resolveMCPItems(ctx, reqs, execPurpose, leaseTTL, scopeDir, display)
		if rerr != nil {
			clearResolved(resolved)
			return mcpExecResult{}, rerr
		}
		for pos, r := range resolved {
			injections[itemPositions[pos]].value = r.value
			injections[itemPositions[pos]].source = r.source
			if injections[itemPositions[pos]].item == "" {
				injections[itemPositions[pos]].item = r.req.Item
			}
		}
	}
	// Ref bindings consume their handles exactly once.
	bindingIndex := 0
	for _, b := range bindings {
		idx := bindingIndex
		bindingIndex++
		if b.Ref == "" {
			continue
		}
		handle, ok := h.takeHandleFor(b.Ref, "credentials_exec")
		if !ok {
			return mcpExecResult{}, errors.New("credentials_exec unknown or expired credential handle (request it again)")
		}
		injections[idx].item = handle.Item
		if injections[idx].env == "" {
			injections[idx].env = handle.Env
		}
		injections[idx].source = handle.Source
		switch handle.Source {
		case "approved":
			if handle.LeaseID != "" {
				// The approval also issued a revocable lease: re-check it at
				// exec time so a revoked lease invalidates the handle instead
				// of serving the in-memory copy for its remaining TTL.
				unlockPurpose := purpose
				if unlockPurpose == "" {
					unlockPurpose = "mcp exec"
				}
				unlocked, hit, uerr := tryUnlockRevocableLease(h.settings, h.configPath, protocol.DeliveryEphemeral, handle.Item, handle.Field, handle.ScopeDir, unlockPurpose)
				cli.ClearBytes(handle.value)
				handle.value = nil
				if uerr != nil {
					return mcpExecResult{}, uerr
				}
				if !hit {
					return mcpExecResult{}, errors.New("credentials_exec lease-backed handle is no longer valid (request it again)")
				}
				injections[idx].value = unlocked
			} else {
				injections[idx].value = handle.value
				handle.value = nil
			}
		case "lease":
			unlockPurpose := purpose
			if unlockPurpose == "" {
				unlockPurpose = "mcp exec"
			}
			unlocked, hit, uerr := tryUnlockRevocableLease(h.settings, h.configPath, protocol.DeliveryEphemeral, handle.Item, handle.Field, handle.ScopeDir, unlockPurpose)
			if uerr != nil {
				return mcpExecResult{}, uerr
			}
			if !hit {
				return mcpExecResult{}, errors.New("credentials_exec lease handle is no longer valid (request it again)")
			}
			injections[idx].value = unlocked
		default:
			return mcpExecResult{}, errors.New("credentials_exec handle has an unknown source")
		}
	}
	seenEnv := map[string]bool{}
	for i := range injections {
		if injections[i].env == "" {
			return mcpExecResult{}, errors.New("credentials_exec each binding needs an env name (on the binding or its handle)")
		}
		if seenEnv[injections[i].env] {
			return mcpExecResult{}, fmt.Errorf("credentials_exec duplicate env name %q", injections[i].env)
		}
		seenEnv[injections[i].env] = true
	}

	env := mcpExecBaseEnv()
	setEnv := func(key, value string) {
		prefix := key + "="
		for i, kv := range env {
			if strings.HasPrefix(kv, prefix) {
				env[i] = prefix + value
				return
			}
		}
		env = append(env, prefix+value)
	}
	var mounts []cli.MountedSecret
	for _, inj := range injections {
		if inj.mountFile != "" {
			mounts = append(mounts, cli.MountedSecret{Env: inj.env, Filename: inj.mountFile, Value: inj.value})
		} else {
			setEnv(inj.env, string(inj.value))
		}
	}
	var mountSet *cli.SecretMountSet
	if len(mounts) > 0 {
		var merr error
		mountSet, merr = cli.MountSecrets(mounts)
		if merr != nil {
			return mcpExecResult{}, merr
		}
		defer mountSet.Cleanup()
		for envName, p := range mountSet.Paths {
			setEnv(envName, p)
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	cmd.Env = env
	configureExecProcessGroup(cmd)
	cmd.WaitDelay = 10 * time.Second
	var stdout, stderr limitedCapture
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	timedOut := false
	exitCode := 0
	if runErr != nil {
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
			if runCtx.Err() != nil {
				timedOut = true
			}
		} else if runCtx.Err() != nil {
			timedOut = true
			exitCode = -1
		} else {
			return mcpExecResult{}, fmt.Errorf("credentials_exec failed to start command: %v", runErr)
		}
	}

	secrets := make([]mcpRedactSecret, 0, len(injections))
	leaseUsed := false
	for _, inj := range injections {
		secrets = append(secrets, mcpRedactSecret{item: inj.item, value: inj.value})
		if inj.source == "lease" {
			leaseUsed = true
		}
	}
	outStdout, n1 := redactMCPOutput(dropTruncatedTail(&stdout, secrets), secrets)
	outStderr, n2 := redactMCPOutput(dropTruncatedTail(&stderr, secrets), secrets)
	return mcpExecResult{
		ExitCode:      exitCode,
		Stdout:        outStdout,
		Stderr:        outStderr,
		Truncated:     stdout.truncated || stderr.truncated,
		RedactedCount: n1 + n2,
		LeaseUsed:     leaseUsed,
		TimedOut:      timedOut,
	}, nil
}

type mcpRedactSecret struct {
	item  string
	value []byte
}

// dropTruncatedTail returns the captured text, and when the capture hit the
// output cap it first drops the last bytes that could hold the start of a
// secret (or one of its encodings) cut off by the cap, so a partial secret
// that redaction can no longer match never reaches the transcript.
func dropTruncatedTail(c *limitedCapture, secrets []mcpRedactSecret) string {
	text := c.buf.String()
	if !c.truncated {
		return text
	}
	longest := 0
	for _, s := range secrets {
		// JSON unicode escaping can grow a byte sixfold; hex and URL
		// escaping stay below that.
		if n := 6 * len(s.value); n > longest {
			longest = n
		}
	}
	if longest >= len(text) {
		return ""
	}
	return text[:len(text)-longest]
}

// redactMCPOutput replaces each secret and its common encodings in captured
// child output. It is a backstop against accidental echo (verbose tools,
// stack traces); it cannot stop a hostile child from encoding around it.
func redactMCPOutput(text string, secrets []mcpRedactSecret) (string, int) {
	variants := map[string]string{}
	for _, s := range secrets {
		raw := string(s.value)
		candidates := []string{raw, strings.TrimSpace(raw)}
		if escaped, err := json.Marshal(raw); err == nil && len(escaped) > 2 {
			candidates = append(candidates, string(escaped[1:len(escaped)-1]))
		}
		candidates = append(candidates,
			base64.StdEncoding.EncodeToString(s.value),
			base64.RawStdEncoding.EncodeToString(s.value),
			base64.URLEncoding.EncodeToString(s.value),
			base64.RawURLEncoding.EncodeToString(s.value),
			url.QueryEscape(raw),
			hex.EncodeToString(s.value),
		)
		if trimmed := strings.TrimSpace(raw); len(trimmed) >= 8 {
			runes := []rune(trimmed)
			for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
				runes[i], runes[j] = runes[j], runes[i]
			}
			candidates = append(candidates, string(runes))
		}
		for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
			line = strings.TrimSpace(line)
			if len(line) >= 8 {
				candidates = append(candidates, line)
			}
		}
		replacement := "[REDACTED:EASYGET:" + s.item + "]"
		for _, candidate := range candidates {
			if len(candidate) >= 4 {
				variants[candidate] = replacement
			}
		}
	}
	ordered := make([]string, 0, len(variants))
	for v := range variants {
		ordered = append(ordered, v)
	}
	// Longest first so whole-secret encodings win over contained lines.
	for i := 0; i < len(ordered); i++ {
		for j := i + 1; j < len(ordered); j++ {
			if len(ordered[j]) > len(ordered[i]) {
				ordered[i], ordered[j] = ordered[j], ordered[i]
			}
		}
	}
	count := 0
	for _, v := range ordered {
		n := strings.Count(text, v)
		if n > 0 {
			count += n
			text = strings.ReplaceAll(text, v, variants[v])
		}
	}
	return text, count
}

func mcpCredentialsExecTool() cli.MCPTool {
	return cli.MCPTool{
		Name: "credentials_exec",
		Description: "Run a command (argv array, never a shell) with credentials injected as env vars or private temp-dir file mounts. " +
			"THREAT MODEL: the chosen command can read its own environment/files, so approving exec with a credential approves that command's access to it. " +
			"The shell/dump-command refusal list and output redaction only reduce accidental leakage into transcripts; they do NOT stop a determined command from encoding or exfiltrating the secret, and there is no sandbox. " +
			"Only inject credentials into commands you trust. The child inherits a minimal allowlisted environment, never the MCP process's full environment. " +
			"Bindings take either a credentials_request ref or an item name (item bindings may need one phone approval).",
		InputSchema: map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"required":             []string{"argv", "bindings"},
			"properties": map[string]any{
				"argv": map[string]any{
					"type":        "array",
					"description": "Command and arguments, executed directly without a shell.",
					"items":       map[string]any{"type": "string"},
				},
				"bindings": map[string]any{
					"type":        "array",
					"minItems":    1,
					"description": "Credential bindings (at least one). Each needs exactly one of ref/item, an env var name, and optionally mount_filename to also expose the value as a file in a private temp dir (env var then holds the path).",
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"properties": map[string]any{
							"ref":            map[string]any{"type": "string"},
							"item":           map[string]any{"type": "string"},
							"field":          map[string]any{"type": "string", "enum": []string{"password", "note"}},
							"env":            map[string]any{"type": "string"},
							"mount_filename": map[string]any{"type": "string"},
						},
					},
				},
				"cwd":         map[string]any{"type": "string"},
				"timeout_sec": map[string]any{"type": "integer", "minimum": 1, "maximum": 3600},
				"purpose":     map[string]any{"type": "string", "description": "Required when a binding names an item directly."},
				"lease":       map[string]any{"type": "string"},
				"scope_dir":   map[string]any{"type": "string"},
			},
		},
	}
}
