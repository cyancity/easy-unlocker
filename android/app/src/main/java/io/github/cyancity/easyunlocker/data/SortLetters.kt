package io.github.cyancity.easyunlocker.data

import android.icu.text.BreakIterator
import java.text.Collator
import java.util.Locale

/** 把文字转成拉丁字母（汉字转拼音、去音调）。正式包用 android.icu 的 Transliterator，测试可以换。 */
fun interface Romanizer {
    fun latin(text: String): String
}

/**
 * 凭据库按字母分组的规则（实现说明第 9 节）：
 * 排序首字母 = 用户手改的 sort_letter（A 到 Z 或 #），否则取显示名第一个字形：英文转大写，
 * 汉字转拼音取首字母，带变音的拉丁字母去掉变音，其余（数字、emoji、符号）归 #。
 * 组的顺序 A 到 Z 再 #；组内按完整拼音（小写、去音调），相同再按中文 Collator 比原文。
 */
object SortLetters {
    const val OTHER = '#'
    val ALL: List<Char> = ('A'..'Z').toList() + OTHER

    /** 手改值只认 A 到 Z 和 #（小写也收）；别的一律当没改。 */
    fun parseManual(raw: String?): Char? {
        val t = raw?.trim().orEmpty()
        if (t.length != 1) return null
        val c = t[0].uppercaseChar()
        return if (c in 'A'..'Z' || c == OTHER) c else null
    }

    /** 每个线程复用一个切字器：整库重建时不用每条都新建（审查 P1-6）。 */
    private val breaker = ThreadLocal.withInitial { BreakIterator.getCharacterInstance() }

    /** 第一个字形（emoji 组合算一个）。用 ICU 的切法：JDK 自带的会把 🧑‍💻 这种 ZWJ 组合切开。 */
    fun firstGlyph(text: String): String {
        val t = text.trim()
        if (t.isEmpty()) return ""
        val it = breaker.get()!!
        it.setText(t)
        val end = it.next()
        return if (end == BreakIterator.DONE) t else t.substring(0, end)
    }

    /** 列表方块里显示的字：第一个字形，英文转大写。 */
    fun tileGlyph(display: String): String = firstGlyph(display).uppercase(Locale.ROOT).ifEmpty { "?" }

    /**
     * 开头是这些词时按词的读音排：ICU 逐字转拼音，多音字只取最常见的读音（重 = zhong、长 = zhang、厦 = sha），
     * 地名会排错组。只收开头常见的几个，其余靠用户手改排序首字母。
     */
    private val LEADING_READINGS = listOf(
        "重庆" to "chong qing",
        "长沙" to "chang sha",
        "长春" to "chang chun",
        "长城" to "chang cheng",
        "长安" to "chang an",
        "长江" to "chang jiang",
        "厦门" to "xia men",
        "朝阳" to "chao yang",
    )

    /** 开头命中 [LEADING_READINGS] 时：(词的读音, 剩下的文字)。 */
    private fun leadingReading(text: String): Pair<String, String>? =
        LEADING_READINGS.firstOrNull { text.startsWith(it.first) }?.let { (word, reading) -> reading to text.substring(word.length) }

    /** 一条的排序首字母和组内排序键。 */
    data class Key(val letter: Char, val sortKey: String)

    /**
     * 首字母和排序键一起算，整条只转一次拼音（审查 P1-6：500 条以上时转写是重建列表的大头）。
     * 首字母取转写结果的第一个字母，和单独转第一个字形结果一样（ICU 的汉字转拼音是逐字的）。
     */
    fun key(display: String, manual: Char?, romanizer: Romanizer): Key {
        val t = display.trim()
        val lead = leadingReading(t)
        val latin = if (lead != null) lead.first + " " + romanizer.latin(lead.second) else romanizer.latin(t)
        return Key(manual ?: autoLetterOf(t, lead, latin), latin.lowercase(Locale.ROOT))
    }

