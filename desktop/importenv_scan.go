package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/cyancity/easy-unlocker/cli"
	"github.com/cyancity/easy-unlocker/internal/dotenv"
)

const (
	importMaxDepth           = 2
	importMaxFilesPerRoot    = 200
	importPreviewSortedLimit = 3
	importPreviewConfigLimit = 6
)

// importCandidateRootsFn 返回常见本地项目根目录（绝不遍历整个 HOME），测试可覆盖。
var (
	importCandidateRootsFn = defaultImportCandidateRoots
	osGetwdFn              = os.Getwd
	osUserHomeDirFn        = os.UserHomeDir
)

type importLocationOption struct {
	Path     string   `json:"path"`
	Desc     string   `json:"desc"`
	Checked  bool     `json:"checked"`
	Error    string   `json:"error,omitempty"`
	Files    int      `json:"files"`
	BadFiles []string `json:"bad_files,omitempty"`
}

type importReposInfo struct {
	Count int      `json:"count"`
	Roots []string `json:"roots"`
}

type importLocationsResult struct {
	Locations []importLocationOption `json:"locations"`
	Repos     importReposInfo        `json:"repos"`
}

type scannedEnvKey struct {
	Key        string
	File       string
	Project    string
	RelPath    string
	Line       int
	Empty      bool
	Multiline  bool
	ValueBytes int
	Category   string
	Purpose    string
	ConfigWhy  string
	Unsure     bool
	Guess      string
	GuessCat   string
	Options    []string
	Projects   int
	Usages     []itemUsage
}

var skipDirNames = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true,
	"build": true, "target": true, ".venv": true, "venv": true,
	"__pycache__": true, ".next": true, ".nuxt": true, ".cache": true,
}

