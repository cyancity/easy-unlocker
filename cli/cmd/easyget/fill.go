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

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func runFill(settings cli.Settings, args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printFillHelp()
		return nil
	}
	item := strings.TrimSpace(args[0])
	if item == "" || strings.HasPrefix(item, "-") {
		return errors.New("用法：easyGet fill <item> --origin <scheme://host[:port]> --selector <css> --for \"...\"")
	}
	return runFillWithRunner(settings, item, args[1:], nil)
}

func runFillWithRunner(settings cli.Settings, item string, args []string, runner cli.FillCommandRunner) error {
	flags := newCommonFlags("easyGet fill", settings)
	flags.Usage = printFillHelp
	origin := flagsSetString(flags, "origin", "", "exact target page origin (scheme://host[:port], required)")
	frameOrigin := flagsSetString(flags, "frame-origin", "", "exact iframe origin when filling inside a cross-origin frame")
	selector := flagsSetString(flags, "selector", "", "unique CSS selector of the target input (required)")
	submit := flagsSetString(flags, "submit", "", "optional submit button selector to click after filling")
	spaceID := flagsSetString(flags, "space-id", "", "Ego Lite task space ID")
	pageLabel := flagsSetString(flags, "page", "p1", "Ego Lite page label within the task space")
	egoServer := flagsSetString(flags, "ego-server-name", "", "optional --ego-server-name forwarded to ego-browser")
	field := flagsSetString(flags, "field", "", "which field to release: password or note")
	allowNonPassword := flags.Bool("allow-non-password", false, "allow filling a non-password input (adds phone warning)")
	allowOTP := flags.Bool("allow-otp", false, "allow filling an input with autocomplete=\"one-time-code\"")

	if err := flags.Parse(args); err != nil {
		return err
	}
	flags.applyTo(&settings)
	wantedField, err := resolveField(*field)
	if err != nil {
		return err
	}

	opts := cli.FillOptions{
		Item:             item,
		Purpose:          flags.purpose,
		TTL:              flags.ttl,
		Requester:        flags.requester,
		Field:            wantedField,
		Origin:           *origin,
		FrameOrigin:      *frameOrigin,
		Selector:         *selector,
		SubmitSelector:   *submit,
		SpaceID:          *spaceID,
		PageLabel:        *pageLabel,
		EgoServerName:    *egoServer,
		AllowNonPassword: *allowNonPassword,
		AllowOTP:         *allowOTP,
		CommandRunner:    runner,
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fetcher := func(_ context.Context, req protocol.Request) ([]byte, error) {
		return release(settings, req)
	}
	result, fillErr := cli.Fill(sigCtx, opts, fetcher)
	if result.Status != "" {
		encoded, marshalErr := json.Marshal(result)
		if marshalErr == nil {
			fmt.Fprintln(os.Stdout, string(encoded))
		}
	}
	return fillErr
}

func printFillHelp() {
	fmt.Fprint(os.Stdout, `easyGet fill — fill a credential directly into a trusted Ego Lite page without exposing plaintext to stdout/stderr.

USAGE
  easyGet fill <item> --origin <scheme://host[:port]> --selector <css> --for "<reason>" [flags]

FLAGS
  --origin <url>            required; exact scheme://host[:port] (no wildcards; http only for loopback)
  --selector <css>          required; CSS selector matching exactly one visible editable control
  --for "<reason>"          required; reason shown on the approver device
  --space-id <id>           required; Ego Lite task space ID (must be owned by agent)
  --page <label>            Ego Lite page label (default "p1")
  --submit <css>            optional submit button selector clicked immediately after fill
  --frame-origin <url>      allow filling inside a cross-origin iframe matching this exact origin
  --ego-server-name <name>  forwarded to ego-browser --ego-server-name=<name>
  --allow-non-password      allow non-password inputs (shows "(non-password)" on phone; sets redaction_warning if --submit omitted)
  --allow-otp               allow inputs with autocomplete="one-time-code"
  --field <password|note>   suggested vault field to release
  --ttl <seconds>           request approval timeout (default 300)
  --requester <label>       requester name (default user@host)
  --broker <url>            override broker base URL
  --token <token>           override pairing token
  --no-proxy                bypass HTTP proxy for broker requests
  --config <path>           override config file path
`)
}
