package vaultwrite

import (
	"strings"
	"unicode"
)

const leadingPurposePunctuation = "。！？!?，,；;：:、"

// PurposeFirstSentence matches Android ItemMeta.firstSentence exactly: CJK punctuation and
// newline always end a sentence, while ASCII .!? only do so at the end or before an ASCII space.
func PurposeFirstSentence(text string) string {
	t := trimKotlinWhitespace(text)
	t = strings.TrimLeftFunc(t, func(r rune) bool {
		return strings.ContainsRune(leadingPurposePunctuation, r) || isKotlinWhitespace(r)
	})
	if t == "" {
		return ""
	}
	runes := []rune(t)
	end := len(runes)
	for i, r := range runes {
		if r == '。' || r == '！' || r == '？' || r == '\n' ||
			((r == '.' || r == '!' || r == '?') && (i == len(runes)-1 || runes[i+1] == ' ')) {
			end = i
			break
		}
	}
	out := trimKotlinWhitespace(string(runes[:end]))
	if out == "" {
		return t
	}
	return out
}

// TrimPurpose applies the same trim semantics as Android/Kotlin before deciding whether
// a purpose write is empty and before storing the full text.
func TrimPurpose(s string) string {
	return trimKotlinWhitespace(s)
}

func trimKotlinWhitespace(s string) string {
	return strings.TrimFunc(s, isKotlinWhitespace)
}

// Kotlin/JVM isWhitespace is Character.isWhitespace or isSpaceChar. Unlike Go's
// unicode.IsSpace it excludes U+0085 but includes the ASCII file/group/record/unit separators.
func isKotlinWhitespace(r rune) bool {
	return (unicode.IsSpace(r) && r != '\u0085') || (r >= '\u001c' && r <= '\u001f')
}
