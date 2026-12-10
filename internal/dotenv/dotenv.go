// Package dotenv parses .env files strictly and read-only.
//
// Errors name a line number and, at most, a key that already passed
// validation. They never contain value bytes or unvalidated file content.
package dotenv

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/cyancity/easy-unlocker/internal/protocol"
)

// MaxFileBytes bounds how much of a .env file is read into memory.
const MaxFileBytes = 1 << 20

// Entry is one KEY=VALUE pair. Value holds plaintext; callers clear it when done.
type Entry struct {
	Key   string
	Value []byte
	Line  int
}

// Policy decides what happens when a key is already taken.
type Policy string

const (
	PolicySkip      Policy = "skip"
	PolicyOverwrite Policy = "overwrite"
	PolicyFail      Policy = "fail"
)

// ParsePolicy accepts exactly skip, overwrite or fail.
func ParsePolicy(raw string) (Policy, error) {
	switch Policy(raw) {
	case PolicySkip, PolicyOverwrite, PolicyFail:
		return Policy(raw), nil
	}
	return "", errors.New("冲突策略只能是 skip、overwrite 或 fail")
}

// LineError reports a problem on a 1-based line without echoing file content.
type LineError struct {
	Line   int
	Reason string
}

func (e *LineError) Error() string { return fmt.Sprintf("第 %d 行：%s", e.Line, e.Reason) }

// ErrTooLarge is returned when the file exceeds MaxFileBytes.
var ErrTooLarge = fmt.Errorf(".env 文件超过 %d 字节上限", MaxFileBytes)

// ReadFile opens path read-only, refuses non-regular or oversized files and parses it.
// The file is never written, truncated or removed.
func ReadFile(path string, onDuplicate Policy) ([]Entry, error) {
	file, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, errors.New("无法只读打开 .env 文件")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New(".env 路径不是普通文件")
	}
	if info.Size() > MaxFileBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxFileBytes+1))
	defer clear(data)
	if err != nil {
		return nil, errors.New("读取 .env 文件失败")
	}
	if len(data) > MaxFileBytes {
		return nil, ErrTooLarge
	}
	return Parse(data, onDuplicate)
}

// Parse reads KEY=VALUE, export KEY=VALUE, single and double quotes (both may span
// lines), \n \r \t \" \\ \$ escapes inside double quotes, full-line and trailing
// comments, a leading UTF-8 BOM, and CRLF or LF line endings. Values are literal:
// no ${VAR} interpolation.
func Parse(data []byte, onDuplicate Policy) ([]Entry, error) {
	if len(data) > MaxFileBytes {
		return nil, ErrTooLarge
	}
	if !utf8.Valid(data) {
		return nil, errors.New(".env 文件不是合法的 UTF-8")
	}
	p := parser{src: bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), line: 1}
	var entries []Entry
	firstLine := map[string]int{}
	index := map[string]int{}
	for {
		entry, ok, err := p.next()
		if err != nil {
			clearEntries(entries)
			return nil, err
		}
		if !ok {
			return entries, nil
		}
		at, seen := index[entry.Key]
		if !seen {
			index[entry.Key] = len(entries)
			firstLine[entry.Key] = entry.Line
			entries = append(entries, entry)
			continue
		}
		switch onDuplicate {
		case PolicyOverwrite:
			clear(entries[at].Value)
			entries[at].Value, entries[at].Line = entry.Value, entry.Line
		case PolicySkip:
			clear(entry.Value)
		default:
			clear(entry.Value)
			clearEntries(entries)
			return nil, &LineError{Line: entry.Line, Reason: fmt.Sprintf("键 %s 重复（首次出现在第 %d 行）", entry.Key, firstLine[entry.Key])}
		}
	}
}

func clearEntries(entries []Entry) {
	for i := range entries {
		clear(entries[i].Value)
	}
}

type parser struct {
	src  []byte
	pos  int
	line int
}

func (p *parser) eof() bool { return p.pos >= len(p.src) }

func (p *parser) peek() byte { return p.src[p.pos] }

func (p *parser) skipBlanks() {
	for !p.eof() && (p.peek() == ' ' || p.peek() == '\t') {
		p.pos++
	}
}

// endOfLine consumes an optional \r and the \n that ends the current line.
func (p *parser) endOfLine() bool {
	if !p.eof() && p.peek() == '\r' {
		if p.pos+1 < len(p.src) && p.src[p.pos+1] == '\n' {
			p.pos++
		} else {
			return false
		}
	}
	if p.eof() {
		return true
	}
	if p.peek() != '\n' {
		return false
	}
	p.pos++
	p.line++
	return true
}

