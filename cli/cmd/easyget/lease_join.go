package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

func runAgent(configPath string, args []string) error {
	fs := flag.NewFlagSet("easyGet agent", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgFlag := fs.String("config", configPath, "config file path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolved := *cfgFlag
	agent, err := cli.StartLeaseAgent(cli.LeaseAgentConfig{
		SocketPath: cli.AgentSocketPath(resolved),
		LogPath:    cli.LeaseLogPath(resolved),
	})
	if err != nil {
		return err
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case <-agent.Done():
	case <-sigCh:
		agent.Close()
	}
	return nil
}

func runLease(configPath string, args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Fprintln(os.Stdout, "用法：\n  easyGet lease ls\n  easyGet lease revoke <id> | --all")
		return nil
	}
	switch args[0] {
	case "ls":
		return runLeaseList(configPath, args[1:])
	case "revoke":
		return runLeaseRevoke(configPath, args[1:])
	default:
		return errors.New("用法：easyGet lease ls | easyGet lease revoke <id>|--all")
	}
}

func loadLeaseSettings(configPath, brokerOverride, tokenOverride string, noProxyOverride bool) (cli.Settings, string) {
	settings, err := cli.LoadSettings(configPath)
	if err != nil {
		settings = cli.Settings{}
	}
	if strings.TrimSpace(brokerOverride) != "" {
		settings.BrokerURL = brokerOverride
	}
	if strings.TrimSpace(tokenOverride) != "" {
		settings.PairingToken = tokenOverride
	}
	if noProxyOverride {
		settings.NoProxy = true
	}
	scope := ""
	if strings.TrimSpace(settings.BrokerURL) != "" && strings.TrimSpace(settings.PairingToken) != "" {
		scope = cli.LeaseScopeID(settings.BrokerURL, settings.PairingToken)
	}
	return settings, scope
}

func runLeaseList(configPath string, args []string) error {
	fs := flag.NewFlagSet("easyGet lease ls", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	cfgFlag := fs.String("config", configPath, "config file path")
	brokerFlag := fs.String("broker", "", "broker base URL override")
	tokenFlag := fs.String("token", "", "device token override")
	noProxyFlag := fs.Bool("no-proxy", false, "connect to broker directly")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedCfg := *cfgFlag
	_, scope := loadLeaseSettings(resolvedCfg, *brokerFlag, *tokenFlag, *noProxyFlag)

	store := cli.NewLeaseStore(resolvedCfg)
	revocable, err := store.List(scope)
	if err != nil {
		return fmt.Errorf("无法读取本机可吊销租约（可能权限异常或文件损坏）: %w", err)
	}
	agentClient := cli.NewAgentClient(resolvedCfg)
	legacy, lerr := agentClient.List()
	if lerr != nil && !errors.Is(lerr, cli.ErrAgentNotRunning) {
		return fmt.Errorf("无法读取本机租约 agent（可能权限异常或不可信）: %w", lerr)
	}
	if len(revocable) == 0 && len(legacy) == 0 {
		fmt.Fprintln(os.Stdout, "当前没有有效租约")
		return nil
	}
	for _, r := range revocable {
		scopeText := r.ScopeDir
		if scopeText == "" {
			scopeText = "*"
		}
		label := r.Item
		if r.Field != "" {
			label += "." + r.Field
		} else if r.RequestedField != "" {
			label += "." + r.RequestedField
		}
		fmt.Fprintf(os.Stdout, "%s\t%s\t剩余 %s\t可吊销\t范围 %s\n", r.ID, label, formatLeaseRemaining(r.RemainingSeconds), scopeText)
	}
	for _, l := range legacy {
		scopeText := l.ScopeDir
		if scopeText == "" {
			scopeText = "*"
		}
		labels := l.Envs
		if len(labels) == 0 {
			labels = l.Items
		}
		fmt.Fprintf(os.Stdout, "%s\t%s\t剩余 %ds\t范围 %s\n", l.ID, strings.Join(labels, ","), l.RemainingSeconds, scopeText)
	}
	return nil
}

func runLeaseRevoke(configPath string, args []string) error {
	fs := flag.NewFlagSet("easyGet lease revoke", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	all := fs.Bool("all", false, "revoke all active leases")
	cfgFlag := fs.String("config", configPath, "config file path")
	brokerFlag := fs.String("broker", "", "broker base URL override")
	tokenFlag := fs.String("token", "", "device token override")
	noProxyFlag := fs.Bool("no-proxy", false, "connect to broker directly")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id := ""
	if fs.NArg() > 0 {
		id = strings.TrimSpace(fs.Arg(0))
	}
	if !*all && id == "" {
		return errors.New("用法：easyGet lease revoke <id> 或 easyGet lease revoke --all")
	}

	resolvedCfg := *cfgFlag
	settings, scope := loadLeaseSettings(resolvedCfg, *brokerFlag, *tokenFlag, *noProxyFlag)
	store := cli.NewLeaseStore(resolvedCfg)
	var selfRevokeIDs []string
	removedLocal := 0
	if *all {
		ids, err := store.DeleteAll(scope)
		if err != nil {
			return fmt.Errorf("清理本机可吊销租约失败（可能权限异常）: %w", err)
		}
		removedLocal = len(ids)
		selfRevokeIDs = ids
	} else {
		n, err := store.Delete(id)
		if err != nil {
			return fmt.Errorf("清理本机可吊销租约失败（可能权限异常）: %w", err)
		}
		removedLocal = n
		if n > 0 || protocol.IsValidLeaseID(id) {
			selfRevokeIDs = []string{id}
		}
	}

	brokerRevoked := 0
	if len(selfRevokeIDs) > 0 && strings.TrimSpace(settings.BrokerURL) != "" && strings.TrimSpace(settings.PairingToken) != "" {
		client := cli.Client{
			BrokerURL:    settings.BrokerURL,
			PairingToken: settings.PairingToken,
			NoProxy:      settings.NoProxy,
		}
		for _, rid := range selfRevokeIDs {
			if !protocol.IsValidLeaseID(rid) {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), leaseUnlockTimeout)
			n, rerr := client.SelfRevokeLease(ctx, rid)
			cancel()
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "easyGet: 本地租约 %s 已删除，但同步销毁 Broker 密钥片失败（%v）；请在手机端确认吊销\n", rid, rerr)
				continue
			}
			brokerRevoked += n
		}
	}

	agentClient := cli.NewAgentClient(resolvedCfg)
	removedAgent, aerr := agentClient.Revoke(id, *all)
	if aerr != nil && !errors.Is(aerr, cli.ErrAgentNotRunning) {
		return fmt.Errorf("吊销租约失败（agent 不可信或无法连接）: %w", aerr)
	}

	totalRemoved := removedLocal + removedAgent
	if totalRemoved == 0 && brokerRevoked > 0 {
		totalRemoved = brokerRevoked
	}
	fmt.Fprintf(os.Stdout, "已吊销 %d 条租约\n", totalRemoved)
	return nil
}