    private fun autoLetterOf(t: String, lead: Pair<String, String>?, latin: String): Char {
        if (lead != null) return lead.first.first().uppercaseChar()
        val glyph = firstGlyph(t)
        if (glyph.isEmpty()) return OTHER
        val cp = glyph.codePointAt(0)
        // 只认单个 BMP 字符的 ASCII 字母；补充平面的字不能截成 16 位来比（U+20041 截断后是 'A'）。
        if (glyph.length == 1 && (cp in 'a'.code..'z'.code || cp in 'A'.code..'Z'.code)) return cp.toChar().uppercaseChar()
        val isHan = Character.UnicodeScript.of(cp) == Character.UnicodeScript.HAN
        val isLetter = Character.isLetter(cp)
        if (!isHan && !isLetter) return OTHER
        val first = latin.trim().firstOrNull()?.uppercaseChar() ?: return OTHER
        return if (first in 'A'..'Z') first else OTHER
    }

    fun autoLetter(display: String, romanizer: Romanizer): Char = key(display, null, romanizer).letter

    fun letterFor(display: String, manual: Char?, romanizer: Romanizer): Char = manual ?: autoLetter(display, romanizer)

    /** 组内排序用的键：完整拼音，小写，只留字母数字和空格。 */
    fun sortKey(display: String, romanizer: Romanizer): String = key(display, null, romanizer).sortKey
}

/** 一条要放进分组列表的条目。 */
data class LetterEntry<T>(val value: T, val display: String, val letter: Char, val sortKey: String)

data class LetterGroup<T>(val letter: Char, val entries: List<LetterEntry<T>>)

object LetterGrouping {
    private val collator: Collator = Collator.getInstance(Locale.CHINA)

    fun <T> group(entries: List<LetterEntry<T>>): List<LetterGroup<T>> {
        val byLetter = entries.groupBy { it.letter }
        return SortLetters.ALL.mapNotNull { letter ->
            val list = byLetter[letter] ?: return@mapNotNull null
            LetterGroup(letter, list.sortedWith { a, b ->
                val k = a.sortKey.compareTo(b.sortKey)
                if (k != 0) k else collator.compare(a.display, b.display)
            })
        }
    }
}

/**
 * 索引条的字母、格子和按住拖动的逻辑（纯计算，界面只管画和震）。
 * [letters]：平时 A 到 Z 加 #；搜索时只给有结果的字母。[counts]：当前筛选下每个字母的条数，0 = 灰字母。
 * data class：内容一样就相等，后台刷新重建出同样的索引时不会打断正在拖的手势（审查 P1-5）。
 */
data class IndexBarModel(val letters: List<Char>, val counts: Map<Char, Int>) {
    fun enabled(c: Char): Boolean = (counts[c] ?: 0) > 0

    /** 每格高：min(最大格高, 可用高 / 字母数)。 */
    fun slot(available: Float, maxSlot: Float): Float =
        if (letters.isEmpty()) 0f else minOf(maxSlot, available / letters.size)

    /** 手指 y（相对整条顶端）落在哪个字母上；拖出整条时贴到两端。 */
    fun letterAt(y: Float, slot: Float): Char? {
        if (letters.isEmpty() || slot <= 0f) return null
        val i = (y / slot).toInt().coerceIn(0, letters.lastIndex)
        return letters[i]
    }

    /** 压缩画法：格子 ≥16 全显示；9 到 16 隔一个；更小隔两个。# 永远显示。返回 true = 这一格画字母，false = 画圆点。 */
    fun showsLabel(index: Int, slotDp: Float): Boolean {
        if (letters.getOrNull(index) == SortLetters.OTHER) return true
        val step = when {
            slotDp >= 16f -> 1
            slotDp >= 9f -> 2
            else -> 3
        }
        return index % step == 0
    }
}

/**
 * 一次按住拖动的状态：同一个字母来回不重复跳、不重复震；灰字母只显示气泡，不跳不震。
 */
class IndexScrubber(private val model: IndexBarModel) {
    var current: Char? = null
        private set

    sealed interface Step {
        /** 换到一个有条目的新字母：滚过去并震一下。 */
        data class Jump(val letter: Char) : Step
        /** 换到灰字母：只更新气泡。 */
        data class Dim(val letter: Char) : Step
        /** 还在同一个字母上。 */
        data object Same : Step
    }

    fun move(y: Float, slot: Float): Step {
        val c = model.letterAt(y, slot) ?: return Step.Same
        if (c == current) return Step.Same
        current = c
        return if (model.enabled(c)) Step.Jump(c) else Step.Dim(c)
    }

    fun release() {
        current = null
    }
}