func (p *parser) skipComment() {
	for !p.eof() && p.peek() != '\n' && p.peek() != '\r' {
		p.pos++
	}
}

func (p *parser) next() (Entry, bool, error) {
	for {
		p.skipBlanks()
		if p.eof() {
			return Entry{}, false, nil
		}
		if p.peek() == '#' {
			p.skipComment()
		}
		if !p.eof() && (p.peek() == '\n' || p.peek() == '\r') {
			if !p.endOfLine() {
				return Entry{}, false, &LineError{Line: p.line, Reason: "含有单独的回车控制符"}
			}
			continue
		}
		if p.eof() {
			return Entry{}, false, nil
		}
		return p.assignment()
	}
}

func (p *parser) assignment() (Entry, bool, error) {
	line := p.line
	key, err := p.key()
	if err != nil {
		return Entry{}, false, err
	}
	p.skipBlanks()
	if p.eof() || p.peek() != '=' {
		return Entry{}, false, &LineError{Line: line, Reason: "缺少 =，不是 KEY=VALUE 格式"}
	}
	p.pos++
	p.skipBlanks()
	var value []byte
	if !p.eof() && (p.peek() == '"' || p.peek() == '\'') {
		value, err = p.quoted(line)
	} else {
		value, err = p.unquoted(line)
	}
	if err != nil {
		return Entry{}, false, err
	}
	if !p.endOfLine() {
		clear(value)
		return Entry{}, false, &LineError{Line: p.line, Reason: "含有单独的回车控制符"}
	}
	return Entry{Key: key, Value: value, Line: line}, true, nil
}

func (p *parser) key() (string, error) {
	start := p.pos
	for !p.eof() && isKeyByte(p.peek()) {
		p.pos++
	}
	word := string(p.src[start:p.pos])
	if word == "export" && !p.eof() && (p.peek() == ' ' || p.peek() == '\t') {
		p.skipBlanks()
		start = p.pos
		for !p.eof() && isKeyByte(p.peek()) {
			p.pos++
		}
		word = string(p.src[start:p.pos])
	}
	if word == "" || protocol.ValidateEnvName(word) != nil {
		return "", &LineError{Line: p.line, Reason: "键名不合法（只允许 ASCII 字母、数字、下划线，且不能以数字开头）"}
	}
	return word, nil
}

func isKeyByte(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
}

func isForbiddenControl(c byte) bool {
	return (c < 0x20 && c != '\t' && c != '\n' && c != '\r') || c == 0x7f
}

func (p *parser) unquoted(line int) ([]byte, error) {
	start := p.pos
	end := p.pos
	for !p.eof() && p.peek() != '\n' && p.peek() != '\r' {
		c := p.peek()
		if isForbiddenControl(c) {
			return nil, &LineError{Line: line, Reason: "值里含有控制字符"}
		}
		if c == '#' && p.pos > 0 && (p.src[p.pos-1] == ' ' || p.src[p.pos-1] == '\t') {
			p.skipComment()
			break
		}
		p.pos++
		if c != ' ' && c != '\t' {
			end = p.pos
		}
	}
	return bytes.Clone(p.src[start:end]), nil
}

var escapes = map[byte]byte{'n': '\n', 'r': '\r', 't': '\t', '"': '"', '\\': '\\', '$': '$'}

func (p *parser) quoted(line int) ([]byte, error) {
	quote := p.peek()
	p.pos++
	var out []byte
	for {
		if p.eof() {
			clear(out)
			return nil, &LineError{Line: line, Reason: "引号没有闭合"}
		}
		c := p.peek()
		p.pos++
		switch {
		case c == quote:
			p.skipBlanks()
			if !p.eof() && p.peek() == '#' {
				p.skipComment()
			}
			if !p.eof() && p.peek() != '\n' && p.peek() != '\r' {
				clear(out)
				return nil, &LineError{Line: line, Reason: "闭合引号后还有多余内容"}
			}
			return out, nil
		case isForbiddenControl(c):
			clear(out)
			return nil, &LineError{Line: p.line, Reason: "值里含有控制字符"}
		case c == '\n':
			p.line++
			out = append(out, c)
		case c == '\r' && !p.eof() && p.peek() == '\n':
		case c == '\r':
			clear(out)
			return nil, &LineError{Line: p.line, Reason: "含有单独的回车控制符"}
		case c == '\\' && quote == '"' && !p.eof():
			if mapped, ok := escapes[p.peek()]; ok {
				out = append(out, mapped)
				p.pos++
			} else {
				out = append(out, c)
			}
		default:
			out = append(out, c)
		}
	}
}
