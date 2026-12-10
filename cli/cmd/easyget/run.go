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

func runBatch(settings cli.Settings, configPath string, args []string) error {
	flagArgs, cmdArgv := splitDoubleDash(args)
	flags := newCommonFlags("easyGet run", settings)
	onlyFlag := flagsSetString(flags, "only", "", "comma-separated env or item names from .easyget")
	itemsFlag := flagsSetString(flags, "items", "", "explicit NAME[=item],... (ignores .easyget)")
	leaseFlag := flagsSetString(flags, "lease", "", "lease duration (e.g. 15m, 2h, 8h, or 0 for once)")
	leaseScope := flagsSetString(flags, "lease-scope", "", "optional scope: \"here\" binds lease to manifest/current directory")
	allowPartial := flags.Bool("allow-partial", false, "run command even if the phone unchecked some requested items")
	if err := flags.Parse(flagArgs); err != nil {
		return err
	}
	flags.applyTo(&settings)
	if len(cmdArgv) == 0 {
		return errors.New("用法：easyGet run --for \"...\" [--lease 2h] -- <命令> [参数...]")
	}
	if strings.TrimSpace(flags.purpose) == "" {
		return errors.New("--for 是必需的")
	}

	cwd, _ := os.Getwd()
	items, scopeRoot, err := resolveRunItems(*itemsFlag, *onlyFlag, cwd)
	if err != nil {
		return err
	}
	leaseTTL := settings.LeaseTTL
	if strings.TrimSpace(*leaseFlag) != "" {
		leaseTTL, err = cli.ParseLeaseDuration(*leaseFlag)
		if err != nil {
			return err
		}
	}
	scopeDir := ""
	switch strings.TrimSpace(*leaseScope) {
	case "":
	case "here":
		scopeDir = scopeRoot
	default:
		return errors.New("--lease-scope 目前只支持 here")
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
) error {
	agent := cli.NewAgentClient(configPath)
	resolved := make(map[string]string, len(items))
	envNames := make([]string, len(items))
	for i, it := range items {
		envNames[i] = it.Env
	}
	if cached, err := agent.Get(envNames, cwd); err == nil {
		for k, v := range cached {
			resolved[k] = v
		}
	}

	var missing []protocol.BundleItem
	for _, it := range items {
		if _, ok := resolved[it.Env]; !ok {
			missing = append(missing, it)
		}
	}

	if len(missing) > 0 {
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
		raw, err := release(settings, req)
		if err != nil {
			return err
		}
		defer cli.ClearBytes(raw)

		bundle, err := protocol.DecodeBundlePayload(raw, leaseTTL)
		if err != nil {
			return fmt.Errorf("手机回的载荷不是合法的批量载荷（%v）：已丢弃，没有落盘也没有打印。多半是 App 版本过旧，升级后重试", err)
		}

		approvedByEnv := make(map[string]protocol.BundlePayloadItem, len(bundle.Items))
		for _, bi := range bundle.Items {
			approvedByEnv[bi.Env] = bi
		}

		var unapproved []string
		for _, want := range missing {
			if bi, ok := approvedByEnv[want.Env]; ok {
				resolved[want.Env] = bi.Value
			} else {
				unapproved = append(unapproved, want.Env)
			}
		}
		if len(unapproved) > 0 && !allowPartial {
			fmt.Fprintf(os.Stderr, "手机端未放行以下变量：%s（使用 --allow-partial 可带着缺项运行）\n", strings.Join(unapproved, ", "))
			return errors.New("部分条目未获批准，已取消执行")
		}

		if bundle.LeaseTTL > 0 && len(bundle.Items) > 0 {
			entries := make([]cli.LeaseEntryInput, 0, len(bundle.Items))
			for _, bi := range bundle.Items {
				entries = append(entries, cli.LeaseEntryInput{Env: bi.Env, Item: bi.Item, Value: bi.Value})
			}
			if err := agent.EnsureRunning(configPath); err == nil {
				_, _, _ = agent.Put(entries, bundle.LeaseTTL, flags.requester, scopeDir)
			}
		}
	}

	code, err := cli.RunCommandWithEnv(cmdArgv, resolved)
	if err != nil {
		return err
	}
	if code != 0 {
		return exitError{code: code}
	}
	return nil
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
