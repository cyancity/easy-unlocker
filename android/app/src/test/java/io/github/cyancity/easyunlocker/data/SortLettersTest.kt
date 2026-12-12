package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** 拼音首字母和分组：用系统 ICU（Robolectric 里是真的 android.icu）。 */
@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34])
class SortLettersTest {
    private val r = IcuRomanizer

    private fun letter(s: String) = SortLetters.autoLetter(s, r)

    @Test fun chineseTakesPinyinInitial() {
        assertEquals('A', letter("阿里云 OSS 访问密钥"))
        assertEquals('B', letter("百度地图接口密钥"))
        assertEquals('M', letter("面板 Redis 缓存"))
        assertEquals('S', letter("上海机房"))
    }

    @Test fun commonPolyphonicPlaceNamesUseTheirReading() {
        assertEquals('C', letter("重庆机房跳板机"))
        assertEquals('C', letter("长沙门店后台"))
        assertEquals('X', letter("厦门测试服"))
        // 不在开头的多音字照常按字转。
        assertEquals('Z', letter("重要备份"))
    }

    @Test fun latinIsUppercased() {
        assertEquals('A', letter("anthropic 接口密钥"))
        assertEquals('O', letter("OpenAI"))
        assertEquals('E', letter("Électricité"))
        assertEquals('U', letter("  über  "))
    }

    @Test fun digitsSymbolsAndEmojiGoToHash() {
        assertEquals('#', letter("1Password 导出"))
        assertEquals('#', letter("🔑 主钥匙"))
        assertEquals('#', letter("_internal"))
        assertEquals('#', letter(""))
    }

    @Test fun manualLetterWins() {
        // 多音字 ICU 给常用读音会排错，用户手改的 sort_letter 优先。
        assertEquals('C', SortLetters.letterFor("重庆机房跳板机", SortLetters.parseManual("c"), r))
        assertEquals('#', SortLetters.letterFor("Apple", SortLetters.parseManual("#"), r))
        assertEquals(null, SortLetters.parseManual("AB"))
        assertEquals(null, SortLetters.parseManual("1"))
    }

    @Test fun tileGlyphKeepsEmojiWhole() {
        assertEquals("🧑‍💻", SortLetters.tileGlyph("🧑‍💻 开发机"))
        assertEquals("阿", SortLetters.tileGlyph("阿里云"))
        assertEquals("S", SortLetters.tileGlyph("sellerpen"))
    }

    @Test fun groupsAreAtoZThenHashAndSortedByPinyin() {
        val names = listOf("上海机房", "Sellerpen 正式数据库", "1Password", "阿里云", "Slack 机器人令牌", "Apple 开发者", "百度")
        val entries = names.map { LetterEntry(it, it, SortLetters.autoLetter(it, r), SortLetters.sortKey(it, r)) }
        val groups = LetterGrouping.group(entries)
        assertEquals(listOf('A', 'B', 'S', '#'), groups.map { it.letter })
        assertEquals(listOf("阿里云", "Apple 开发者"), groups[0].entries.map { it.value })
        // shanghai 排在 sellerpen 和 slack 之间，和系统通讯录一致。
        assertEquals(listOf("Sellerpen 正式数据库", "上海机房", "Slack 机器人令牌"), groups[2].entries.map { it.value })
        assertEquals(listOf("1Password"), groups[3].entries.map { it.value })
    }

    /** 审查 P2-5：补充平面的单个字符不能截成低 16 位当字母（U+10041 截断后是 'A'）。 */
    @Test fun supplementaryCodePointsAreNotTruncatedToAscii() {
        assertEquals('#', letter(String(Character.toChars(0x10041)) + " 线形文字"))
        assertEquals('#', letter(String(Character.toChars(0x1F041)) + " 骨牌"))
    }

    /** 审查 P1-6：一次转写同时给出首字母和排序键，结果和分开算一样。 */
    @Test fun keyMatchesSeparateLetterAndSortKey() {
        val names = listOf("阿里云 OSS", "重庆机房", "Électricité", "1Password", "🧑‍💻 开发机", "面板 Redis", "  über  ", "")
        for (n in names) {
            val k = SortLetters.key(n, null, r)
            assertEquals(n, letter(n), k.letter)
            assertEquals(n, SortLetters.sortKey(n, r), k.sortKey)
        }
        assertEquals('Q', SortLetters.key("阿里云", 'Q', r).letter)
        var calls = 0
        SortLetters.key("阿里云 OSS 访问密钥", null) { calls++; IcuRomanizer.latin(it) }
        assertEquals(1, calls)
    }

    @Test fun warmUpThenTransliterate() {
        IcuRomanizer.warmUp()
        assertEquals('C', letter("长沙门店后台"))
    }
}
