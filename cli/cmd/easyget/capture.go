package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
)

func runCapture(settings cli.Settings, configPath string, args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printCaptureHelp()
		return nil
	}
	item := strings.TrimSpace(args[0])
	if item == "" || strings.HasPrefix(item, "-") {
		return errors.New("用法：easyGet capture <item> --origin <scheme://host[:port]> --selector <css> --for \"...\"")
	}
	return runCaptureWithDeps(settings, configPath, item, args[1:], nil, nil)
}

func runCaptureWithDeps(settings cli.Settings, configPath, item string, args []string, runner cli.FillCommandRunner, submitter cli.CaptureSubmitter) error {
	flags := newCommonFlags("easyGet capture", settings)
	flags.Usage = printCaptureHelp
	origin := flagsSetString(flags, "origin", "", "exact target page origin (scheme://host[:port], required)")
	selector := flagsSetString(flags, "selector", "", "unique CSS selector for selector mode")
	spaceID := flagsSetString(flags, "space-id", "", "Ego Lite task space ID")
	pageLabel := flagsSetString(flags, "page", "p1", "Ego Lite page label within the task space")
	egoServer := flagsSetString(flags, "ego-server-name", "", "optional --ego-server-name forwarded to ego-browser")
	field := flagsSetString(flags, "field", "auto", "vault field to write: auto, password or note")
	category := flagsSetString(flags, "category", "", "vault category: login, totp, api, token, db or key (default inferred from item name)")
	aliasesRaw := flagsSetString(flags, "aliases", "", "comma-separated aliases (at most 8)")
	flags.StringVar(aliasesRaw, "alias", "", "alias for --aliases")
	filename := flagsSetString(flags, "filename", "", "override captured file basename metadata")
	contentType := flagsSetString(flags, "content-type", "", "content type metadata for the captured value")
	onConflict := flagsSetString(flags, "on-conflict", "fail", "conflict policy: fail, skip or overwrite")
	expectFingerprint := flagsSetString(flags, "expect-intake-fingerprint", "", "expected six-digit intake key fingerprint (000 000)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("capture 不接受额外位置参数；站点点击路径请放在 agent 侧 skill")
	}
	flags.applyTo(&settings)
	aliases, err := parsePutAliases(*aliasesRaw)
	if err != nil {
		return err
	}
	if flags.ttl < 0 || flags.ttl > 3600 {
		return errors.New("--ttl 必须在 0 到 3600 秒之间（0 使用默认值）")
	}
	if submitter == nil {
		submitter = func(ctx context.Context, input cli.PutInput) (cli.PutResult, error) {
			return cli.SubmitPut(ctx, settings, configPath, input)
		}
	}
	opts := cli.CaptureOptions{
		Item: item, Purpose: flags.purpose, Requester: flags.requester, TTL: flags.ttl,
		Origin: *origin, Mode: cli.CaptureModeSelector, Selector: *selector,
		SpaceID: *spaceID, PageLabel: *pageLabel, EgoServerName: *egoServer,
		Field: *field, Category: *category, Aliases: aliases, Filename: *filename, ContentType: *contentType, OnConflict: *onConflict,
		ExpectIntakeFingerprint: *expectFingerprint,
		CommandRunner:           runner, Submitter: submitter,
	}
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	effectiveTTL := flags.ttl
	if effectiveTTL == 0 {
		effectiveTTL = 300
	}
	ctx, cancel := context.WithTimeout(sigCtx, time.Duration(effectiveTTL+15)*time.Second)
	defer cancel()
	result, captureErr := cli.Capture(ctx, opts)
	if result.Status != "" {
		encoded, marshalErr := json.Marshal(result)
		if marshalErr == nil {
			fmt.Fprintln(os.Stdout, string(encoded))
		}
	}
	if captureErr == nil && (result.Status == "stored" || result.Status == "skipped") {
		if err := updateItemsCacheAfterPut(configPath, item, aliases); err != nil {
			fmt.Fprintf(os.Stderr, "easyGet: 更新本机条目名缓存失败（%v）；不影响已完成的入库\n", err)
		}
	}
	return captureErr
}

func printCaptureHelp() {
	fmt.Fprint(os.Stdout, `easyGet capture — capture a credential already visible in a trusted Ego Lite page and store it in the vault without exposing plaintext.

USAGE
  easyGet capture <item> --origin <url> --selector <css> --space-id <id> --for "<reason>" [flags]

FLAGS
  --origin <url>           required; exact scheme://host[:port] (no wildcards; http only for loopback)
  --selector <css>         selector mode: CSS selector matching exactly one element
  --for "<reason>"         required; reason shown on the approver device
  --space-id <id>          required; Ego Lite task space ID (must be owned by agent)
  --page <label>           Ego Lite page label (default "p1")
  --filename <name>        optional safe basename metadata override (for example google-services.json)
  --content-type <type>    optional content type metadata; inferred from filename extension when omitted
  --field <auto|password|note>
                           default auto routes structured/long values to note and short tokens to password
  --category <login|totp|api|token|db|key>
                           vault category; default inferred from the item name
  --aliases <a,b>          up to 8 aliases for later lookup
  --on-conflict <fail|skip|overwrite>
                           default fail; overwrite requires phone biometric approval
  --expect-intake-fingerprint "000 000"
                           verify the vault intake key fingerprint before first pinning/use
  --ego-server-name <name> forwarded to ego-browser --ego-server-name=<name>
  --ttl <seconds>          put approval timeout (default 300)
  --requester <label>      requester name (default user@host)
  --broker <url>           override broker base URL
  --token <token>          override pairing token
  --no-proxy               bypass HTTP proxy for broker requests
  --config <path>          override config file path

The captured value is never printed. stdout is one JSON object containing only
status/item/mode/filename/byte count/field/action/vault revision or a safe error code.
Site-specific login and navigation steps belong in the calling agent's skill before
running this command.
`)
}
