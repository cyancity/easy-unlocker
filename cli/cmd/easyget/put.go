package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
	"golang.org/x/term"
)

func runPut(settings cli.Settings, configPath string, args []string) error {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return errors.New("用法：easyGet put <item> (--from-file <path> | --stdin | --from-env <ENV>) --for \"...\"")
	}
	item := strings.TrimSpace(args[0])
	flags := newCommonFlags("easyGet put", settings)
	fromFile := flagsSetString(flags, "from-file", "", "read the secret bytes from this file (never printed)")
	fromEnv := flagsSetString(flags, "from-env", "", "read the secret from this environment variable")
	useStdin := flags.Bool("stdin", false, "read the secret from standard input")
	field := flagsSetString(flags, "field", "auto", "vault field to write: auto, password or note")
	category := flagsSetString(flags, "category", "", "vault category: login, totp, api, token, db or key (default inferred from item name)")
	aliasesRaw := flagsSetString(flags, "aliases", "", "comma-separated aliases (at most 8)")
	flags.StringVar(aliasesRaw, "alias", "", "alias for --aliases")
	filename := flagsSetString(flags, "filename", "", "file basename metadata for file credentials")
	contentType := flagsSetString(flags, "content-type", "", "content type metadata for file credentials")
	onConflict := flagsSetString(flags, "on-conflict", protocol.PutConflictFail, "conflict policy: fail, skip or overwrite")
	deleteSource := flags.Bool("delete-source", false, "best-effort erase and remove --from-file after the vault write is confirmed")
	grantLease := flagsSetString(flags, "grant-lease", "", "also request a revocable no-disk lease for this machine (for example 2h, 8h or 30d)")
	expectIntakeFingerprint := flagsSetString(flags, "expect-intake-fingerprint", "", "expected six-digit intake key fingerprint (000 000), verified before first use")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("put 不接受额外位置参数；严禁用命令行参数直接传值")
	}
	flags.applyTo(&settings)
	if flags.purpose == "" {
		return errors.New("--for 是必需的（批准端会显示用途）")
	}

	sourceCount := 0
	if strings.TrimSpace(*fromFile) != "" {
		sourceCount++
	}
	if strings.TrimSpace(*fromEnv) != "" {
		sourceCount++
	}
	if *useStdin {
		sourceCount++
	}
	if sourceCount != 1 {
		return errors.New("必须且只能选择一个来源：--from-file、--stdin 或 --from-env；严禁用命令行参数直接传值")
	}
	if *deleteSource && strings.TrimSpace(*fromFile) == "" {
		return errors.New("--delete-source 只能配合 --from-file")
	}

	if strings.TrimSpace(*fromEnv) != "" {
		if err := protocol.ValidateEnvName(strings.TrimSpace(*fromEnv)); err != nil {
			return errors.New("--from-env 的变量名不合法")
		}
	}
	if *useStdin && term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("--stdin 拒绝交互式 TTY；请用管道/重定向，避免键盘回显泄露")
	}

	var value []byte
	var err error
	sourcePath := ""
	switch {
	case strings.TrimSpace(*fromFile) != "":
		sourcePath = strings.TrimSpace(*fromFile)
		value, err = readPutFile(sourcePath)
	case strings.TrimSpace(*fromEnv) != "":
		value, err = readPutEnv(strings.TrimSpace(*fromEnv))
	default:
		value, err = readPutStream(os.Stdin, "stdin")
	}
	if err != nil {
		return err
	}
	defer cli.ClearBytes(value)
	if !utf8.Valid(value) {
		return errors.New("写入内容必须是合法 UTF-8（二进制文件型凭据当前不支持）")
	}

	leaseTTL := 0
	if strings.TrimSpace(*grantLease) != "" {
		leaseTTL, err = cli.ParseLeaseDurationWithMode(*grantLease, protocol.LeaseModeRevocable)
		if err != nil {
			return err
		}
		if leaseTTL == 0 {
			return errors.New("--grant-lease 必须大于 0；不申请租约请省略该参数")
		}
	}
	aliases, err := parsePutAliases(*aliasesRaw)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*filename) == "" && sourcePath != "" {
		*filename = filepath.Base(sourcePath)
	}
	if strings.TrimSpace(*contentType) == "" && strings.TrimSpace(*filename) != "" {
		*contentType = mime.TypeByExtension(strings.ToLower(filepath.Ext(strings.TrimSpace(*filename))))
	}
	fieldValue := strings.ToLower(strings.TrimSpace(*field))
	if fieldValue == "" || fieldValue == "auto" {
		fieldValue = autoPutField(value)
	}
	cwd, cwdErr := os.Getwd()
	if cwdErr != nil && leaseTTL > 0 {
		return errors.New("无法确定当前目录，不能安全签发目录范围租约")
	}
	expectedFingerprint := ""
	if strings.TrimSpace(*expectIntakeFingerprint) != "" {
		var fpErr error
		expectedFingerprint, fpErr = cli.NormalizeIntakeFingerprint(*expectIntakeFingerprint)
		if fpErr != nil {
			return fpErr
		}
	}
	ctx, cancel := cli.RequestContext(flags.ttl)
	defer cancel()
	result, err := cli.SubmitPut(ctx, settings, configPath, cli.PutInput{
		Item: item, Aliases: aliases, Category: strings.ToLower(strings.TrimSpace(*category)),
		Field: fieldValue, Value: string(value), Filename: strings.TrimSpace(*filename),
		ContentType: strings.TrimSpace(*contentType), OnConflict: strings.ToLower(strings.TrimSpace(*onConflict)),
		Purpose: flags.purpose, Requester: flags.requester, TTL: flags.ttl, LeaseTTL: leaseTTL, LeaseScopeDir: cwd,
		ExpectIntakeFingerprint: expectedFingerprint,
	})
	if err != nil {
		return err
	}
	if result.Action == protocol.PutActionSkipped {
		deleteNote := ""
		if *deleteSource {
			deleteNote = "，未删除来源文件"
		}
		fmt.Fprintf(os.Stdout, "已跳过：条目 %s 已存在且 on_conflict=skip%s\n", item, deleteNote)
		return nil
	}
	if result.Action != protocol.PutActionAdded && result.Action != protocol.PutActionUpdated {
		return errors.New("批准端返回了未知入库动作")
	}

	if err := updateItemsCacheAfterPut(configPath, item, aliases); err != nil {
		fmt.Fprintf(os.Stderr, "easyGet: 更新本机条目名缓存失败（%v）；不影响已完成的入库\n", err)
	}
	if *deleteSource {
		if err := deletePutSourceIfUnchanged(sourcePath, value); err != nil {
			fmt.Fprintf(os.Stderr, "easyGet: 入库已完成，但源文件安全删除失败（%v）；请手动处理\n", err)
		}
	}
	actionText := "新增"
	if result.Action == protocol.PutActionUpdated {
		actionText = "更新"
	}
	fmt.Fprintf(os.Stdout, "已%s入库：条目 %s，字段 %s，库 rev %d\n", actionText, item, fieldValue, result.VaultRev)
	if result.LeaseWarning != "" {
		fmt.Fprintf(os.Stderr, "easyGet: %s；入库本身已完成，之后取用会走正常审批\n", result.LeaseWarning)
	} else if result.LeaseSaved {
		fmt.Fprintf(os.Stdout, "本机不落盘租约已签发：%s\n", result.LeaseID)
	}
	return nil
}

