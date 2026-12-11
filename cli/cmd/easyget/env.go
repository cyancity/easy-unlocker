package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// runEnv 取一条凭据，两种放出方式二选一：
//
//	--write-to <path>  落盘到文件（内容会留在这台机器上；禁走租约，写盘后上报落盘审计）
//	--exec "<命令>"    值只交给子进程（环境变量 + 匿名 fd），用完即焚，不落盘
//
// 两种方式互斥；delivery 字段用于让手机把后果显示给用户确认并在服务端强制门禁。
func runEnv(settings cli.Settings, configPath, item string, args []string, name string) (bool, error) {
	flags := newCommonFlags(name, settings)
	writeTo := flagsSetString(flags, "write-to", "", "write the value to this file (stays on disk)")
	writeEnvKey := flagsSetString(flags, "write-env-key", "", "atomically update only this KEY in the --write-to .env file (preserves other lines)")
	execCmd := flagsSetString(flags, "exec", "", "run this command with the value; temporary carrier removed on exit")
	envName := flagsSetString(flags, "env-name", "", "env var carrying the value for --exec (default EASYGET_SECRET)")
	mountAs := flagsSetString(flags, "mount-as", "", "mount the value as this filename in a private temporary directory for --exec")
	field := flagsSetString(flags, "field", "", "which field to release: password (short values) or note (long text)")
	leaseFlag := flagsSetString(flags, "lease", "", "lease duration (e.g. 15m, 2h, 8h, 7d, 30d, or 0 for once)")
	if err := flags.Parse(args); err != nil {
		return false, err
	}
	flags.applyTo(&settings)
	if flags.purpose == "" {
		return false, errors.New("--for 是必需的")
	}
	writeEnvKeySet := false
	mountAsSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "write-env-key" {
			writeEnvKeySet = true
		}
		if f.Name == "mount-as" {
			mountAsSet = true
		}
	})
	envKey, err := resolveWriteEnvKey(writeEnvKeySet, *writeEnvKey, *writeTo, *execCmd)
	if err != nil {
		return false, err
	}
	target, delivery, err := resolveReleaseTarget(*writeTo, *execCmd)
	if err != nil {
		return false, err
	}
	if mountAsSet {
		if strings.TrimSpace(*mountAs) == "" {
			return false, errors.New("--mount-as 不能为空")
		}
		if delivery != protocol.DeliveryEphemeral {
			return false, errors.New("--mount-as 只能配合 --exec 使用；永久落盘请用 --write-to")
		}
		if err := cli.ValidateMountFilename(*mountAs); err != nil {
			return false, err
		}
	}
	wanted, err := resolveField(*field)
	if err != nil {
		return false, err
	}
	leaseTTL := settings.LeaseTTL
	if strings.TrimSpace(*leaseFlag) != "" {
		leaseTTL, err = cli.ParseLeaseDurationWithMode(*leaseFlag, protocol.LeaseModeRevocable)
		if err != nil {
			return false, err
		}
	}
	if delivery != protocol.DeliveryEphemeral {
		if strings.TrimSpace(*leaseFlag) != "" && leaseTTL > 0 {
			return false, errors.New("--write-to 落盘模式不支持 --lease，每次落盘必须经手机确认")
		}
		leaseTTL = 0
	}

	// Only ephemeral child-process delivery (--exec) may read or store local leases.
	// Lookup is strictly scoped by (broker_url, pairing_token) and (item, field).
	cwd, _ := os.Getwd()
	agent := cli.NewAgentClientWithScope(configPath, settings.BrokerURL, settings.PairingToken)
	var value []byte
	if delivery == protocol.DeliveryEphemeral {
		unlocked, hit, uerr := tryUnlockRevocableLease(settings, configPath, delivery, item, wanted, cwd, flags.purpose)
		if uerr != nil {
			return false, uerr
		}
		if hit {
			value = unlocked
		} else if cached, cerr := agent.Get([]cli.LeaseQuery{{Item: item, Field: wanted}}, cwd); cerr == nil {
			if hitVal, ok := cached[item]; ok {
				value = []byte(hitVal)
			}
		} else if !errors.Is(cerr, cli.ErrAgentNotRunning) {
			fmt.Fprintf(os.Stderr, "easyGet: 读取本机租约失败（%v），已回退到正常审批\n", cerr)
		}
	}

	usedBroker := false
	var approvedRequestID string
	if value == nil {
		usedBroker = true
		request := protocol.Request{
			Item:      item,
			Mode:      protocol.ModeWrite,
			Purpose:   flags.purpose,
			TTL:       flags.ttl,
			Target:    target,
			Requester: flags.requester,
			Delivery:  delivery,
			Field:     wanted,
			LeaseTTL:  leaseTTL,
		}
		if delivery == protocol.DeliveryEphemeral && leaseTTL > 0 {
			request.LeaseMode = protocol.LeaseModeRevocable
		}
		raw, resp, err := releaseWithResponse(settings, request)
		if err != nil {
			return usedBroker, err
		}
		approvedRequestID = resp.RequestID
		if delivery == protocol.DeliveryEphemeral && (leaseTTL > 0 || len(resp.Leases) > 0) {
			if bundle, berr := protocol.DecodeBundlePayload(raw, leaseTTL); berr == nil {
				cli.ClearBytes(raw)
				if len(bundle.Items) == 0 {
					return usedBroker, errors.New("手机回的租约载荷为空条目：已丢弃，没有落盘也没有打印")
				}
				bi := bundle.Items[0]
				value = []byte(bi.Value)
				if bundle.LeaseTTL > 0 {
					legacyEntries := saveRevocableLeases(settings, configPath, delivery, "", bundle.LeaseTTL, resp.Leases, []revocableSaveEntry{{
						Item:           item,
						RequestedField: wanted,
						ReleasedField:  bi.Field,
						LeaseID:        bi.LeaseID,
						Value:          bi.Value,
					}})
					if len(legacyEntries) > 0 {
						if _, _, perr := agent.EnsureAndPut(configPath, legacyEntries, bundle.LeaseTTL, flags.requester, ""); perr != nil {
							fmt.Fprintf(os.Stderr, "easyGet: 写入本机租约失败（%v），本次仍正常执行，后续将回退到正常审批\n", perr)
						}
					}
				}
			} else if isBundleEnvelopeJSON(raw) {
				cli.ClearBytes(raw)
				return usedBroker, fmt.Errorf("手机回的租约载荷无效（%v）：已丢弃，没有落盘也没有打印", berr)
			} else {
				value = raw
			}
		} else {
			value = raw
		}
	}
	defer cli.ClearBytes(value)

	if delivery == protocol.DeliveryEphemeral {
		var code int
		var err error
		if strings.TrimSpace(*mountAs) == "" {
			code, err = cli.RunWithSecret(*execCmd, value, item, *envName)
		} else {
			code, err = cli.RunWithSecretFileMount(*execCmd, value, item, *envName, *mountAs)
		}
		if err != nil {
			return usedBroker, err
		}
		if code != 0 {
			return usedBroker, exitError{code: code}
		}
		return usedBroker, nil
	}
	if envKey != "" {
		if err := cli.WriteEnvKey(target, envKey, value); err != nil {
			return usedBroker, err
		}
	} else {
		if err := cli.WriteSecret(target, value); err != nil {
			return usedBroker, err
		}
	}
	reportDiskWriteAudit(settings, approvedRequestID, target, envKey)
	fmt.Fprintln(os.Stdout, "已完成")
	return usedBroker, nil
}

