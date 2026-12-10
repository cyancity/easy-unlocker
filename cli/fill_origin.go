package cli

import (
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// ValidateFillOrigin canonicalizes and enforces an exact browser origin (scheme://host[:port]):
// strips default ports, converts valid IDN labels to punycode, compresses IPv6 literals,
// rejects wildcards/paths/userinfo, rejects leading-zero or out-of-range ports, rejects
// bidi/invisible control characters and homograph-prone non-Latin scripts, and restricts
// plain http to loopback addresses.
func ValidateFillOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("--origin 是必需的（精确到 scheme://host[:port]）")
	}
	if strings.Contains(trimmed, "*") {
		return "", errors.New("--origin 禁止使用通配符")
	}
	if err := rejectUnsafeOriginRunes(trimmed); err != nil {
		return "", err
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", errors.New("--origin 必须是合法的 scheme://host[:port]")
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" ||
		strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "#") {
		return "", errors.New("--origin 只能包含 scheme://host[:port]，不能包含路径、查询参数或用户信息")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", errors.New("--origin 仅支持 https://（本机 loopback 允许 http://）")
	}

	rawHost, rawPort, err := splitOriginHostPort(parsed.Host)
	if err != nil {
		return "", err
	}
	port, err := canonicalizeOriginPort(scheme, rawPort)
	if err != nil {
		return "", err
	}
	canonicalHost, isLoopback, err := canonicalizeOriginHost(rawHost, strings.HasPrefix(parsed.Host, "["))
	if err != nil {
		return "", err
	}
	if scheme == "http" && !isLoopback {
		return "", errors.New("非 loopback 地址禁止使用 http://，请改用 https://")
	}
	out := scheme + "://" + canonicalHost
	if port != "" {
		out += ":" + port
	}
	return out, nil
}

func rejectUnsafeOriginRunes(s string) error {
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) ||
			unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r) {
			return errors.New("--origin 包含不允许的控制或隐藏字符")
		}
		if isBidiOrConfusableRune(r) {
			return errors.New("--origin 包含不允许的双向控制或混淆字符")
		}
	}
	return nil
}

func isBidiOrConfusableRune(r rune) bool {
	switch {
	case r == 0x061C, r == 0x200E, r == 0x200F,
		r >= 0x202A && r <= 0x202E,
		r >= 0x2066 && r <= 0x2069,
		r >= 0x200B && r <= 0x200D,
		r == 0xFEFF,
		r >= 0xFF00 && r <= 0xFFEF:
		return true
	case unicode.Is(unicode.Cyrillic, r),
		unicode.Is(unicode.Greek, r),
		unicode.Is(unicode.Cherokee, r),
		unicode.Is(unicode.Armenian, r):
		return true
	}
	return false
}

func splitOriginHostPort(hostport string) (string, string, error) {
	if strings.HasPrefix(hostport, "[") {
		end := strings.IndexByte(hostport, ']')
		if end < 0 {
			return "", "", errors.New("--origin IPv6 地址缺少右括号")
		}
		host := hostport[1:end]
		rest := hostport[end+1:]
		if rest == "" {
			return host, "", nil
		}
		if !strings.HasPrefix(rest, ":") {
			return "", "", errors.New("--origin 主机端口格式无效")
		}
		return host, rest[1:], nil
	}
	colon := strings.IndexByte(hostport, ':')
	if colon < 0 {
		return hostport, "", nil
	}
	if strings.IndexByte(hostport[colon+1:], ':') >= 0 {
		return "", "", errors.New("--origin IPv6 地址必须用方括号包裹")
	}
	return hostport[:colon], hostport[colon+1:], nil
}

func canonicalizeOriginPort(scheme, rawPort string) (string, error) {
	if rawPort == "" {
		return "", nil
	}
	if len(rawPort) > 1 && rawPort[0] == '0' {
		return "", errors.New("--origin 端口禁止前导零")
	}
	for i := 0; i < len(rawPort); i++ {
		if rawPort[i] < '0' || rawPort[i] > '9' {
			return "", errors.New("--origin 端口必须是纯数字")
		}
	}
	n, err := strconv.Atoi(rawPort)
	if err != nil || n < 1 || n > 65535 {
		return "", errors.New("--origin 端口超出有效范围 (1-65535)")
	}
	if (scheme == "https" && n == 443) || (scheme == "http" && n == 80) {
		return "", nil
	}
	return strconv.Itoa(n), nil
}

