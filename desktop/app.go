package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/boxpayload"
	"github.com/cyancity/easy-unlocker/internal/protocol"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App 是 Wails 绑定面：每个导出方法都是 window.go.main.App.<Name>。
// 线程模型：Wails 从 webview 并发调进来，所有可写状态走 a.mu；
// 明文条目只活在内存里，Lock/关机即清。
type App struct {
	ctx context.Context

	mu             sync.Mutex
	cfg            config
	cached         vaultCache
	vault          *vault // nil = 未解锁
	requester      *cli.Client
	qrSession      *qrPairSession // 进行中的扫码配对，nil = 无
	startupNotice  string
	clipboardSet   func(context.Context, string) error
	clipboardGet   func(context.Context) (string, error)
	emit           func(name string)
	emitData       func(name string, data ...any)
	openFileDialog func(context.Context, wailsRuntime.OpenDialogOptions) (string, error)
	openDirDialog  func(context.Context, wailsRuntime.OpenDialogOptions) (string, error)
	syncMu         sync.Mutex // 串行化 /v1/vault 往返，见 vaultsync.go
	putMu            sync.Mutex
	putInflight      map[string]bool          // mode=put 自动入库中的 request_id，防 3 秒轮询重入
	putCompleted     map[string]putCompletion // 已入库但 receipt/audit 可能还没完成的幂等记录（落盘见 put-completions.json）
	putJournalLoaded bool                     // putCompleted 已从磁盘 journal 载入
	putJournalBroken bool                     // journal 存在但解析失败：put 自动处理 fail-closed
	putConsumedKeys  map[string]time.Time     // 已提交的 request_key 短时集合，防跨请求重放重写

	clipMu       sync.Mutex
	lastClipHash [32]byte
	hasClipHash  bool

	importMu           sync.Mutex
	importCancelFn     context.CancelFunc
	importSeq          uint64
	importSess         *importEnvSession
	pendingRestore     *pendingRestoreVault
	epoch              uint64 // 单调代次：Lock/Unpair/切换恢复源时递增，防 Unlock 并发复活
	beforeUnlockCommit func() // 仅测试用：在 Argon2id 完成后、重新加锁提交前触发

	windowHidden atomic.Bool         // 窗口被关到托盘
	quitting     atomic.Bool         // 托盘「退出」= 真退出，绕过 hide-on-close
	autoPinned   atomic.Bool         // 通知时顶过 AlwaysOnTop，pending 清零时撤
	autoShown    atomic.Bool         // 通知把隐藏的窗口弹了出来，pending 清零时收回
	seenReqs     map[string]struct{} // 已知 pending 请求 id，后台提醒去重用
}

func NewApp() *App {
	app := &App{
		clipboardSet:   wailsRuntime.ClipboardSetText,
		clipboardGet:   wailsRuntime.ClipboardGetText,
		openFileDialog: wailsRuntime.OpenFileDialog,
		openDirDialog:  wailsRuntime.OpenDirectoryDialog,
	}
	app.emit = func(name string) {
		if app.ctx != nil {
			wailsRuntime.EventsEmit(app.ctx, name)
		}
	}
	app.emitData = func(name string, data ...any) {
		if app.ctx != nil {
			wailsRuntime.EventsEmit(app.ctx, name, data...)
		}
	}
	var notices []string
	if path, err := configPath(); err == nil {
		if herr := hardenExistingPrivateFile(path); herr != nil {
			msg := "安全提示：加固已有 desktop.json 私有权限失败，请检查文件权限或所有者。"
			notices = append(notices, msg)
			log.Println("security harden desktop.json failed:", herr)
		}
	}
	if path, err := vaultCachePath(); err == nil {
		if herr := hardenExistingPrivateFile(path); herr != nil {
			msg := "安全提示：加固已有 vault-cache.json 私有权限失败，请检查文件权限或所有者。"
			notices = append(notices, msg)
			log.Println("security harden vault-cache.json failed:", herr)
		}
	}
	cfg, _ := loadConfig()
	app.cfg = cfg
	app.cached = loadVaultCache()
	app.requester = cfg.requesterClient()
	if cleaned, err := cleanupLeakedApproverToken(cfg, easyGetConfigPathFn()); err != nil {
		msg := "安全提示：检查或清理 easyGet 配置中的桌面 approver 令牌失败（" + err.Error() + "），请手动检查 easyGet 配置并改用独立 requester 令牌。"
		notices = append(notices, msg)
		log.Println("security cleanup failed:", err)
	} else if cleaned {
		msg := "安全升级：已从 easyGet 配置中清除桌面批准端（approver）高权限令牌，桌面会自动为 easyGet 申请独立的 requester 令牌。"
		notices = append(notices, msg)
		log.Println("security:", msg)
	}
	if len(notices) > 0 {
		app.startupNotice = strings.Join(notices, "\n")
	}
	return app
}

