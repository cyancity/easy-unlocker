package main

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// listPurpose 是刷新名单时写在批准页上的说明。老版本 App 不认识保留名，会把这句话
// 原样显示在一个普通批准页上，所以「不放出任何值」必须写进去。
const listPurpose = "列出本机可用的条目名（系统请求，不放出任何值）"

// runList 打本机缓存的条目名名单；只有 --refresh 才向手机要一份新的。
//
// 缓存只是告示牌，不是账本：手机端随时可能加过、删过、改过名，这份名单不参与匹配。
func runList(settings cli.Settings, configPath string, args []string) error {
	flags := newCommonFlags("easyGet list", settings)
	refresh := flags.Bool("refresh", false, "ask the phone for a fresh list (costs one approval)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	flags.applyTo(&settings)
	cachePath := cli.ItemsCachePath(configPath)
	if *refresh {
		return runListRefresh(settings, cachePath, flags)
	}
	list, err := cli.LoadItems(cachePath)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("这台机器还没有条目名名单。直接问用户条目名，或跑一次 easyGet list --refresh（手机会要一次指纹）")
	}
	if err != nil {
		return err
	}
	printItems(list)
	warnListAge(list)
	return nil
}

// runListRefresh 用保留条目名走一次普通请求，把手机封回来的名单写进缓存。
func runListRefresh(settings cli.Settings, cachePath string, flags *commonFlags) error {
	purpose := flags.purpose
	if strings.TrimSpace(purpose) == "" {
		purpose = listPurpose
	}
	request := protocol.Request{
		Item:      cli.ReservedListItem,
		Mode:      protocol.ModeWrite,
		Purpose:   purpose,
		TTL:       flags.ttl,
		Requester: flags.requester,
		Delivery:  protocol.DeliveryEphemeral,
	}
	payload, err := release(settings, request)
	if err != nil {
		return err
	}
	defer cli.ClearBytes(payload)
	list, err := cli.ParseItemList(payload)
	if err != nil {
		// 老版本 App 会把 #items 当普通请求渲染：用户手选一条，这里收到的就是一条真实
		// 凭据。所以解析失败时绝不打印、绝不落盘，只报错。
		return fmt.Errorf("手机回的载荷不像是条目名名单（%v）：已丢弃，没有落盘也没有打印。多半是 App 版本过旧，升级后重试", err)
	}
	list.FetchedAt = time.Now().UTC().Format(time.RFC3339)
	if err := cli.SaveItems(cachePath, list); err != nil {
		return err
	}
	printItems(list)
	return nil
}

// printItems 把名单打到 stdout：一行一条，别名跟在括号里。stdout 只放名字，方便直接读；
// 时间与陈旧提示一律走 stderr。
func printItems(list cli.ItemList) {
	for _, entry := range list.Items {
		line := entry.Name
		if len(entry.Aliases) > 0 {
			line += " (" + strings.Join(entry.Aliases, ", ") + ")"
		}
		fmt.Fprintln(os.Stdout, line)
	}
}

// warnListAge 提醒这份名单有多旧，以及该拿它怎么办。
func warnListAge(list cli.ItemList) {
	when := "时间未知"
	if stamp, err := time.Parse(time.RFC3339, list.FetchedAt); err == nil {
		when = fmt.Sprintf("%s（%s前）", stamp.Local().Format("2006-01-02 15:04"), listAge(time.Since(stamp)))
	}
	fmt.Fprintf(os.Stderr, "这份名单取自 %s，共 %d 条。\n", when, len(list.Items))
	fmt.Fprintln(os.Stderr, "它是上一次的快照：手机端之后可能加过、删过、改过名。名字不在里面不等于条目不存在——用户给的名字直接请求就行；要一份新的用 easyGet list --refresh（一次指纹）。")
}

func listAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "不到 1 分钟"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	}
}

