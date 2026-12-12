package io.github.cyancity.easyunlocker.ui

import io.github.cyancity.easyunlocker.Screen
import io.github.cyancity.easyunlocker.UiState
import io.github.cyancity.easyunlocker.data.Pairing
import io.github.cyancity.easyunlocker.data.PendingRequest
import io.github.cyancity.easyunlocker.data.VaultItem
import org.json.JSONObject

/** 截图用的模拟数据（和设计稿同一批名字），值全是假的。 */
object ShotData {
    private fun q(s: String) = JSONObject.quote(s)

    fun item(
        id: String,
        name: String,
        cat: String,
        title: String = "",
        purpose: String = "",
        varName: String = "",
        expires: String = "",
        aliases: List<String> = emptyList(),
        extra: Map<String, String> = emptyMap(),
        note: String = "",
    ): VaultItem {
        val x = buildMap {
            put("category", q(cat))
            if (title.isNotEmpty()) put("title", q(title))
            if (purpose.isNotEmpty()) put("purpose", q(purpose))
            if (varName.isNotEmpty()) put("var_name", q(varName))
            if (expires.isNotEmpty()) put("expires_at", q(expires))
            putAll(extra)
        }
        return VaultItem(id = id, name = name, aliases = aliases, secret = "sk-test-0000000000f3a9", note = note, extra = x)
    }

    val items: List<VaultItem> = listOf(
        item("e1", "ALIYUN_OSS_KEY", "token", "阿里云 OSS 访问密钥", "旧版图片存储，正在迁走"),
        item("e2", "ANTHROPIC_API_KEY", "api", "Anthropic 接口密钥", "Orca 机器人调用 Claude", "ANTHROPIC_API_KEY"),
        item("e3", "apple-dev", "login", "Apple 开发者", "iOS 版签名和上架"),
        item("e4", "BAIDU_MAP_AK", "api", "百度地图接口密钥", "门店地址转成坐标"),
        item("e5", "cq-jump", "key", "重庆机房跳板机", "登录重庆机房的跳板机"),
        item("e6", "CF_DEPLOY_TOKEN", "token", "Cloudflare 部署令牌", "发布网关和面板 Worker", expires = "2027-01-04"),
        item("e7", "cloudflare", "login", "Cloudflare 控制台", "登录 Cloudflare 控制台"),
        item("e8", "cloudflare-2fa", "totp", "Cloudflare 两步验证", "登录 Cloudflare 控制台"),
        item("e9", "FIGMA_TOKEN", "token", "Figma 令牌", ""),
        item("e10", "github", "login", "GitHub", "代码仓库和 CI"),
        item("e11", "GEMINI_API_KEY", "api", "Gemini 接口密钥", "图片说明生成"),
        item("e12", "id_ed25519", "key", "Ideal 服务器 SSH 私钥", "登录 VPS"),
        item("e13", "JWT_SECRET", "token", "JWT 签名密钥", "面板登录会话"),
        item("e14", "linear", "login", "Linear", "任务看板"),
        item("e15", "PANEL_REDIS_URL", "db", "面板 Redis 缓存", "存会话和排队消息"),
        item("e16", "OPENAI_API_KEY", "api", "OpenAI 接口密钥", "Sellerpen 起草回信、面板助手调 GPT", "OPENAI_API_KEY", aliases = listOf("OPENAI_KEY", "OAI_API_KEY")),
        item("e17", "R2_BUCKET", "db", "R2 存储桶", "放 Easy Unlocker 加密备份"),
        item("e18", "RESEND_API_KEY", "api", "Resend 发信密钥", "Sellerpen 给卖家发验证邮件"),
        item("e19", "SELLERPEN_DB", "db", "Sellerpen 正式数据库", "线上服务读写订单和来信"),
        item("e20", "SLACK_BOT_TOKEN", "token", "Slack 机器人令牌", "机器人在 Slack 里发消息"),
        item("e21", "sh-room", "login", "上海机房", "机房门禁和工单"),
        item("e22", "TELEGRAM_BOT", "token", "Telegram 机器人", "推送提醒"),
        item("e23", "WECHAT_PAY", "api", "微信支付商户密钥", "收款回调验签"),
        item("e24", "X_API", "api", "X 接口密钥", ""),
        item("e25", "1password-export", "login", "1Password 导出", "旧密码库的备份"),
        item("e26", "zhihu", "login", "知乎", "运营账号"),
    )

    fun vaultState(items: List<VaultItem> = ShotData.items, pending: List<PendingRequest> = emptyList()) = UiState(
        screen = Screen.Vault,
        items = items,
        pending = pending,
        pairings = listOf(Pairing("p1", "cf-worker", "https://broker.example.com", "t")),
        activePairingId = "p1",
        vaultSync = "已同步",
        canFingerprint = true,
    )
}
