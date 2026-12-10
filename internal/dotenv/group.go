package dotenv

import "strings"

// Group is a suggested category for an imported key, derived from the key name only.
type Group string

const (
	GroupAI        Group = "ai"
	GroupCloud     Group = "cloud"
	GroupDatabase  Group = "database"
	GroupMessaging Group = "messaging"
	GroupAuth      Group = "auth"
	GroupOther     Group = "other"
)

// Groups lists every group in the order rules are tried; GroupOther is the fallback.
var Groups = []Group{GroupAI, GroupCloud, GroupDatabase, GroupMessaging, GroupAuth, GroupOther}

var groupTokens = map[Group][]string{
	GroupAI:        {"AI", "LLM", "OPENAI", "ANTHROPIC", "CLAUDE", "GEMINI", "MISTRAL", "DEEPSEEK", "GROQ", "COHERE", "HF", "HUGGINGFACE", "REPLICATE", "OPENROUTER", "MOONSHOT", "DASHSCOPE", "QWEN", "ZHIPU"},
	GroupCloud:     {"AWS", "GCP", "GCLOUD", "AZURE", "CLOUDFLARE", "CF", "R2", "S3", "VERCEL", "NETLIFY", "HEROKU", "DIGITALOCEAN", "ALIYUN", "OSS", "COS", "TENCENTCLOUD", "FLY", "GITHUB", "GH", "GITLAB", "DOCKER", "NPM"},
	GroupDatabase:  {"DB", "DATABASE", "DSN", "SQL", "POSTGRES", "POSTGRESQL", "PG", "MYSQL", "REDIS", "MONGO", "MONGODB", "SUPABASE", "NEON", "TURSO", "SQLITE", "CLICKHOUSE"},
	GroupMessaging: {"SMTP", "MAIL", "EMAIL", "SENDGRID", "MAILGUN", "RESEND", "SLACK", "DISCORD", "TELEGRAM", "TG", "WEBHOOK", "TWILIO", "FCM", "APNS", "PUSH", "LARK", "FEISHU", "WECHAT", "WECOM", "DINGTALK", "BOT"},
	GroupAuth:      {"AUTH", "OAUTH", "JWT", "SESSION", "COOKIE", "PASSWORD", "PASS", "PASSWD", "SIGNING", "NEXTAUTH", "CLERK", "AUTH0", "CLIENT", "SSO", "OIDC", "TOTP"},
}

// SuggestGroup matches the key's underscore-separated words against a fixed table.
// The first group in Groups with a matching word wins.
func SuggestGroup(key string) Group {
	words := strings.Split(strings.ToUpper(key), "_")
	for _, group := range Groups {
		for _, token := range groupTokens[group] {
			for _, word := range words {
				if word == token {
					return group
				}
			}
		}
	}
	return GroupOther
}
