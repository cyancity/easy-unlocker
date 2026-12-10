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
	client := cli.NewAgentClient(configPath)
	switch args[0] {
	case "ls":
		leases, err := client.List()
		if err != nil {
			if errors.Is(err, cli.ErrAgentNotRunning) {
				fmt.Fprintln(os.Stdout, "当前没有有效租约")
				return nil
			}
			return fmt.Errorf("无法读取本机租约 agent（可能权限异常或不可信）: %w", err)
		}
		if len(leases) == 0 {
			fmt.Fprintln(os.Stdout, "当前没有有效租约")
			return nil
		}
		for _, l := range leases {
			scope := l.ScopeDir
			if scope == "" {
				scope = "*"
			}
			labels := l.Envs
			if len(labels) == 0 {
				labels = l.Items
			}
			fmt.Fprintf(os.Stdout, "%s\t%s\t剩余 %ds\t范围 %s\n", l.ID, strings.Join(labels, ","), l.RemainingSeconds, scope)
		}
		return nil
	case "revoke":
		fs := flag.NewFlagSet("easyGet lease revoke", flag.ContinueOnError)
		fs.SetOutput(os.Stderr)
		all := fs.Bool("all", false, "revoke all active leases")
		fs.String("config", "", "config file path")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		id := ""
		if fs.NArg() > 0 {
			id = strings.TrimSpace(fs.Arg(0))
		}
		if !*all && id == "" {
			return errors.New("用法：easyGet lease revoke <id> 或 easyGet lease revoke --all")
		}
		removed, err := client.Revoke(id, *all)
		if err != nil {
			if errors.Is(err, cli.ErrAgentNotRunning) {
				fmt.Fprintln(os.Stdout, "当前没有运行中的租约 agent")
				return nil
			}
			return fmt.Errorf("吊销租约失败（agent 不可信或无法连接）: %w", err)
		}
		fmt.Fprintf(os.Stdout, "已吊销 %d 条租约\n", removed)
		return nil
	default:
		return errors.New("用法：easyGet lease ls | easyGet lease revoke <id>|--all")
	}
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
	if err := cli.WriteConfig(path, brokerURL, grant.DeviceToken); err != nil {
		return err
	}
	fmt.Fprintf(os.Stdout, "已加入，设备名 %s（%s）\n配置写入 %s\n试一下：easyGet ping\n", grant.Name, grant.Role, path)
	return nil
}