// autoPutField mirrors the vault routing rule for put: long, multi-line or
// structured JSON file credentials belong in note; short single-line tokens in password.
func autoPutField(value []byte) string {
	if len(value) > 256 || bytes.IndexAny(value, "\r\n") >= 0 {
		return protocol.FieldNote
	}
	trimmed := bytes.TrimSpace(value)
	if (bytes.HasPrefix(trimmed, []byte("{")) || bytes.HasPrefix(trimmed, []byte("["))) && json.Valid(value) {
		return protocol.FieldNote
	}
	return protocol.FieldPassword
}

func deletePutSourceIfUnchanged(path string, original []byte) error {
	current, err := readPutFile(path)
	if err != nil {
		return errors.New("删除前复核源文件失败")
	}
	same := bytes.Equal(current, original)
	cli.ClearBytes(current)
	if !same {
		return errors.New("源文件在等待审批期间已变化，未删除")
	}
	return cli.SecureDeleteFile(path)
}

func readPutStream(r io.Reader, name string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, protocol.MaxPutPlaintextBytes+1))
	if err != nil {
		return nil, fmt.Errorf("无法读取%s", name)
	}
	if len(raw) == 0 {
		return nil, errors.New("写入内容不能为空")
	}
	if len(raw) > protocol.MaxPutPlaintextBytes {
		for i := range raw {
			raw[i] = 0
		}
		return nil, fmt.Errorf("写入内容超过 %d 字节上限", protocol.MaxPutPlaintextBytes)
	}
	return raw, nil
}

func readPutFile(path string) ([]byte, error) {
	file, _, err := cli.OpenRegularFile(path)
	if err != nil {
		return nil, errors.New("来源必须是可读的普通文件（拒绝软链接、FIFO 与目录）")
	}
	defer file.Close()
	return readPutStream(file, "来源文件")
}

func readPutEnv(name string) ([]byte, error) {
	value, ok := os.LookupEnv(name)
	if !ok {
		return nil, fmt.Errorf("环境变量 %s 不存在", name)
	}
	if value == "" {
		return nil, fmt.Errorf("环境变量 %s 为空", name)
	}
	if len(value) > protocol.MaxPutPlaintextBytes {
		return nil, fmt.Errorf("环境变量 %s 超过 %d 字节上限", name, protocol.MaxPutPlaintextBytes)
	}
	return []byte(value), nil
}

func parsePutAliases(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		alias := strings.TrimSpace(part)
		if alias == "" {
			return nil, errors.New("--aliases 里有空别名")
		}
		out = append(out, alias)
	}
	if len(out) > protocol.MaxPutAliases {
		return nil, fmt.Errorf("--aliases 最多 %d 条", protocol.MaxPutAliases)
	}
	return out, nil
}

func updateItemsCacheAfterPut(configPath, item string, aliases []string) error {
	path := cli.ItemsCachePath(configPath)
	if path == "" {
		return nil
	}
	list, err := cli.LoadItems(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		list = cli.ItemList{Version: 1, FetchedAt: time.Now().UTC().Format(time.RFC3339), Items: []cli.ItemEntry{}}
	}
	for i := range list.Items {
		if strings.EqualFold(list.Items[i].Name, item) {
			if aliases != nil {
				list.Items[i].Aliases = append([]string(nil), aliases...)
			}
			return cli.SaveItems(path, list)
		}
	}
	list.Items = append(list.Items, cli.ItemEntry{Name: item, Aliases: append([]string(nil), aliases...)})
	return cli.SaveItems(path, list)
}
