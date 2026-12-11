package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const ManifestFilename = ".easyget"

// FindManifest searches startDir and its ancestors for the first .easyget manifest file.
func FindManifest(startDir string) (string, error) {
	dir := strings.TrimSpace(startDir)
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return "", errors.New("无法获取当前目录")
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		candidate := filepath.Join(abs, ManifestFilename)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", os.ErrNotExist
		}
		abs = parent
	}
}

// ParseManifest reads and parses a .easyget manifest file with line-numbered errors.
func ParseManifest(path string) ([]protocol.BundleItem, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseManifestBytes(raw, path)
}

// ParseManifestBytes parses .easyget manifest content:
//
//	VAR [= item] [field=password|note]
func ParseManifestBytes(content []byte, source string) ([]protocol.BundleItem, error) {
	if source == "" {
		source = ManifestFilename
	}
	text := strings.TrimPrefix(string(content), "\xef\xbb\xbf")
	lines := strings.Split(text, "\n")
	var items []protocol.BundleItem
	seen := make(map[string]int)

	for idx, raw := range lines {
		lineNo := idx + 1
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		line = stripManifestInlineComment(line)
		if line == "" {
			continue
		}
		entry, err := parseManifestLine(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", source, lineNo, err)
		}
		if prevLine, dup := seen[entry.Env]; dup {
			return nil, fmt.Errorf("%s:%d: 重复的变量名 %q（已在第 %d 行定义）", source, lineNo, entry.Env, prevLine)
		}
		seen[entry.Env] = lineNo
		items = append(items, entry)
		if len(items) > protocol.MaxBundleItems {
			return nil, fmt.Errorf("%s:%d: 最多支持 %d 个条目", source, lineNo, protocol.MaxBundleItems)
		}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("%s: 清单为空", source)
	}
	return items, nil
}

func stripManifestInlineComment(line string) string {
	for i := 0; i < len(line); i++ {
		if line[i] == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return strings.TrimSpace(line[:i])
		}
	}
	return line
}

func parseManifestLine(line string) (protocol.BundleItem, error) {
	// Extract optional trailing field=/mount= tokens in either order.
	field := ""
	mount := ""
optionsLoop:
	for {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			break
		}
		last := fields[len(fields)-1]
		var kind, raw string
		switch {
		case strings.HasPrefix(last, "field="):
			kind, raw = "field", strings.TrimPrefix(last, "field=")
		case strings.HasPrefix(last, "mount="):
			kind, raw = "mount", strings.TrimPrefix(last, "mount=")
		default:
			break optionsLoop
		}
		lastIdx := strings.LastIndex(line, last)
		line = strings.TrimSpace(line[:lastIdx])
		switch kind {
		case "field":
			if field != "" {
				return protocol.BundleItem{}, errors.New("重复的 field= 选项")
			}
			switch strings.ToLower(strings.TrimSpace(raw)) {
			case protocol.FieldPassword:
				field = protocol.FieldPassword
			case protocol.FieldNote:
				field = protocol.FieldNote
			default:
				return protocol.BundleItem{}, fmt.Errorf("无效的 field=%q（只能是 password 或 note）", raw)
			}
		case "mount":
			if mount != "" {
				return protocol.BundleItem{}, errors.New("重复的 mount= 选项")
			}
			if err := ValidateMountFilename(raw); err != nil {
				return protocol.BundleItem{}, fmt.Errorf("无效的 mount=%q（必须是安全文件名）", raw)
			}
			mount = raw
		}
	}

	var envName, itemName string
	if eqIdx := strings.IndexByte(line, '='); eqIdx >= 0 {
		envName = strings.TrimSpace(line[:eqIdx])
		itemName = strings.TrimSpace(line[eqIdx+1:])
	} else {
		parts := strings.Fields(line)
		if len(parts) != 1 {
			return protocol.BundleItem{}, errors.New("语法错误：应为 VAR [= item] [field=password|note] [mount=<filename>]")
		}
		envName = parts[0]
		itemName = envName
	}
	if err := protocol.ValidateEnvName(envName); err != nil {
		return protocol.BundleItem{}, err
	}
	if itemName == "" {
		return protocol.BundleItem{}, errors.New("条目名不能为空")
	}
	if len(itemName) > 256 {
		return protocol.BundleItem{}, errors.New("条目名过长（最多 256 字节）")
	}
	if protocol.IsReservedItemName(itemName) {
		return protocol.BundleItem{}, fmt.Errorf("条目名 %q 为保留名", itemName)
	}
	return protocol.BundleItem{Env: envName, Item: itemName, Field: field, Mount: mount}, nil
}

// SelectManifestItems filters manifest entries by --only comma-separated env or item names.
func SelectManifestItems(all []protocol.BundleItem, onlyCSV string) ([]protocol.BundleItem, error) {
	wanted := splitCSV(onlyCSV)
	if len(wanted) == 0 {
		return nil, errors.New("--only 不能为空")
	}
	var selected []protocol.BundleItem
	seenEnv := make(map[string]bool)
	for _, token := range wanted {
		matched := false
		for _, entry := range all {
			if entry.Env == token || entry.Item == token {
				matched = true
				if !seenEnv[entry.Env] {
					seenEnv[entry.Env] = true
					selected = append(selected, entry)
				}
			}
		}
		if !matched {
			return nil, fmt.Errorf("--only 中的 %q 不在 .easyget 清单中", token)
		}
	}
	if len(selected) > protocol.MaxBundleItems {
		return nil, fmt.Errorf("最多支持 %d 个条目", protocol.MaxBundleItems)
	}
	return selected, nil
}

// ParseInlineItems parses --items NAME[=item],... without reading any .easyget manifest.
func ParseInlineItems(itemsCSV string) ([]protocol.BundleItem, error) {
	tokens := splitCSV(itemsCSV)
	if len(tokens) == 0 {
		return nil, errors.New("--items 不能为空")
	}
	if len(tokens) > protocol.MaxBundleItems {
		return nil, fmt.Errorf("最多支持 %d 个条目", protocol.MaxBundleItems)
	}
	seen := make(map[string]bool, len(tokens))
	items := make([]protocol.BundleItem, 0, len(tokens))
	for _, tok := range tokens {
		entry, err := parseManifestLine(tok)
		if err != nil {
			return nil, fmt.Errorf("--items %q: %w", tok, err)
		}
		if seen[entry.Env] {
			return nil, fmt.Errorf("--items 重复的变量名 %q", entry.Env)
		}
		seen[entry.Env] = true
		items = append(items, entry)
	}
	return items, nil
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
