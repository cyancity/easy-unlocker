package io.github.cyancity.easyunlocker.data

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class IndexBarModelTest {
    private val counts = mapOf('A' to 3, 'C' to 2, 'M' to 1, '#' to 4)
    private val model = IndexBarModel(SortLetters.ALL, counts)

    @Test fun onlyLettersWithEntriesAreLit() {
        assertEquals(27, model.letters.size)
        assertEquals('#', model.letters.last())
        val lit = model.letters.filter { model.enabled(it) }
        assertEquals(listOf('A', 'C', 'M', '#'), lit)
        assertFalse(model.enabled('B'))
    }

    @Test fun searchShowsOnlyHitLetters() {
        val m = IndexBarModel(listOf('A', 'M'), mapOf('A' to 1, 'M' to 2))
        // 只有两个字母时每格仍不超过 22。
        assertEquals(22f, m.slot(available = 600f, maxSlot = 22f), 0f)
        assertEquals('M', m.letterAt(30f, 22f))
    }

    @Test fun slotShrinksAndLabelsCompress() {
        // 392×850 一格 20dp 不压缩；360×640 一格约 12.3dp，隔一个显示，# 永远显示。
        assertEquals(20f, model.slot(540f, 22f), 0f)
        val small = model.slot(333f, 22f)
        assertEquals(12.33f, small, 0.01f)
        assertTrue(model.showsLabel(0, small))
        assertFalse(model.showsLabel(1, small))
        assertTrue(model.showsLabel(26, small))
        assertFalse(model.showsLabel(1, 8f))
        assertFalse(model.showsLabel(2, 8f))
        assertTrue(model.showsLabel(3, 8f))
        assertTrue(model.showsLabel(5, 20f))
    }

    @Test fun fingerMapsToSlotAndClampsAtEnds() {
        assertEquals('A', model.letterAt(-40f, 20f))
        assertEquals('A', model.letterAt(19f, 20f))
        assertEquals('B', model.letterAt(20f, 20f))
        assertEquals('#', model.letterAt(9999f, 20f))
    }

    @Test fun pressJumpsImmediatelyAndDragChangesLetters() {
        val s = IndexScrubber(model)
        // 按下就跳到 A
        assertEquals(IndexScrubber.Step.Jump('A'), s.move(5f, 20f))
        // 同一个字母上挪动不重复跳、不重复震
        assertEquals(IndexScrubber.Step.Same, s.move(15f, 20f))
        // 拖到灰字母 B：只换气泡
        assertEquals(IndexScrubber.Step.Dim('B'), s.move(25f, 20f))
        // 拖到 C：跳
        assertEquals(IndexScrubber.Step.Jump('C'), s.move(45f, 20f))
        // 回到 A：换了字母，再跳一次
        assertEquals(IndexScrubber.Step.Jump('A'), s.move(1f, 20f))
        s.release()
        assertEquals(null, s.current)
        // 再按下同一个字母也算新的一次
        assertEquals(IndexScrubber.Step.Jump('A'), s.move(1f, 20f))
    }

    @Test fun dragFromTopToBottomJumpsOncePerLitLetter() {
        val s = IndexScrubber(model)
        var jumps = 0
        var y = 0f
        while (y < 27 * 20f) {
            if (s.move(y, 20f) is IndexScrubber.Step.Jump) jumps++
            y += 3f
        }
        assertEquals(4, jumps)
    }

    /** 审查 P1-5：内容一样的索引条相等，后台重建不会让 pointerInput 重启、打断拖动。 */
    @Test fun sameContentModelsAreEqual() {
        val a = IndexBarModel(SortLetters.ALL, mapOf('A' to 2, 'C' to 1))
        val b = IndexBarModel(SortLetters.ALL.toList(), mapOf('C' to 1, 'A' to 2))
        assertEquals(a, b)
        assertEquals(a.hashCode(), b.hashCode())
    }
}
