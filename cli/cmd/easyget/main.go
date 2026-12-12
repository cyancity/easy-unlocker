package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		var exit exitError
		if errors.As(err, &exit) {
			os.Exit(exit.code)
		}
		fmt.Fprintln(os.Stderr, "easyGet:", err)
		os.Exit(1)
	}
}

// exitError 用来把已经向用户解释过的失败转换成明确的进程退出码。
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit code %d", e.code) }

func run(args []string) error {
	if len(args) == 0 {
		return usageError()
	}
	if isHelpArg(args[0]) {
		printHelp()
		return nil
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Fprintln(os.Stdout, version)
		return nil
	}
	// 子命令位置的 `-h`：`easyGet env -h` 里 "-h" 本来会被当成条目名。
	if args[0] == "fill" && (len(args) == 1 || isHelpArg(args[1])) {
		printFillHelp()
		return nil
	}
	if args[0] == "capture" && (len(args) == 1 || isHelpArg(args[1])) {
		printCaptureHelp()
		return nil
	}
	if len(args) > 1 && isHelpArg(args[1]) &&
		(args[0] == "env" || args[0] == "ssh" || args[0] == "ping" || args[0] == "list" || args[0] == "run" || args[0] == "join" || args[0] == "lease" || args[0] == "agent" || args[0] == "import-env" || args[0] == "put" || args[0] == "mcp") {
		printHelp()
		return nil
	}
	configPath := configArg(args)
	if args[0] == "agent" {
		return runAgent(configPath, args[1:])
	}
	if args[0] == "lease" {
		return runLease(configPath, args[1:])
	}
	settings, err := cli.LoadSettings(configPath)
	if err != nil {
		return err
	}
	if args[0] == "ping" {
		return runPing(settings, args[1:])
	}
	if args[0] == "run" {
		usedBroker, err := runBatch(settings, configPath, args[1:])
		if err == nil && usedBroker {
			maybeNotifyUpdate(settings, configPath)
		}
		return err
	}
	if args[0] == "join" {
		return runJoin(settings, configPath, args[1:])
	}
	if args[0] == "put" {
		if len(args) < 2 {
			return errors.New("用法：easyGet put <item> (--from-file <path> | --stdin | --from-env <ENV>) --for \"...\"")
		}
		return runPut(settings, configPath, args[1:])
	}
	if args[0] == "env" {
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New("用法：easyGet env <item> --write-to <path> --for \"...\"（落盘）或 easyGet env <item> --exec \"<命令>\" --for \"...\"（不落盘）")
		}
		usedBroker, err := runEnv(settings, configPath, args[1], args[2:], "easyGet env")
		if err == nil && usedBroker {
			maybeNotifyUpdate(settings, configPath)
		}
		return err
	}
	if args[0] == "ssh" {
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return errors.New("用法：easyGet ssh <name> --for \"...\"")
		}
		err := runSSH(settings, args[1], args[2:])
		if err == nil {
			maybeNotifyUpdate(settings, configPath)
		}
		return err
	}
	if args[0] == "list" {
		err := runList(settings, configPath, args[1:])
		if err == nil {
			maybeNotifyUpdate(settings, configPath)
		}
		return err
	}
	if args[0] == "fill" {
		err := runFill(settings, args[1:])
		if err == nil {
			maybeNotifyUpdate(settings, configPath)
		}
		return err
	}
	if args[0] == "mcp" {
		return runMCP(settings, configPath, args[1:])
	}
	if args[0] == "capture" {
		err := runCapture(settings, configPath, args[1:])
		if err == nil {
			maybeNotifyUpdate(settings, configPath)
		}
		return err
	}
	if args[0] == "pair" {
		return runPair(settings, configPath, args[1:])
	}
	if args[0] == "import-env" {
		return runImportEnv(settings, args[1:], importStdio{In: os.Stdin, Out: os.Stdout, Err: os.Stderr})
	}
	return runGeneric(settings, args[0], args[1:])
}

func runPing(settings cli.Settings, args []string) error {
	flags := newCommonFlags("easyGet ping", settings)
	if err := flags.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := (cli.Client{BrokerURL: flags.broker, PairingToken: flags.token, NoProxy: flags.noProxy}).Ping(ctx); err != nil {
		return err
	}
	fmt.Fprintln(os.Stdout, "正常：Broker 可达")
	// ping 是诊断命令，顺带直报版本对比（不走一天一次的限频）。
	client := cli.Client{BrokerURL: flags.broker, PairingToken: flags.token, NoProxy: flags.noProxy}
	latest, verr := client.BrokerVersion(ctx)
	switch {
	case verr == nil && isReleaseVersion(version) && isReleaseVersion(latest):
		if compareVersions(latest, version) > 0 {
			fmt.Fprintf(os.Stdout, "有新版本 %s（当前 %s）。升级：curl -L -o /tmp/easyGet \"https://github.com/cyancity/easy-unlocker/releases/latest/download/easyGet-$(uname -s | tr 'A-Z' 'a-z')-$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')\" && install -m 755 /tmp/easyGet ~/.local/bin/easyGet\n", latest, version)
		} else {
			fmt.Fprintln(os.Stdout, "已是最新版本："+version)
		}
	case verr == nil && latest == "":
		// 老 Broker 没有 /v1/version——跳过，不算异常。
	}
	return nil
}

// release 走完「请求 → 手机批准 → 解开信封」，把明文交给调用方；写不写盘由调用方决定。
func release(settings cli.Settings, request protocol.Request) ([]byte, error) {
	value, _, err := releaseWithResponse(settings, request)
	return value, err
}

