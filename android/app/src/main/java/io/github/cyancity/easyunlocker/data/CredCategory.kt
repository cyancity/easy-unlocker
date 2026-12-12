package io.github.cyancity.easyunlocker.data

/** 六类凭据，和桌面 cats.js 同一份：key 是存进条目 extra.category 的值。 */
enum class CredCategory(val key: String, val label: String, val short: String, val secretLabel: String) {
    LOGIN("login", "账号密码", "账号密码", "密码"),
    TOTP("totp", "两步验证与恢复码", "两步验证", "验证码"),
    API("api", "API 密钥", "API 密钥", "密钥"),
    TOKEN("token", "访问令牌与推送密钥", "令牌", "令牌"),
    DB("db", "数据库与云连接", "数据库", "密码"),
    KEY("key", "公私钥与证书", "公私钥", "私钥");

    companion object {
        fun fromKey(key: String?): CredCategory? = entries.firstOrNull { it.key == key }
    }
}
