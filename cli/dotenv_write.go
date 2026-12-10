package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

const utf8BOM = "\xef\xbb\xbf"

var hardenDotEnvFileFn = hardenPrivateFile

// WriteEnvKey atomically updates a single KEY in a .env file while preserving all other lines,
// comments, multi-line quoted values, line endings, and optional UTF-8 BOM.
// Symlinks/reparse points are rejected; concurrent writers are serialized via an exclusive lock file.
func WriteEnvKey(path, key string, value []byte) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("写入路径不能为空")
	}
	if err := protocol.ValidateEnvName(key); err != nil {
		return errors.New("环境变量名无效（仅允许 ASCII 字母/数字/下划线，且不能以数字开头）")
	}
	if bytes.IndexByte(value, 0) >= 0 {
		return errors.New("凭据值包含 NUL 字节，无法写入 .env 文件")
	}
	if err := rejectSymlinkOrReparsePoint(path); err != nil {
		return err
	}
	unlock, err := lockDotEnvPath(path)
	if err != nil {
		return err
	}
	defer unlock()

	if err := rejectSymlinkOrReparsePoint(path); err != nil {
		return err
	}
	formatted := formatDotEnvValue(value)

	targetPerm := os.FileMode(0o600)
	if runtime.GOOS != "windows" {
		if info, statErr := os.Lstat(path); statErr == nil {
			if narrowed := info.Mode().Perm() & 0o600; narrowed != 0 {
				targetPerm = narrowed
			}
		}
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("无法读取现有 .env 文件")
	}
	defer ClearBytes(existing)

	updated := []byte(upsertDotEnvKey(string(existing), key, formatted))
	defer ClearBytes(updated)

	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".easy-unlocker-env-*")
	if err != nil {
		return errors.New("无法创建临时文件")
	}
	temporary := file.Name()
	removeTemporary := true
	defer func() {
		_ = file.Close()
		if removeTemporary {
			_ = os.Remove(temporary)
		}
	}()
	if err := file.Chmod(0o600); err != nil {
		return errors.New("无法保护目标文件")
	}
	if err := hardenDotEnvFileFn(temporary); err != nil {
		return errors.New("无法保护目标文件")
	}
	if _, err := file.Write(updated); err != nil {
		return errors.New("无法写入目标文件")
	}
	if err := file.Sync(); err != nil {
		return errors.New("无法持久化目标文件")
	}
	if runtime.GOOS != "windows" && targetPerm != 0o600 {
		if err := file.Chmod(targetPerm); err != nil {
			return errors.New("无法保留目标文件权限")
		}
	}
	if err := file.Close(); err != nil {
		return errors.New("无法关闭目标文件")
	}
	if err := rejectSymlinkOrReparsePoint(path); err != nil {
		return err
	}
	if err := atomicReplaceFile(temporary, path); err != nil {
		return errors.New("无法替换目标文件")
	}
	removeTemporary = false
	return nil
}

func formatDotEnvValue(value []byte) string {
	s := string(value)
	if s == "" {
		return ""
	}
	needsQuote := false
	hasSingleQuote := false
	hasNewline := false
	for _, r := range s {
		if r == '\n' || r == '\r' {
			needsQuote = true
			hasNewline = true
			continue
		}
		if r == '\'' {
			needsQuote = true
			hasSingleQuote = true
			continue
		}
		if isDotEnvSpecialRune(r) {
			needsQuote = true
		}
	}
	if !needsQuote {
		return s
	}
	if !hasNewline && !hasSingleQuote {
		return "'" + s + "'"
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '$':
			b.WriteString(`\$`)
		case '`':
			b.WriteString("\\`")
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func isDotEnvSpecialRune(r rune) bool {
	switch r {
	case '"', '#', '\\', '`', '$', ';', '&', '|', '(', ')', '<', '>', '*', '?', '!', '~', '{', '}', '[', ']':
		return true
	}
	return unicode.IsSpace(r) || unicode.IsControl(r)
}

func upsertDotEnvKey(existing, key, formattedValue string) string {
	hasBOM := strings.HasPrefix(existing, utf8BOM)
	body := strings.TrimPrefix(existing, utf8BOM)
	if body == "" {
		res := key + "=" + formattedValue + "\n"
		if hasBOM {
			return utf8BOM + res
		}
		return res
	}

	lineEnding := "\n"
	if strings.Contains(body, "\r\n") {
		lineEnding = "\r\n"
	}
	trimmed := strings.TrimSuffix(body, "\n")
	trimmed = strings.TrimSuffix(trimmed, "\r")
	rawLines := strings.Split(trimmed, "\n")

	out := make([]string, 0, len(rawLines)+1)
	replaced := false
	var inQuote byte
	skippingTarget := false

	for _, raw := range rawLines {
		line := strings.TrimSuffix(raw, "\r")
		if inQuote != 0 {
			if !skippingTarget {
				out = append(out, line)
			}
			inQuote = continueQuoteState(line, inQuote)
			if inQuote == 0 {
				skippingTarget = false
			}
			continue
		}

		prefix, lhs, valPart, isAssign := parseDotEnvAssignment(line)
		if !isAssign {
			out = append(out, line)
			continue
		}
		unclosed := openQuoteState(valPart)
		if lhs == key {
			if !replaced {
				out = append(out, prefix+key+"="+formattedValue)
				replaced = true
			}
			if unclosed != 0 {
				inQuote = unclosed
				skippingTarget = true
			}
			continue
		}
		out = append(out, line)
		if unclosed != 0 {
			inQuote = unclosed
			skippingTarget = false
		}
	}
	if !replaced {
		out = append(out, key+"="+formattedValue)
	}
	result := strings.Join(out, lineEnding) + lineEnding
	if hasBOM {
		return utf8BOM + result
	}
	return result
}

// parseDotEnvAssignment parses a top-level .env assignment line (with optional leading whitespace
// and optional "export " prefix), returning prefix, key name, raw value slice, and ok.
func parseDotEnvAssignment(line string) (prefix, lhs, valPart string, ok bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= len(line) || line[i] == '#' {
		return "", "", "", false
	}
	rest := line[i:]
	prefixEnd := i
	if strings.HasPrefix(rest, "export") && len(rest) > 6 && (rest[6] == ' ' || rest[6] == '\t') {
		j := 6
		for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
			j++
		}
		prefixEnd = i + j
		rest = rest[j:]
	}
	eq := strings.IndexByte(rest, '=')
	if eq <= 0 {
		return "", "", "", false
	}
	lhs = strings.TrimRight(rest[:eq], " \t")
	if lhs == "" {
		return "", "", "", false
	}
	return line[:prefixEnd], lhs, rest[eq+1:], true
}

func openQuoteState(valPart string) byte {
	s := strings.TrimLeft(valPart, " \t")
	if len(s) == 0 || (s[0] != '\'' && s[0] != '"') {
		return 0
	}
	return continueQuoteState(s[1:], s[0])
}

func continueQuoteState(s string, quote byte) byte {
	if quote == '\'' {
		if strings.IndexByte(s, '\'') >= 0 {
			return 0
		}
		return '\''
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			return 0
		}
	}
	return '"'
}