func isUnsafeCandidateRoot(p, home string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return true
	}
	clean := filepath.Clean(trimmed)
	if clean == "/" || clean == `\` || filepath.Dir(clean) == clean {
		return true
	}
	// 跨平台识别 Windows 盘符根（如 C:\ 或 C:）
	if len(clean) >= 2 && clean[1] == ':' && (len(clean) == 2 || (len(clean) == 3 && (clean[2] == '\\' || clean[2] == '/'))) {
		return true
	}
	if home != "" && normPathKey(clean) == normPathKey(home) {
		return true
	}
	return false
}

func defaultImportCandidateRoots() []string {
	var roots []string
	seen := map[string]bool{}
	home, _ := osUserHomeDirFn()
	add := func(p string) {
		if isUnsafeCandidateRoot(p, home) {
			return
		}
		clean := filepath.Clean(p)
		key := normPathKey(clean)
		if seen[key] {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return
		}
		seen[key] = true
		roots = append(roots, clean)
	}
	if cwd, err := osGetwdFn(); err == nil && !isUnsafeCandidateRoot(cwd, home) {
		add(cwd)
	}
	if home != "" {
		for _, sub := range []string{"workspace", "projects", "code", "src", "dev", "repos"} {
			add(filepath.Join(home, sub))
		}
	}
	if runtime.GOOS == "windows" {
		for _, p := range []string{`D:\workspace`, `D:\code`, `D:\projects`} {
			add(p)
		}
	}
	return roots
}

func normPathKey(p string) string {
	clean := filepath.Clean(strings.TrimSpace(p))
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func isEnvFileName(name string) bool {
	lower := strings.ToLower(name)
	if lower == ".env" {
		return true
	}
	if !strings.HasPrefix(lower, ".env.") {
		return false
	}
	for _, ignore := range []string{
		".env.example", ".env.sample", ".env.template", ".env.dist",
		".env.defaults", ".env.schema", ".env.bak",
	} {
		if lower == ignore || strings.HasSuffix(lower, strings.TrimPrefix(ignore, ".env")) {
			return false
		}
	}
	return true
}

func probeEnvReadable(path string) error {
	f, info, err := openRegularNoFollow(path)
	if err != nil {
		return err
	}
	_ = f.Close()
	if info.Size() > dotenv.MaxFileBytes {
		return dotenv.ErrTooLarge
	}
	return nil
}

// readDotenvNoFollow 不跟随符号链接、不阻塞地只读解析 .env 文件并立刻清零原始字节缓冲。
func readDotenvNoFollow(path string, onDuplicate dotenv.Policy) ([]dotenv.Entry, error) {
	f, info, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info.Size() > dotenv.MaxFileBytes {
		return nil, dotenv.ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, dotenv.MaxFileBytes+1))
	defer cli.ClearBytes(data)
	if err != nil {
		return nil, errors.New("读取 .env 文件失败")
	}
	if len(data) > dotenv.MaxFileBytes {
		return nil, dotenv.ErrTooLarge
	}
	return dotenv.Parse(data, onDuplicate)
}

// collectEnvFilesReadOnly 在给定路径下以有限深度收集可读普通 .env 文件，绝不跟踪符号链接，
// 也不把符号链接/FIFO/不可读文件放进可读取的 files 列表。
func collectEnvFilesReadOnly(root string, maxDepth int) (files []string, badFiles []string, firstErr string, repos int) {
	info, err := os.Lstat(root)
	if err != nil {
		return nil, nil, "无法访问该位置", 0
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if isEnvFileName(filepath.Base(root)) {
			return nil, []string{root}, fmt.Sprintf("%s 读不了：符号链接已拒绝", root), 0
		}
		return nil, nil, "符号链接路径已拒绝", 0
	}
	if info.Mode().IsRegular() {
		if !isEnvFileName(filepath.Base(root)) {
			return nil, nil, "", 0
		}
		if perr := probeEnvReadable(root); perr != nil {
			return nil, []string{root}, fmt.Sprintf("%s 读不了：%s", root, perr.Error()), 0
		}
		return []string{root}, nil, "", 0
	}
	if !info.IsDir() {
		return nil, nil, "路径既不是普通文件也不是目录", 0
	}
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if len(files)+len(badFiles) >= importMaxFilesPerRoot {
			return
		}
		entries, derr := os.ReadDir(dir)
		if derr != nil {
			if depth == 0 && firstErr == "" {
				firstErr = "整个目录读不了：没有读取权限"
			}
			return
		}
		for _, ent := range entries {
			name := ent.Name()
			full := filepath.Join(dir, name)
			if ent.Type()&os.ModeSymlink != 0 {
				if isEnvFileName(name) {
					badFiles = append(badFiles, full)
					if firstErr == "" {
						firstErr = fmt.Sprintf("其中 %s 读不了：符号链接已拒绝", full)
					}
				}
				continue
			}
			if ent.IsDir() {
				if name == ".git" {
					repos++
					continue
				}
				if skipDirNames[name] || strings.HasPrefix(name, ".") || depth >= maxDepth {
					continue
				}
				walk(full, depth+1)
				continue
			}
			if !isEnvFileName(name) {
				continue
			}
			if perr := probeEnvReadable(full); perr != nil {
				badFiles = append(badFiles, full)
				if firstErr == "" {
					firstErr = fmt.Sprintf("其中 %s 读不了：%s", full, perr.Error())
				}
			} else {
				files = append(files, full)
			}
			if len(files)+len(badFiles) >= importMaxFilesPerRoot {
				return
			}
		}
	}
	walk(root, 0)
	sort.Strings(files)
	sort.Strings(badFiles)
	return files, badFiles, firstErr, repos
}

func inspectLocationReadOnly(path string) (importLocationOption, int) {
	clean := filepath.Clean(strings.TrimSpace(path))
	files, badFiles, firstErr, repos := collectEnvFilesReadOnly(clean, importMaxDepth)
	total := len(files) + len(badFiles)
	desc := fmt.Sprintf("%d 个 .env 文件", total)
	if total == 1 && ((len(files) == 1 && files[0] == clean) || (len(badFiles) == 1 && badFiles[0] == clean)) {
		desc = "单个 .env 文件"
	}
	checked := len(files) > 0
	return importLocationOption{
		Path:     clean,
		Desc:     desc,
		Checked:  checked,
		Error:    firstErr,
		Files:    total,
		BadFiles: badFiles,
	}, repos
}

// readEnvKeySummaries 只读解析单个 .env 文件并立刻清零全部明文值，只保留键名、行号和形状摘要。
func readEnvKeySummaries(path string) ([]scannedEnvKey, error) {
	entries, err := readDotenvNoFollow(path, dotenv.PolicyOverwrite)
	if err != nil {
		return nil, err
	}
	defer clearDotenvEntries(entries)

	proj := filepath.Base(filepath.Dir(path))
	if proj == "." || proj == string(filepath.Separator) {
		proj = "本机"
	}
	rel := filepath.Join(proj, filepath.Base(path))
	out := make([]scannedEnvKey, 0, len(entries))
	for _, ent := range entries {
		out = append(out, scannedEnvKey{
			Key:        ent.Key,
			File:       path,
			Project:    proj,
			RelPath:    rel,
			Line:       ent.Line,
			Empty:      len(ent.Value) == 0,
			Multiline:  bytes.IndexByte(ent.Value, '\n') >= 0,
			ValueBytes: len(ent.Value),
		})
	}
	return out, nil
}

func clearDotenvEntries(entries []dotenv.Entry) {
	for i := range entries {
		cli.ClearBytes(entries[i].Value)
	}
}

var exactConfigReasons = map[string]string{
	"PORT": "端口号", "APP_PORT": "服务端口", "HOST": "监听地址", "HOSTNAME": "主机名",
	"NODE_ENV": "运行环境开关", "ENV": "运行环境开关", "APP_ENV": "运行环境开关", "GO_ENV": "运行环境开关",
	"DEBUG": "调试开关", "LOG_LEVEL": "日志详细程度", "TZ": "时区设置", "LANG": "语言设置",
	"REGION": "区域标识", "AWS_REGION": "云区域标识", "AWS_DEFAULT_REGION": "云区域标识",
	"ENVIRONMENT": "运行环境开关", "STAGE": "部署阶段标识",
}

func configReasonForKey(key string) string {
	upper := strings.ToUpper(key)
	if why, ok := exactConfigReasons[upper]; ok {
		return why
	}
	if strings.HasPrefix(upper, "PUBLIC_") || strings.HasPrefix(upper, "NEXT_PUBLIC_") || strings.HasPrefix(upper, "VITE_") {
		return "前端公开配置，不是密钥"
	}
	if isDatabaseConnKey(upper) {
		return ""
	}
	for _, suf := range []string{"_PORT", "_HOST", "_HOSTNAME"} {
		if strings.HasSuffix(upper, suf) {
			return "地址或端口配置，不是密钥"
		}
	}
	for _, suf := range []string{"_URL", "_ENDPOINT", "_ORIGIN", "_DOMAIN"} {
		if strings.HasSuffix(upper, suf) && !strings.Contains(upper, "SECRET") && !strings.Contains(upper, "TOKEN") {
			return "服务地址，不是密钥"
		}
	}
	for _, suf := range []string{"_ENV", "_MODE", "_LEVEL", "_DEBUG", "_ENABLED", "_TIMEOUT", "_DIR", "_PATH", "_REGION", "_LOCALE"} {
		if strings.HasSuffix(upper, suf) && !strings.Contains(upper, "KEY") && !strings.Contains(upper, "SECRET") && !strings.Contains(upper, "TOKEN") {
			return "普通运行配置，留在 .env 即可"
		}
	}
	return ""
}

func isDatabaseConnKey(upper string) bool {
	for _, kw := range []string{"DATABASE_URL", "DB_URL", "POSTGRES_URL", "PG_URL", "MYSQL_URL", "REDIS_URL", "MONGO_URL", "MONGODB_URL", "DSN"} {
		if upper == kw || strings.HasSuffix(upper, "_"+kw) {
			return true
		}
	}
	return false
}

var ambiguousKeyHints = map[string]struct {
	guess   string
	cat     string
	options []string
}{
	"TOKEN":         {"名字比较泛，像是某个服务的访问令牌。", "token", []string{"token", "api", "none"}},
	"SECRET":        {"名字比较泛，像是签名或接口密钥。", "token", []string{"token", "api", "none"}},
	"SECRET_KEY":    {"像是应用签名或会话密钥。", "token", []string{"token", "api", "none"}},
	"KEY":           {"只有 KEY 一个词，看不出属于哪个服务。", "", []string{"api", "token", "none"}},
	"API_KEY":       {"像是接口密钥，但没写明服务名。", "api", []string{"api", "token", "none"}},
	"PASS":          {"像是登录或工具密码。", "login", []string{"login", "db", "none"}},
	"PASSWORD":      {"像是账号或服务密码。", "login", []string{"login", "db", "none"}},
	"PWD":           {"像是密码或路径变量，请确认是否收录。", "login", []string{"login", "none"}},
	"DB_PASS":       {"像是数据库密码。", "db", []string{"db", "login", "none"}},
	"APP_SECRET":    {"像是应用或平台的接口密钥。", "api", []string{"api", "token", "none"}},
	"CLIENT_SECRET": {"像是 OAuth 或平台的客户端密钥。", "token", []string{"token", "api", "none"}},
	"AUTH":          {"像是认证凭据，但不确定具体类型。", "token", []string{"token", "login", "none"}},
}

func classifyScannedKey(k *scannedEnvKey) {
	if why := configReasonForKey(k.Key); why != "" {
		k.ConfigWhy = why
		return
	}
	upper := strings.ToUpper(k.Key)
	if hint, ok := ambiguousKeyHints[upper]; ok {
		k.Unsure = true
		k.Guess = hint.guess
		k.GuessCat = hint.cat
		k.Options = append([]string(nil), hint.options...)
		return
	}
	group := dotenv.SuggestGroup(k.Key)
	if group == dotenv.GroupKey && !hasExplicitKeyWord(upper) {
		k.Unsure = true
		k.Guess = "名字里没有常见凭据关键词，请确认属于哪类。"
		k.GuessCat = ""
		k.Options = []string{"api", "token", "login", "none"}
		return
	}
	k.Category = string(group)
	k.Purpose = inferKeyPurpose(k.Key, k.Category)
}

func hasExplicitKeyWord(upper string) bool {
	for _, w := range strings.Split(upper, "_") {
		switch w {
		case "KEY", "PRIVATE", "PEM", "SSH", "RSA", "CERT", "SECRET", "SIGNING", "SALT":
			return true
		}
	}
	return false
}

func inferKeyPurpose(key, cat string) string {
	words := strings.Split(strings.ToUpper(key), "_")
	prefix := ""
	if len(words) > 0 && len(words[0]) >= 2 && words[0] != "MY" && words[0] != "APP" {
		prefix = words[0]
	}
	switch cat {
	case string(dotenv.GroupAPI):
		if prefix != "" {
			return prefix + " 接口密钥"
		}
		return "服务接口密钥"
	case string(dotenv.GroupToken):
		if prefix != "" {
			return prefix + " 访问令牌或签名密钥"
		}
		return "访问令牌或推送密钥"
	case string(dotenv.GroupDB):
		if prefix != "" {
			return prefix + " 数据库或云存储连接凭据"
		}
		return "数据库与云连接凭据"
	case string(dotenv.GroupKey):
		if prefix != "" {
			return prefix + " 密钥或证书"
		}
		return "公私钥或证书凭据"
	case string(dotenv.GroupLogin):
		if prefix != "" {
			return prefix + " 登录密码"
		}
		return "账号登录密码"
	case string(dotenv.GroupTOTP):
		if prefix != "" {
			return prefix + " 两步验证种子或恢复码"
		}
		return "两步验证凭据"
	default:
		return "从 .env 导入的凭据"
	}
}
