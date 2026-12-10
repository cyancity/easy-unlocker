package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/dotenv"
	"github.com/cyancity/easy-unlocker/internal/vaultfile"
)

// maxPasswordBytes caps how much --password-stdin reads, newline included.
const maxPasswordBytes = 4096

const importEnvUsage = "用法：easyGet import-env <.env 路径> [--dry-run] [--on-conflict skip|overwrite|fail] [--password-stdin]"

// importStdio is the terminal the import talks to. Values never reach Out or Err.
type importStdio struct {
	In  *os.File
	Out io.Writer
	Err io.Writer
}

type importOptions struct {
	path          string
	dryRun        bool
	policy        dotenv.Policy
	passwordStdin bool
	vault         cli.VaultClient
}

func parseImportEnvArgs(settings cli.Settings, args []string) (importOptions, error) {
	flags := flag.NewFlagSet("easyGet import-env", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	dryRun := flags.Bool("dry-run", false, "print the key ledger only; download and decrypt, never upload")
	conflict := flags.String("on-conflict", string(dotenv.PolicySkip), "skip | overwrite | fail, for keys already in the vault or repeated in the file")
	passwordStdin := flags.Bool("password-stdin", false, "read the vault unlock password from the first line of stdin")
	broker := flags.String("broker", settings.BrokerURL, "broker base URL")
	noProxy := flags.Bool("no-proxy", false, "connect to the broker directly, ignoring http_proxy/https_proxy")
	flags.String("config", "", "config file path (already read at startup)")
	var path string
	for len(args) > 0 {
		if !strings.HasPrefix(args[0], "-") || args[0] == "-" {
			if path != "" {
				return importOptions{}, errors.New(importEnvUsage)
			}
			path, args = args[0], args[1:]
			continue
		}
		if err := flags.Parse(args); err != nil {
			return importOptions{}, err
		}
		args = flags.Args()
		if len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
			return importOptions{}, errors.New(importEnvUsage)
		}
	}
	if strings.TrimSpace(path) == "" || path == "-" {
		return importOptions{}, errors.New(importEnvUsage)
	}
	policy, err := dotenv.ParsePolicy(*conflict)
	if err != nil {
		return importOptions{}, err
	}
	token := strings.TrimSpace(os.Getenv("EASY_UNLOCKER_APPROVER_TOKEN"))
	if token == "" {
		token = settings.PairingToken
	}
	if token == "" {
		return importOptions{}, errors.New("缺少批准端设备令牌：用 EASY_UNLOCKER_APPROVER_TOKEN 注入")
	}
	return importOptions{
		path:          path,
		dryRun:        *dryRun,
		policy:        policy,
		passwordStdin: *passwordStdin,
		vault:         cli.VaultClient{BrokerURL: *broker, Token: token, NoProxy: *noProxy || settings.NoProxy},
	}, nil
}

func runImportEnv(settings cli.Settings, args []string, stdio importStdio) error {
	opts, err := parseImportEnvArgs(settings, args)
	if err != nil {
		return err
	}
	entries, err := dotenv.ReadFile(opts.path, opts.policy)
	if err != nil {
		return err
	}
	defer clearEntries(entries)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	snapshot, err := opts.vault.Fetch(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(snapshot.Wrap) == "" {
		return errors.New("Broker 上没有密码包裹：先在手机端设置解锁密码并让它同步一次")
	}
	password, err := readUnlockPassword(stdio, opts.passwordStdin)
	if err != nil {
		return err
	}
	key, err := vaultfile.UnwrapKey(snapshot.Wrap, password)
	cli.ClearBytes(password)
	if err != nil {
		return err
	}
	defer cli.ClearBytes(key)
	sealed, err := vaultfile.ParseSealed(snapshot.Blob)
	if err != nil {
		return err
	}
	plain, err := sealed.Open(key)
	if err != nil {
		return err
	}
	doc, err := vaultfile.ParseDocument(plain)
	cli.ClearBytes(plain)
	if err != nil {
		return err
	}
	decisions, mergeErr := doc.ImportEnv(entries, opts.policy)
	if mergeErr != nil && !errors.Is(mergeErr, vaultfile.ErrConflict) {
		return mergeErr
	}
	ledger := newImportLedger(opts.path, decisions)
	ledger.print(stdio.Out)
	if mergeErr != nil {
		return mergeErr
	}
	if opts.dryRun {
		fmt.Fprintf(stdio.Out, "dry-run：没有上传，Broker 上的库保持 rev=%d\n", snapshot.Rev)
		return nil
	}
	if !ledger.changed() {
		fmt.Fprintf(stdio.Out, "没有新增或更新，不上传；库保持 rev=%d\n", snapshot.Rev)
		return nil
	}
	updated, err := doc.Marshal()
	if err != nil {
		return errors.New("无法编码更新后的库")
	}
	blob, err := sealed.Seal(key, updated)
	cli.ClearBytes(updated)
	if err != nil {
		return err
	}
	rev, err := opts.vault.Push(ctx, blob, snapshot.Wrap, snapshot.Rev)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdio.Out, "已上传重新加密的整库密文：rev %d → %d。原 .env 文件未改动。\n", snapshot.Rev, rev)
	return nil
}

func clearEntries(entries []dotenv.Entry) {
	for i := range entries {
		cli.ClearBytes(entries[i].Value)
	}
}

// readUnlockPassword reads one line from stdin with --password-stdin, otherwise
// prompts on the terminal without echo. It never falls back to an echoing read.
func readUnlockPassword(stdio importStdio, fromStdin bool) ([]byte, error) {
	if fromStdin {
		line, err := bufio.NewReader(io.LimitReader(stdio.In, maxPasswordBytes+1)).ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, errors.New("读取解锁密码失败")
		}
		if len(line) > maxPasswordBytes {
			cli.ClearBytes(line)
			return nil, fmt.Errorf("解锁密码超过 %d 字节上限", maxPasswordBytes)
		}
		password := []byte(strings.TrimRight(string(line), "\r\n"))
		cli.ClearBytes(line)
		if len(password) == 0 {
			return nil, errors.New("stdin 没有读到解锁密码")
		}
		return password, nil
	}
	fd := int(stdio.In.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("需要库的解锁密码：在终端里运行，或用 --password-stdin")
	}
	fmt.Fprint(stdio.Err, "库的解锁密码（不回显）：")
	password, err := term.ReadPassword(fd)
	fmt.Fprintln(stdio.Err)
	if err != nil || len(password) == 0 {
		return nil, errors.New("没有读到解锁密码")
	}
	return password, nil
}