func canonicalizeOriginHost(rawHost string, bracketed bool) (string, bool, error) {
	if rawHost == "" {
		return "", false, errors.New("--origin 缺少主机名")
	}
	if strings.Contains(rawHost, "%") {
		return "", false, errors.New("--origin 主机名禁止包含转义或 zone 标识")
	}
	if addr, err := netip.ParseAddr(rawHost); err == nil {
		if addr.Is6() {
			if !bracketed {
				return "", false, errors.New("--origin IPv6 地址必须用方括号包裹")
			}
			return "[" + addr.String() + "]", addr.IsLoopback(), nil
		}
		if bracketed {
			return "", false, errors.New("--origin 非 IPv6 地址不能使用方括号")
		}
		return addr.String(), addr.IsLoopback(), nil
	}
	if bracketed {
		return "", false, errors.New("--origin IPv6 地址无效")
	}
	lower := strings.ToLower(rawHost)
	if strings.HasPrefix(lower, ".") || strings.HasSuffix(lower, ".") {
		return "", false, errors.New("--origin 主机名格式无效")
	}
	labels := strings.Split(lower, ".")
	asciiLabels := make([]string, 0, len(labels))
	for _, label := range labels {
		if label == "" {
			return "", false, errors.New("--origin 主机名包含空标签")
		}
		encoded, err := toASCIILabel(label)
		if err != nil {
			return "", false, err
		}
		if len(encoded) == 0 || len(encoded) > 63 || strings.HasPrefix(encoded, "-") || strings.HasSuffix(encoded, "-") {
			return "", false, errors.New("--origin 主机名标签无效")
		}
		for i := 0; i < len(encoded); i++ {
			c := encoded[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return "", false, errors.New("--origin 主机名包含非法字符")
			}
		}
		asciiLabels = append(asciiLabels, encoded)
	}
	canonical := strings.Join(asciiLabels, ".")
	if len(canonical) > 253 {
		return "", false, errors.New("--origin 主机名过长")
	}
	return canonical, canonical == "localhost", nil
}

func toASCIILabel(label string) (string, error) {
	isASCII := true
	for _, r := range label {
		if r >= 0x80 {
			isASCII = false
			if !unicode.Is(unicode.Latin, r) && !unicode.IsDigit(r) {
				return "", errors.New("--origin 主机名包含不受支持的非 ASCII 字符")
			}
		}
	}
	if isASCII {
		return label, nil
	}
	encoded, err := encodePunycode(label)
	if err != nil {
		return "", err
	}
	return "xn--" + encoded, nil
}

// encodePunycode implements RFC 3492 encoding for an IDNA label.
func encodePunycode(input string) (string, error) {
	const (
		base        = 36
		tMin        = 1
		tMax        = 26
		skew        = 38
		damp        = 700
		initialBias = 72
		initialN    = 128
	)
	adapt := func(delta, numPoints int, firstTime bool) int {
		if firstTime {
			delta /= damp
		} else {
			delta /= 2
		}
		delta += delta / numPoints
		k := 0
		for delta > ((base-tMin)*tMax)/2 {
			delta /= base - tMin
			k += base
		}
		return k + (base-tMin+1)*delta/(delta+skew)
	}
	encodeDigit := func(d int) byte {
		if d < 26 {
			return byte('a' + d)
		}
		return byte('0' + d - 26)
	}

	runes := []rune(input)
	out := make([]byte, 0, len(runes)*2)
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
		}
	}
	b := len(out)
	h := b
	if b > 0 {
		out = append(out, '-')
	}
	n := initialN
	delta := 0
	bias := initialBias
	for h < len(runes) {
		m := int(^uint(0) >> 1)
		for _, r := range runes {
			if int(r) >= n && int(r) < m {
				m = int(r)
			}
		}
		delta += (m - n) * (h + 1)
		n = m
		for _, r := range runes {
			if int(r) < n {
				delta++
			}
			if int(r) == n {
				q := delta
				for k := base; ; k += base {
					t := k - bias
					if t < tMin {
						t = tMin
					} else if t > tMax {
						t = tMax
					}
					if q < t {
						out = append(out, encodeDigit(q))
						break
					}
					out = append(out, encodeDigit(t+(q-t)%(base-t)))
					q = (q - t) / (base - t)
				}
				bias = adapt(delta, h+1, h == b)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return string(out), nil
}
