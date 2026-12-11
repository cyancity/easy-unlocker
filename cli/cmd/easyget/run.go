package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func runBatch(settings cli.Settings, configPath string, args []string) (bool, error) {
	flagArgs, cmdArgv := splitDoubleDash(args)
	flags := newCommonFlags("easyGet run", settings)
	onlyFlag := flagsSetString(flags, "only", "", "comma-separated env or item names from .easyget")
	itemsFlag := flagsSetString(flags, "items", "", "explicit NAME[=item],... (ignores .easyget)")
	leaseFlag := flagsSetString(flags, "lease", "", "lease duration (e.g. 15m, 2h, 8h, 7d, 30d, or 0 for once)")
	leaseScope := flagsSetString(flags, "lease-scope", "", "optional scope: \"here\" binds lease to manifest/current directory")
	allowPartial := flags.Bool("allow-partial", false, "run command even if the phone unchecked some requested items")
	if err := flags.Parse(flagArgs); err != nil {
		return false, err
	}
	flags.applyTo(&settings)
	if len(cmdArgv) == 0 {
		return false, errors.New("用法：easyGet run --for \"...\" [--lease 2h] -- <命令> [参数...]")
	}
	if strings.TrimSpace(flags.purpose) == "" {
		return false, errors.New("--for 是必需的")
	}

	cwd, _ := os.Getwd()
	items, scopeRoot, err := resolveRunItems(*itemsFlag, *onlyFlag, cwd)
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
	scopeDir := ""
	switch strings.TrimSpace(*leaseScope) {
	case "":
	case "here":
		scopeDir = scopeRoot
	default:
		return false, errors.New("--lease-scope 目前只支持 here")
	}

	return executeRunWithAgent(settings, configPath, flags, items, cmdArgv, cwd, leaseTTL, scopeDir, *allowPartial)
}

func executeRunWithAgent(
	settings cli.Settings,
	configPath string,
	flags *commonFlags,
	items []protocol.BundleItem,
	cmdArgv []string,
	cwd string,
	leaseTTL int,
	scopeDir string,
	allowPartial bool,
) (bool, error) {
	agent := cli.NewAgentClientWithScope(configPath, settings.BrokerURL, settings.PairingToken)
	resolved := make(map[string]string, len(items))
	var pendingLegacy []cli.LeaseQuery
	for _, it := range items {
		unlocked, hit, uerr := tryUnlockRevocableLease(settings, configPath, protocol.DeliveryEphemeral, it.Item, it.Field, cwd, flags.purpose)
		if uerr != nil {
			return false, uerr
		}
		if hit {
			resolved[it.Env] = string(unlocked)
			cli.ClearBytes(unlocked)
			continue
		}
		pendingLegacy = append(pendingLegacy, cli.LeaseQuery{Env: it.Env, Item: it.Item, Field: it.Field})
	}
	if len(pendingLegacy) > 0 {
		if cached, err := agent.Get(pendingLegacy, cwd); err == nil {
			for k, v := range cached {
				resolved[k] = v
			}
		} else if !errors.Is(err, cli.ErrAgentNotRunning) {
			fmt.Fprintf(os.Stderr, "easyGet: 读取本机租约失败（%v），已回退到正常审批\n", err)
		}
	}

	var missing []protocol.BundleItem
	for _, it := range items {
		if _, ok := resolved[it.Env]; !ok {
			missing = append(missing, it)
		}
	}

	usedBroker := false
	if len(missing) > 0 {
		usedBroker = true
		req := protocol.Request{
			Item:      protocol.ReservedBundleItem,
			Mode:      protocol.ModeWrite,
			Purpose:   flags.purpose,
			TTL:       flags.ttl,
			Requester: flags.requester,
			Delivery:  protocol.DeliveryEphemeral,
			Items:     missing,
			LeaseTTL:  leaseTTL,
		}
		if leaseTTL > 0 {
			req.LeaseMode = protocol.LeaseModeRevocable
		}
		raw, resp, err := releaseWithResponse(settings, req)
		if err != nil {
			return usedBroker, err
		}
		defer cli.ClearBytes(raw)

		bundle, err := protocol.DecodeBundlePayload(raw, leaseTTL)
		if err != nil {
			return usedBroker, fmt.Errorf("手机回的载荷不是合法的批量载荷（%v）：已丢弃，没有落盘也没有打印。多半是 App 版本过旧，升级后重试", err)
		}

		approvedByEnv := make(map[string]protocol.BundlePayloadItem, len(bundle.Items))
		for _, bi := range bundle.Items {
			approvedByEnv[bi.Env] = bi
		}

		var unapproved []string
		// Only accept and cache entries that were explicitly requested in `missing`.
		entriesToSave := make([]revocableSaveEntry, 0, len(missing))
		for _, want := range missing {
			if bi, ok := approvedByEnv[want.Env]; ok {
				resolved[want.Env] = bi.Value
				entriesToSave = append(entriesToSave, revocableSaveEntry{
					Env:            want.Env,
					Item:           want.Item,
					RequestedField: want.Field,
					ReleasedField:  bi.Field,
					LeaseID:        bi.LeaseID,
					Value:          bi.Value,
				})
			} else {
				unapproved = append(unapproved, want.Env)
			}
		}
		if len(unapproved) > 0 && !allowPartial {
			fmt.Fprintf(os.Stderr, "手机端未放行以下变量：%s（使用 --allow-partial 可带着缺项运行）\n", strings.Join(unapproved, ", "))
			return usedBroker, errors.New("部分条目未获批准，已取消执行")
		}

		if bundle.LeaseTTL > 0 && len(entriesToSave) > 0 {
			legacyEntries := saveRevocableLeases(settings, configPath, protocol.DeliveryEphemeral, scopeDir, bundle.LeaseTTL, resp.Leases, entriesToSave)
			if len(legacyEntries) > 0 {
				if _, _, perr := agent.EnsureAndPut(configPath, legacyEntries, bundle.LeaseTTL, flags.requester, scopeDir); perr != nil {
					fmt.Fprintf(os.Stderr, "easyGet: 写入本机租约失败（%v），本次仍正常执行，后续将回退到正常审批\n", perr)
				}
			}
		}
	}

	unmount, err := applySecretMounts(resolved, items)
	if err != nil {
		return usedBroker, err
	}
	defer unmount()

	code, err := cli.RunCommandWithEnv(cmdArgv, resolved)
	if err != nil {
		return usedBroker, err
	}
	if code != 0 {
		return usedBroker, exitError{code: code}
	}
	return usedBroker, nil
}