// releaseWithResponse 走完长轮询并返回解封后的明文与完整 Response（含 request_id 与 leases）。
func releaseWithResponse(settings cli.Settings, request protocol.Request) ([]byte, protocol.Response, error) {
	return releaseWithResponseContext(context.Background(), settings, request)
}

// releaseWithResponseContext is releaseWithResponse with caller cancellation preserved.
func releaseWithResponseContext(parent context.Context, settings cli.Settings, request protocol.Request) ([]byte, protocol.Response, error) {
	boxKey, err := boxpayload.Generate()
	if err != nil {
		return nil, protocol.Response{}, errors.New("无法创建本次传输密钥")
	}
	defer boxKey.Clear()
	request.SealPublicKey = boxKey.PublicBase64()
	ttl := request.TTL
	if ttl < 1 {
		ttl = 1
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(ttl+15)*time.Second)
	defer cancel()
	client := cli.Client{BrokerURL: settings.BrokerURL, PairingToken: settings.PairingToken, NoProxy: settings.NoProxy}
	response, err := client.Request(ctx, request)
	if err != nil {
		return nil, protocol.Response{}, err
	}
	switch response.Status {
	case protocol.StatusApproved:
		value, err := cli.OpenBoxPayload(response, boxKey)
		if err != nil {
			return nil, protocol.Response{}, err
		}
		return cli.NormalizeSecret(value), response, nil
	case protocol.StatusDenied:
		fmt.Fprintln(os.Stderr, "已拒绝：手机端拒绝了本次请求")
		return nil, protocol.Response{}, errors.New("request denied")
	case protocol.StatusExpired:
		fmt.Fprintln(os.Stderr, "已过期：批准超时")
		return nil, protocol.Response{}, errors.New("request expired")
	default:
		return nil, protocol.Response{}, errors.New("凭据发放失败")
	}
}

type commonFlags struct {
	*flag.FlagSet
	purpose   string
	ttl       int
	requester string
	broker    string
	token     string
	noProxy   bool
}

// 把解析出来的连接参数写回 settings：runWrite/runGeneric 经由 settings 传参，
// 不写回的话 --broker/--token 会被静默忽略（runSSH/runPing 直接用 flags，没这个问题）。
func (f *commonFlags) applyTo(settings *cli.Settings) {
	settings.BrokerURL = f.broker
	settings.PairingToken = f.token
	settings.Requester = f.requester
	settings.NoProxy = f.noProxy
}

func newCommonFlags(name string, settings cli.Settings) *commonFlags {
	flags := &commonFlags{FlagSet: flag.NewFlagSet(name, flag.ContinueOnError)}
	flags.SetOutput(os.Stderr)
	flags.StringVar(&flags.purpose, "for", "", "why this credential is needed (shown on the phone)")
	flags.IntVar(&flags.ttl, "ttl", 300, "seconds the request stays approvable")
	flags.StringVar(&flags.requester, "requester", settings.Requester, "who is asking (default user@host)")
	flags.StringVar(&flags.broker, "broker", settings.BrokerURL, "broker base URL")
	flags.StringVar(&flags.token, "token", "", "pairing token")
	flags.BoolVar(&flags.noProxy, "no-proxy", false, "connect to the broker directly, ignoring http_proxy/https_proxy")
	flags.String("config", "", "config file path (already read at startup)")
	if flags.token == "" {
		flags.token = settings.PairingToken
	}
	return flags
}

func flagsSetString(flags *commonFlags, name, value, usage string) *string {
	return flags.String(name, value, usage)
}

func configArg(args []string) string {
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			break
		}
		if args[i] == "--config" && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(args[i], "--config=") {
			return strings.TrimPrefix(args[i], "--config=")
		}
	}
	return ""
}

func hasFlag(args []string, name string) bool {
	for _, arg := range args {
		if arg == "--"+name || strings.HasPrefix(arg, "--"+name+"=") {
			return true
		}
	}
	return false
}

// runPair 用手机 App 生成的一次性配对码，把这台机器换到一张设备令牌并写进配置。
// 配对之后这台机器就是一个独立的请求方：不再依赖全局 pairing token。
func runPair(settings cli.Settings, configPath string, args []string) error {
	flags := newCommonFlags("easyGet pair", settings)
	code := flagsSetString(flags, "code", "", "手机 App 生成的一次性配对码")
	name := flagsSetString(flags, "name", "", "这台机器的名字（默认 user@host）")
	if err := flags.Parse(args); err != nil {
		return err
	}
	flags.applyTo(&settings)
	if strings.TrimSpace(*code) == "" {
		return errors.New("需要 --code（手机 App → 设置 → 设备 → 添加设备，10 分钟内有效）")
	}
	// 手机设备表里显示的就是这个名字；不给就落到 Broker 的 "device" 兜底，等于没名字。
	if strings.TrimSpace(*name) == "" {
		*name = settings.Requester
	}
	claim, err := cli.PairClaimFull(settings.BrokerURL, *code, *name)
	if err != nil {
		return err
	}
	path := cli.DefaultConfigPath(configPath)
	if err := cli.PinIntakeKeyFromGrant(path, settings.BrokerURL, claim.DeviceToken, claim.IntakePub); err != nil {
		return fmt.Errorf("配对响应里的 vault intake 公钥与本机 pin 冲突（%w）；未写入配置，请不要继续使用这台新设备", err)
	}
	if err := cli.WriteConfig(path, settings.BrokerURL, claim.DeviceToken); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "已配对：设备名 %s（手机「设备」页显示这个名字），令牌有效期至 %s\n配置写入 %s\n试一下：easyGet ping\n", claim.Name, claim.ExpiresAt, path)
	return nil
}

func usageError() error {
	return errors.New("missing arguments: run `easyGet --help`")
}

func isHelpArg(arg string) bool {
	return arg == "-h" || arg == "--help" || arg == "help"
}
