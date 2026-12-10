package dotenv

import "strings"

// Group is a suggested category for an imported key, derived from the key name only.
// The six values match the item categories of the v2 design (--c-login … --c-key).
type Group string

const (
	GroupLogin Group = "login"
	GroupTOTP  Group = "totp"
	GroupAPI   Group = "api"
	GroupToken Group = "token"
	GroupDB    Group = "db"
	GroupKey   Group = "key"
)

// Groups lists every group in display order.
var Groups = []Group{GroupLogin, GroupTOTP, GroupAPI, GroupToken, GroupDB, GroupKey}

// groupRules is tried in order; the first rule with a matching word wins and
// GroupKey is the fallback for anything unmatched.
var groupRules = []struct {
	group Group
	words []string
}{
	{GroupTOTP, []string{"TOTP", "OTP", "2FA", "MFA", "HOTP"}},
	{GroupLogin, []string{"PASSWORD", "PASS", "PASSWD", "PWD", "USER", "USERNAME", "LOGIN", "ACCOUNT"}},
	{GroupDB, []string{"DB", "DATABASE", "DSN", "SQL", "POSTGRES", "POSTGRESQL", "PG", "MYSQL", "REDIS", "MONGO", "MONGODB", "SUPABASE", "NEON", "TURSO", "SQLITE", "CLICKHOUSE"}},
	{GroupAPI, []string{"API", "APIKEY", "ACCESS"}},
	{GroupToken, []string{"TOKEN", "WEBHOOK", "BOT", "BEARER", "JWT", "SESSION", "COOKIE", "PAT", "OAUTH", "REFRESH"}},
	{GroupKey, []string{"KEY", "PRIVATE", "PEM", "SSH", "RSA", "CERT", "SECRET", "SIGNING", "SALT"}},
}

// SuggestGroup matches the key's underscore-separated words against groupRules.
func SuggestGroup(key string) Group {
	words := strings.Split(strings.ToUpper(key), "_")
	for _, rule := range groupRules {
		for _, token := range rule.words {
			for _, word := range words {
				if word == token {
					return rule.group
				}
			}
		}
	}
	return GroupKey
}