func formatLeaseRemaining(seconds int) string {
	if seconds >= 86400 {
		days := seconds / 86400
		hours := (seconds % 86400) / 3600
		if hours > 0 {
			return fmt.Sprintf("%dd%dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	return fmt.Sprintf("%ds", seconds)
}

func runJoin(settings cli.Settings, configPath string, args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		fmt.Fprintln(os.Stdout, "用法：easyGet join <加入链接> [--name <设备名>] [--config <路径>]")
		return nil
	}
	joinURL := strings.TrimSpace(args[0])
	flags := newCommonFlags("easyGet join", settings)
	name := flagsSetString(flags, "name", "", "这台机器的名字（默认 user@host）")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	flags.applyTo(&settings)
	deviceName := strings.TrimSpace(*name)
	if deviceName == "" {
		deviceName = settings.Requester
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute+15*time.Second)
	defer cancel()

	brokerURL, grant, err := cli.RunJoin(ctx, cli.JoinOptions{
		JoinURL:    joinURL,
		DeviceName: deviceName,
		NoProxy:    flags.noProxy,
		OnSubmitted: func(sas, _ string) {
			fmt.Fprintf(os.Stdout, "加入申请已发出，请在手机上核对校验码：%s\n", sas)
		},
	})
	if err != nil {
		return err
	}
	path := cli.DefaultConfigPath(configPath)
	if err := cli.PinIntakeKeyFromGrant(path, brokerURL, grant.DeviceToken, grant.IntakePub); err != nil {
		return fmt.Errorf("配对信封里的 vault intake 公钥与本机 pin 冲突（%w）；未写入配置，请不要继续使用这台新设备", err)
	}
	if err := cli.WriteConfig(path, brokerURL, grant.DeviceToken); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "已加入，设备名 %s（%s）\n配置写入 %s\n试一下：easyGet ping\n", grant.Name, grant.Role, path)
	return nil
}