// ConsumeStartupNotice returns and clears any one-time startup security notice for the UI.
func (a *App) ConsumeStartupNotice() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	notice := a.startupNotice
	a.startupNotice = ""
	return notice
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	a.initToast()
	go a.watchSessionLock()
	go a.watchPending()
	go a.watchVault()
	go a.runTray()
	go func() {
		if err := a.ensureRequesterToken(); err != nil {
			log.Println("ensure requester token:", err)
		}
	}()
}

// ---------- 状态 ----------

type statusView struct {
	Paired       bool   `json:"paired"`
	BrokerURL    string `json:"broker_url"`
	DeviceName   string `json:"device_name"`
	Role         string `json:"role"`
	VaultState   string `json:"vault_state"` // none | locked | unlocked
	VaultItems   int    `json:"vault_items"`
	VaultID      string `json:"vault_id"`
	SyncedAt     string `json:"synced_at"`
	HasLocalBlob bool   `json:"has_local_blob"`
	Version      string `json:"version"`
}

// Version 供前端状态栏展示；release.sh 注入 tag，本地构建是 dev。
func (a *App) Version() string { return version }

func (a *App) Status() statusView {
	a.mu.Lock()
	defer a.mu.Unlock()
	state := "none"
	if a.vault != nil {
		state = "unlocked"
	} else if a.cached.Blob != "" {
		state = "locked"
	}
	view := statusView{
		Paired:       a.cfg.Token != "",
		BrokerURL:    a.cfg.BrokerURL,
		DeviceName:   a.cfg.DeviceName,
		Role:         a.cfg.Role,
		VaultState:   state,
		SyncedAt:     a.cached.UpdatedAt,
		Version:      version,
		HasLocalBlob: a.cached.Blob != "",
	}
	if a.vault != nil {
		view.VaultItems = len(a.vault.plain.Items)
		view.VaultID = a.vault.plain.VaultID
	}
	return view
}

// ---------- 配对 ----------

// Pair 用手机上的一次性码换设备令牌。role=approver 的码 → 这台机器也是批准端，
// 另铸一张 requester 令牌给 easyGet；approver 令牌不会写入 CLI 配置。
func (a *App) Pair(brokerURL, code string) (statusView, error) {
	host, _ := os.Hostname()
	result, err := cli.PairClaimFull(brokerURL, code, host+" (desktop)")
	if err != nil {
		return statusView{}, err
	}
	cfg := config{
		BrokerURL:  strings.TrimRight(strings.TrimSpace(brokerURL), "/"),
		Token:      result.DeviceToken,
		Role:       result.Role,
		DeviceName: result.Name,
	}
	return a.adoptPairing(cfg)
}

// Unpair 撤销自己这台设备的令牌并清掉本地状态（= 登出这台机器）。全程持 syncMu，与同步、补铸互斥。
func (a *App) Unpair() error {
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	a.mu.Lock()
	client := newBrokerClient(a.cfg.BrokerURL, a.cfg.Token)
	requesterID := a.cfg.RequesterDeviceID
	a.mu.Unlock()
	if requesterID != "" {
		_ = client.revokeDevice(requesterID)
	}
	// 找自己的设备 id：撤销端点只认 id，不认令牌。
	devices, err := client.devices()
	var selfID string
	if err == nil {
		for _, d := range devices {
			if d.Current {
				selfID = d.ID
			}
		}
	}
	if selfID != "" {
		// 服务端撤销失败也继续清本地：本地清了这台机器就再也发不出请求。
		_ = client.revokeDevice(selfID)
	}
	a.mu.Lock()
	a.epoch++
	a.cfg = config{}
	a.requester = nil
	a.seenReqs = nil
	if a.vault != nil {
		a.vault.clear()
	}
	a.vault = nil
	a.cached = vaultCache{}
	a.pendingRestore = nil
	a.mu.Unlock()
	a.clearTrackedClipboard()
	a.resetImportState()
	return wipeConfig()
}

// ---------- vault 锁 ----------

func (a *App) Lock() {
	a.mu.Lock()
	a.epoch++
	if a.vault != nil {
		a.vault.clear()
	}
	a.vault = nil
	a.mu.Unlock()
	a.clearTrackedClipboard()
	a.resetImportState()
}

func (a *App) isVaultUnlocked() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.vault != nil
}

var errVaultLocked = errors.New("库已锁上，请先解锁")

