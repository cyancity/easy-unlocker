package io.github.cyancity.easyunlocker.data

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.LocalDate

class ItemMetaTest {
    private fun item(name: String, extra: Map<String, String> = emptyMap(), aliases: List<String> = emptyList()) =
        VaultItem(id = "1", name = name, aliases = aliases, secret = "s", extra = extra)

    private fun sharedFixture(path: String): File {
        var dir: File? = File(System.getProperty("user.dir")).absoluteFile
        while (dir != null) {
            val candidate = File(dir, path)
            if (candidate.isFile) return candidate
            dir = dir.parentFile
        }
        error("shared fixture not found: $path")
    }

    @Test fun readsDesktopKeys() {
        val meta = ItemMeta.of(
            item(
                "OPENAI_API_KEY",
                mapOf(
                    "category" to "\"api\"",
                    "title" to "\"OpenAI 接口密钥\"",
                    "purpose" to "\"Sellerpen 起草回信。三台机器的 .env 里都有。\"",
                    "purpose_source" to "\"auto\"",
                    "port" to "5432",
                    "usages" to """[{"project":"sellerpen","path":"server/draft.ts","line":18,"machine":"主力机"}]""",
                    "sort_letter" to "\"o\"",
                ),
            ),
        )
        assertEquals(CredCategory.API, meta.category)
        assertTrue(meta.categoryExplicit)
        assertEquals("OpenAI 接口密钥", meta.title)
        assertEquals("Sellerpen 起草回信", meta.listPurpose)
        assertEquals("5432", meta.port)
        assertEquals(1, meta.usages.size)
        assertEquals(18, meta.usages[0].line)
        assertEquals('O', meta.sortLetter)
    }

    @Test fun purposeShortWinsAndDotEnvDoesNotSplit() {
        assertEquals("短的", ItemMeta.of(item("x", mapOf("purpose" to "\"长的。\"", "purpose_short" to "\"短的\""))).listPurpose)
        assertEquals("放在 .env 里给 worker 用", ItemMeta.firstSentence("放在 .env 里给 worker 用"))
        assertEquals("Used by bot", ItemMeta.firstSentence("Used by bot. Second."))
    }

    @Test fun purposeFirstSentenceParityFixture() {
        val fixture = sharedFixture("internal/protocol/testdata/purpose_first_sentence_parity.json")
        val cases = JSONObject(fixture.readText()).getJSONArray("cases")
        assertTrue("purpose parity fixture must have enough cases", cases.length() >= 10)
        for (i in 0 until cases.length()) {
            val c = cases.getJSONObject(i)
            assertEquals(c.getString("name"), c.getString("short"), ItemMeta.firstSentence(c.getString("input")))
        }
    }

    @Test fun guessesCategoryLikeDesktop() {
        assertEquals(CredCategory.KEY, CategoryRules.classify("id_ed25519"))
        assertEquals(CredCategory.KEY, CategoryRules.classify("deploy.pem"))
        assertEquals(CredCategory.TOTP, CategoryRules.classify("GitHub 恢复码"))
        assertEquals(CredCategory.DB, CategoryRules.classify("DATABASE_URL"))
        assertEquals(CredCategory.TOKEN, CategoryRules.classify("SLACK_BOT_TOKEN"))
        assertEquals(CredCategory.API, CategoryRules.classify("STRIPE_KEY"))
        assertEquals(CredCategory.API, CategoryRules.classify("sk-abc"))
        // 和桌面同一条正则：^sk- 只认拼起来的整串开头，所以别名里的 sk- 不算。
        assertEquals(CredCategory.LOGIN, CategoryRules.classify("x", listOf("sk-abc")))
        assertEquals(CredCategory.LOGIN, CategoryRules.classify("Apple 开发者"))
        val unknown = ItemMeta.of(item("Apple 开发者", mapOf("category" to "\"weird\"")))
        assertEquals(CredCategory.LOGIN, unknown.category)
        assertFalse(unknown.categoryExplicit)
    }

    @Test fun writesPurposeAndSortLetterKeepingOtherKeys() {
        val extra = mapOf("vendor" to "\"OpenAI\"", "usages" to "[]")
        val withP = ItemMeta.withPurpose(extra, "  给面板助手用。别处不用。 ")
        assertEquals("\"给面板助手用。别处不用。\"", withP["purpose"])
        assertEquals("\"给面板助手用\"", withP["purpose_short"])
        assertEquals("\"user\"", withP["purpose_source"])
        assertEquals("\"OpenAI\"", withP["vendor"])
        assertEquals("[]", withP["usages"])
        // 清空：用途三键作为一个逻辑字段组写空串，不删（删了或漏写都会被同步合并从远端旧值补回来）。
        val cleared = ItemMeta.withPurpose(withP, "")
        assertEquals(extra + mapOf("purpose" to "\"\"", "purpose_short" to "\"\"", "purpose_source" to "\"\""), cleared)
        assertEquals("", ItemMeta.of(item("x", cleared)).purpose)
        assertEquals("", ItemMeta.of(item("x", cleared)).listPurpose)
        // 原来就没有用途，清空也补整组覆盖哨兵。
        assertEquals(extra + mapOf("purpose" to "\"\"", "purpose_short" to "\"\"", "purpose_source" to "\"\""), ItemMeta.withPurpose(extra, ""))
        val sorted = ItemMeta.withSortLetter(extra, 'C')
        assertEquals("\"C\"", sorted["sort_letter"])
        val auto = ItemMeta.withSortLetter(sorted, null)
        assertEquals(extra + ("sort_letter" to "\"\""), auto)
        assertEquals(null, ItemMeta.of(item("x", auto)).sortLetter)
        assertEquals(extra, ItemMeta.withSortLetter(extra, null))
    }

    /** 审查 P2-4：多行 purpose_short 折成一行；标点开头的 purpose 不再切出空串。 */
    @Test fun listPurposeIsOneLineAndNeverEmptyForRealText() {
        val multi = ItemMeta.of(item("x", mapOf("purpose_short" to "\"给面板\\n  助手用\"")))
        assertEquals("给面板 助手用", multi.listPurpose)
        assertEquals("备份脚本用", ItemMeta.firstSentence("。备份脚本用。别处不用"))
        assertEquals("备份脚本用", ItemMeta.firstSentence("  ！？备份脚本用"))
        assertEquals(". 开头的说明", ItemMeta.firstSentence(". 开头的说明"))
        assertEquals(".env 里的那把", ItemMeta.firstSentence(".env 里的那把"))
        assertEquals("", ItemMeta.firstSentence("。。"))
    }

    @Test fun expiryDays() {
        val meta = ItemMeta.of(item("t", mapOf("expires_at" to "\"2027-01-04T00:00:00Z\"")))
        assertEquals(23L, meta.daysToExpiry(LocalDate.of(2026, 12, 12)))
        assertEquals(null, ItemMeta.of(item("t")).daysToExpiry())
    }
}
