package io.github.cyancity.easyunlocker.ui

import android.graphics.Bitmap
import android.graphics.Canvas
import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.requiredSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.test.junit4.AndroidComposeTestRule
import androidx.compose.ui.unit.dp
import java.io.File

/**
 * 截图测试：在一个 412×915dp、3 倍密度的窗口里，把页面画进左上角固定尺寸的「手机」，再裁出来存 PNG。
 * 一次 setContent，靠切换 [variant] 依次拍 360/412 宽、浅色/深色。
 *
 * 需要 Robolectric 原生图形（@GraphicsMode(NATIVE)）。输出目录默认 app/build/shots，可用环境变量 EU_SHOTS_DIR 改。
 */
data class ShotVariant(val widthDp: Int, val heightDp: Int, val dark: Boolean) {
    val tag: String get() = "$widthDp-${if (dark) "dark" else "light"}"
}

val StandardVariants = listOf(
    ShotVariant(360, 800, false),
    ShotVariant(360, 800, true),
    ShotVariant(412, 915, false),
    ShotVariant(412, 915, true),
)

const val SHOT_QUALIFIERS = "w412dp-h915dp-xxhdpi"

private fun shotsDir(): File = File(System.getenv("EU_SHOTS_DIR") ?: "build/shots").apply { mkdirs() }

/**
 * 依次拍 [variants]，文件名 `<name>-<宽>-<light|dark>.png`。[content] 收到当前变体，可按宽度改数据。
 */
fun AndroidComposeTestRule<*, out ComponentActivity>.shoot(
    name: String,
    variants: List<ShotVariant> = StandardVariants,
    content: @Composable (ShotVariant) -> Unit,
) {
    val current = mutableStateOf(variants.first())
    setContent {
        val v by current
        ShotFrame(v) { content(v) }
    }
    val log = File(shotsDir(), "progress.log")
    variants.forEach { v ->
        log.appendText("${System.currentTimeMillis()} start $name-${v.tag}\n")
        current.value = v
        waitForIdle()
        mainClock.advanceTimeBy(1000)
        waitForIdle()
        capture(v, File(shotsDir(), "$name-${v.tag}.png"))
        log.appendText("${System.currentTimeMillis()} done $name-${v.tag}\n")
    }
}

@Composable
private fun ShotFrame(v: ShotVariant, content: @Composable () -> Unit) {
    val density = LocalDensity.current
    val cfg = LocalConfiguration.current
    val fake = android.content.res.Configuration(cfg).apply {
        screenWidthDp = v.widthDp
        screenHeightDp = v.heightDp
    }
    val root = with(density) { Size(v.widthDp.dp.toPx(), v.heightDp.dp.toPx()) }
    UnlockerTheme(darkTheme = v.dark) {
        CompositionLocalProvider(LocalConfiguration provides fake, LocalAmbientRoot provides root) {
            Box(Modifier.requiredSize(v.widthDp.dp, v.heightDp.dp)) { content() }
        }
    }
}

private fun AndroidComposeTestRule<*, out ComponentActivity>.capture(v: ShotVariant, out: File) {
    val view = activity.window.decorView
    val full = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
    runOnUiThread { view.draw(Canvas(full)) }
    val d = activity.resources.displayMetrics.density
    val w = (v.widthDp * d).toInt().coerceAtMost(full.width)
    val h = (v.heightDp * d).toInt().coerceAtMost(full.height)
    val crop = Bitmap.createBitmap(full, 0, 0, w, h)
    out.outputStream().use { crop.compress(Bitmap.CompressFormat.PNG, 100, it) }
}
