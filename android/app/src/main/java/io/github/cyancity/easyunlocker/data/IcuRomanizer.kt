package io.github.cyancity.easyunlocker.data

import android.icu.text.Transliterator

/** 系统 ICU 转拉丁字母：汉字转拼音（常用读音）、去掉变音。Transliterator 建起来不便宜，全进程只建一个。 */
object IcuRomanizer : Romanizer {
    private val latin: Transliterator by lazy { Transliterator.getInstance("Any-Latin; Latin-ASCII") }

    @Synchronized
    override fun latin(text: String): String = latin.transliterate(text)

    /** 在后台线程先建好转写器：第一次建要几十到上百毫秒，别等到主线程第一次画凭据库时才建（审查 P1-6）。 */
    fun warmUp() {
        Thread({ runCatching { latin("长") } }, "icu-warmup").apply { isDaemon = true }.start()
    }
}