func applySecretMounts(resolved map[string]string, items []protocol.BundleItem) (func(), error) {
	mountByEnv := make(map[string]string)
	for _, item := range items {
		if item.Mount != "" {
			mountByEnv[item.Env] = item.Mount
		}
	}
	if len(mountByEnv) == 0 {
		return func() {}, nil
	}
	inputs := make([]cli.MountedSecret, 0, len(mountByEnv))
	for env, filename := range mountByEnv {
		value, ok := resolved[env]
		if !ok {
			continue
		}
		inputs = append(inputs, cli.MountedSecret{Env: env, Filename: filename, Value: []byte(value)})
	}
	if len(inputs) == 0 {
		return func() {}, nil
	}
	mounts, err := cli.MountSecrets(inputs)
	for i := range inputs {
		cli.ClearBytes(inputs[i].Value)
	}
	if err != nil {
		return nil, err
	}
	for env, path := range mounts.Paths {
		resolved[env] = path
	}
	return mounts.Cleanup, nil
}

func resolveRunItems(itemsFlag, onlyFlag, cwd string) ([]protocol.BundleItem, string, error) {
	if strings.TrimSpace(itemsFlag) != "" {
		items, err := cli.ParseInlineItems(itemsFlag)
		return items, cwd, err
	}
	manifestPath, err := cli.FindManifest(cwd)
	if err != nil {
		return nil, "", errors.New("找不到 .easyget 清单；请在项目或父目录创建 .easyget，或传 --items NAME[=item],...")
	}
	all, err := cli.ParseManifest(manifestPath)
	if err != nil {
		return nil, "", err
	}
	scopeRoot := filepath.Dir(manifestPath)
	if strings.TrimSpace(onlyFlag) != "" {
		selected, err := cli.SelectManifestItems(all, onlyFlag)
		return selected, scopeRoot, err
	}
	return all, scopeRoot, nil
}

func splitDoubleDash(args []string) ([]string, []string) {
	for i, arg := range args {
		if arg == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}