func runSSH(settings cli.Settings, item string, args []string) error {
	flags := newCommonFlags("easyGet ssh", settings)
	identityPath := flagsSetString(flags, "identity", "", "existing SSH private key to reuse")
	identityTo := flagsSetString(flags, "identity-to", "", "where to write the ephemeral identity key")
	certTo := flagsSetString(flags, "cert-to", "", "where to write the SSH certificate")
	sshUser := flagsSetString(flags, "ssh-user", defaultSSHUser(), "SSH certificate principal (default: local username)")
	certTTL := flags.Int("cert-ttl", 300, "seconds the issued SSH certificate stays valid (max 86400)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.purpose == "" {
		return errors.New("--for 是必需的")
	}
	if strings.TrimSpace(*sshUser) == "" {
		return errors.New("--ssh-user 不能为空")
	}
	if *certTTL < 1 {
		return errors.New("--cert-ttl 必须为正数")
	}
	if *certTo == "" {
		*certTo = defaultCertPath(item)
	}
	identity, err := cli.PrepareSSHIdentity(*identityPath, *identityTo, *certTo)
	if err != nil {
		return err
	}
	defer identity.Clear()
	boxKey, err := boxpayload.Generate()
	if err != nil {
		return errors.New("无法创建本次传输密钥")
	}
	defer boxKey.Clear()
	request := protocol.Request{
		Item:          item,
		Mode:          protocol.ModeSign,
		Purpose:       flags.purpose,
		TTL:           flags.ttl,
		Requester:     flags.requester,
		PublicKey:     identity.PublicKeyLine(),
		SSHUser:       *sshUser,
		CertTTL:       *certTTL,
		SealPublicKey: boxKey.PublicBase64(),
	}
	ctx, cancel := cli.RequestContext(request.TTL)
	defer cancel()
	response, err := (cli.Client{BrokerURL: flags.broker, PairingToken: flags.token, NoProxy: flags.noProxy}).Request(ctx, request)
	if err != nil {
		return err
	}
	switch response.Status {
	case protocol.StatusApproved:
		cert, err := cli.OpenBoxPayload(response, boxKey)
		if err != nil {
			return err
		}
		defer cli.ClearBytes(cert)
		cert = cli.NormalizeSecret(cert)
		if err := cli.VerifyCertificate(cert, identity, *certTTL, *sshUser); err != nil {
			return err
		}
		if err := cli.WritePublicFile(*certTo, append(cert, '\n')); err != nil {
			return err
		}
		if err := identity.SaveGenerated(); err != nil {
			return err
		}
		if len(identity.GeneratedPEM) > 0 {
			fmt.Fprintf(os.Stdout, "已完成：短时 SSH 证书已写入 %s，临时私钥已写入 %s\n", *certTo, identity.IdentityPath)
		} else {
			fmt.Fprintf(os.Stdout, "已完成：短时 SSH 证书已写入 %s\n", *certTo)
		}
		return nil
	case protocol.StatusDenied:
		fmt.Fprintln(os.Stdout, "已拒绝：手机端拒绝了本次请求")
		return errors.New("request denied")
	case protocol.StatusExpired:
		fmt.Fprintln(os.Stdout, "已过期：批准超时")
		return errors.New("request expired")
	default:
		return errors.New("凭据发放失败")
	}
}

// defaultSSHUser 给证书 principal 的默认值：本机用户名。SSH 登录用的哪个账号，
// 证书就该签给谁，所以默认取本机用户名最贴合实际用法。
func defaultSSHUser() string {
	if value := os.Getenv("USER"); value != "" {
		return value
	}
	if value := os.Getenv("USERNAME"); value != "" {
		return value
	}
	if current, err := user.Current(); err == nil && current.Username != "" {
		return current.Username
	}
	return "unlocker"
}

func defaultCertPath(item string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "easy-unlocker-cert.pub"
	}
	return filepath.Join(home, ".ssh", "easy-unlocker-"+safeFilename(item)+"-cert.pub")
}

func safeFilename(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			builder.WriteRune(r)
		} else {
			builder.WriteByte('-')
		}
	}
	if builder.Len() == 0 {
		return "credential"
	}
	return builder.String()
}