func isBundleEnvelopeJSON(raw []byte) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return false
	}
	kindRaw, ok := fields["kind"]
	if !ok {
		return false
	}
	var kind string
	if err := json.Unmarshal(kindRaw, &kind); err != nil || kind != "bundle" {
		return false
	}
	_, hasV := fields["v"]
	_, hasItems := fields["items"]
	_, hasTTL := fields["lease_ttl"]
	return hasV || hasItems || hasTTL
}

// resolveField 把 --field 的取值翻译成协议里的字段名。
//
// 空串 = 不指定：批准端按自己的规则挑（有密码放密码，没密码放备注）。
// 指定了也只是一张建议——批准页上仍然可以改，用户看得见放出去的是哪一栏。
func resolveField(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "", nil
	case protocol.FieldPassword:
		return protocol.FieldPassword, nil
	case protocol.FieldNote:
		return protocol.FieldNote, nil
	default:
		return "", errors.New("--field 只能是 password（短值：token、密码）或 note（长文本：SSH 私钥、整段 .env）")
	}
}

// resolveReleaseTarget 把 --write-to / --exec 解析成（落盘路径, delivery）。
// 两者互斥，且必须给一个：落盘会留在目标机器上，--exec 只交给子进程。
func resolveReleaseTarget(writeTo, execCommand string) (string, string, error) {
	toFile := strings.TrimSpace(writeTo) != ""
	toExec := strings.TrimSpace(execCommand) != ""
	switch {
	case toFile && toExec:
		return "", "", errors.New("--write-to 与 --exec 互斥：要么落盘到文件，要么只交给子进程")
	case !toFile && !toExec:
		return "", "", errors.New("必须给一个：--write-to <path>（落盘）或 --exec \"<命令>\"（不落盘）")
	case toExec:
		return "", protocol.DeliveryEphemeral, nil
	default:
		return writeTo, protocol.DeliveryFile, nil
	}
}

func resolveWriteEnvKey(set bool, writeEnvKey, writeTo, execCommand string) (string, error) {
	if !set {
		return "", nil
	}
	if strings.TrimSpace(writeEnvKey) == "" {
		return "", errors.New("--write-env-key 不能为空")
	}
	if strings.TrimSpace(execCommand) != "" {
		return "", errors.New("--write-env-key 不能与 --exec 同时使用")
	}
	if strings.TrimSpace(writeTo) == "" {
		return "", errors.New("--write-env-key 需要配合 --write-to <path> 指定目标 .env 文件")
	}
	if err := protocol.ValidateEnvName(writeEnvKey); err != nil {
		return "", errors.New("--write-env-key 键名无效（仅允许 ASCII 字母/数字/下划线，且不能以数字开头）")
	}
	return writeEnvKey, nil
}

func runGeneric(settings cli.Settings, item string, args []string) error {
	if !hasFlag(args, "write-to") && !hasFlag(args, "exec") && !hasFlag(args, "write-env-key") {
		return runSSH(settings, item, args)
	}
	_, err := runEnv(settings, configArg(args), item, args, "easyGet")
	return err
}