// withVault runs fn while holding a.mu so plaintext reads cannot race with Lock()/clear().
// Callers must copy needed values out and never perform network or UI I/O inside fn.
func (a *App) withVault(fn func(v *vault) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil {
		return errVaultLocked
	}
	return fn(a.vault)
}

func (a *App) requireClient() (*brokerClient, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Token == "" {
		return nil, errors.New("还没有配对——先在「设备」页输入手机上生成的配对码")
	}
	return newBrokerClient(a.cfg.BrokerURL, a.cfg.Token), nil
}

func (a *App) requireApprover() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.Role != "approver" {
		return errors.New("这台设备是取凭据角色，不能批准——用「配对桌面批准端」生成的码重配")
	}
	return nil
}

// Items 只给名字与形状，不给值——值只在批准/复制/按住查看时短暂经过内存。
func (a *App) Items() ([]itemMeta, error) {
	var out []itemMeta
	err := a.withVault(func(v *vault) error {
		out = make([]itemMeta, 0, len(v.plain.Items))
		for _, item := range v.plain.Items {
			out = append(out, buildItemMeta(item))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CopyItem 把条目值写进系统剪贴板，不落盘也不回前端。
func (a *App) CopyItem(name, field string) error {
	var value string
	err := a.withVault(func(v *vault) error {
		item := v.matchItem(name)
		if item == nil {
			return errors.New("库里找不到这条凭据")
		}
		if field == "note" {
			value = item.Note
		} else {
			value = item.Secret
		}
		if value == "" {
			return errors.New("这条没有内容")
		}
		return nil
	})
	if err != nil {
		return err
	}
	setClip := a.clipboardSet
	if setClip == nil {
		setClip = wailsRuntime.ClipboardSetText
	}
	if err := setClip(a.ctx, value); err != nil {
		return err
	}
	valBytes := []byte(value)
	sum := sha256.Sum256(valBytes)
	cli.ClearBytes(valBytes)
	a.recordClipHash(sum)
	cli.ClearBytes(sum[:])
	return nil
}

// ---------- 发起请求（GUI 也能当 requester 用） ----------

// RequestValue 发起一次 write 请求并长轮询等批准，回来时把明文放进剪贴板。
// 用途：桌面也是取凭据端——CLI 之外给 GUI 一条自己的取密路径。
func (a *App) RequestValue(item, purpose string, ttl int) (string, error) {
	a.mu.Lock()
	req := a.requester
	paired := a.cfg.Token != ""
	setClip := a.clipboardSet
	a.mu.Unlock()
	if req == nil && paired {
		return "", errors.New("还没有独立的请求端令牌，网关可达后重启桌面端会自动申请")
	}
	if req == nil {
		return "", errors.New("还没有配对")
	}
	if ttl <= 0 || ttl > 3600 {
		ttl = 300
	}
	key, err := boxpayload.Generate()
	if err != nil {
		return "", errors.New("无法创建传输密钥")
	}
	defer key.Clear()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(ttl)*time.Second)
	defer cancel()
	resp, err := req.Request(ctx, protocol.Request{
		Item:          strings.TrimSpace(item),
		Mode:          protocol.ModeWrite,
		Purpose:       strings.TrimSpace(purpose),
		TTL:           ttl,
		Delivery:      "ephemeral",
		SealPublicKey: key.PublicBase64(),
	})
	if err != nil {
		return "", errors.New("请求失败：" + err.Error())
	}
	if resp.Status != protocol.StatusApproved {
		return "", errors.New("未被批准：" + resp.Status)
	}
	value, err := cli.OpenBoxPayload(resp, key)
	if err != nil {
		return "", err
	}
	defer cli.ClearBytes(value)
	if setClip == nil {
		setClip = wailsRuntime.ClipboardSetText
	}
	if err := setClip(a.ctx, string(value)); err != nil {
		return "", errors.New("无法写入剪贴板")
	}
	sum := sha256.Sum256(value)
	a.recordClipHash(sum)
	cli.ClearBytes(sum[:])
	return "已复制到剪贴板", nil
}

// ---------- 设备管理 ----------

func (a *App) Devices() ([]deviceMeta, error) {
	client, err := a.requireClient()
	if err != nil {
		return nil, err
	}
	return client.devices()
}

func (a *App) RevokeDevice(id string) error {
	if err := a.requireApprover(); err != nil {
		return err
	}
	client, err := a.requireClient()
	if err != nil {
		return err
	}
	return client.revokeDevice(id)
}

func (a *App) RenameDevice(id, name string) error {
	if err := a.requireApprover(); err != nil {
		return err
	}
	client, err := a.requireClient()
	if err != nil {
		return err
	}
	return client.renameDevice(id, name)
}
