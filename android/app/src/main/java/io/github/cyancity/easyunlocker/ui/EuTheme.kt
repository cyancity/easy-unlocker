package io.github.cyancity.easyunlocker.ui

import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.TweenSpec
import androidx.compose.animation.core.tween
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.R

/*
 * 安卓 v2 的设计 token：颜色、字阶、尺寸、圆角、动效。值照搬桌面 v2 的 tokens.css
 * （同一套 oklch 换算出的十六进制，见设计交付的「实现说明」第 2 到 6 节），别在页面里写裸色值。
 */

/** 六类凭据各自的颜色：原色、类别方块底、方块里的字。 */
@Immutable
data class CatColors(val base: Color, val tileBg: Color, val tileFg: Color)

@Immutable
data class EuColors(
    val paper: Color,
    val bg: Color,
    val surface: Color,
    val raised: Color,
    val fg: Color,
    val muted: Color,
    val accent: Color,
    val onAccent: Color,
    val accentPressed: Color,
    val accentText: Color,
    val accentQuiet: Color,
    val ok: Color,
    val okText: Color,
    val okQuiet: Color,
    val warn: Color,
    val warnText: Color,
    val warnQuiet: Color,
    val danger: Color,
    val dangerText: Color,
    val dangerQuiet: Color,
    val hair: Color,
    val hairStrong: Color,
    val fgSoft: Color,
    val fgSoftPressed: Color,
    val field: Color,
    val scrim: Color,
    val skeleton: Color,
    val glass: Color,
    val glassThick: Color,
    val glassSolid: Color,
    val lens: Color,
    val rimTop: Color,
    val rimBottom: Color,
    val rimEdge: Color,
    /** 玻璃左上角那块淡高光。 */
    val spec: Color,
    val shadowFloat: Color,
    val login: CatColors,
    val totp: CatColors,
    val api: CatColors,
    val token: CatColors,
    val db: CatColors,
    val key: CatColors,
    /** 环境光：右上主色、左上 API 橙、右下令牌青、左下证书粉、左上角暖色椭圆。 */
    val ambAccent: Color,
    val ambApi: Color,
    val ambToken: Color,
    val ambKey: Color,
    val ambMain: Color,
    val isDark: Boolean,
)

private val CatLoginBase = Color(0xFF52657D)
private val CatTotpBase = Color(0xFF0A7E3A)
private val CatApiBase = Color(0xFFA56300)
private val CatTokenBase = Color(0xFF007980)
private val CatDbBase = Color(0xFF0071B6)
private val CatKeyBase = Color(0xFFB23586)
private val Accent = Color(0xFF5865F2)

val EuLight = EuColors(
    paper = Color(0xFFF1F4F7),
    bg = Color(0xFFF6F7F9),
    surface = Color(0xFFFFFFFF),
    raised = Color(0xFFEDEFF3),
    fg = Color(0xFF14161C),
    muted = Color(0xFF525762),
    accent = Accent,
    onAccent = Color(0xFFFFFFFF),
    accentPressed = Color(0xFF4C58CC),
    accentText = Color(0xFF4B56C7),
    accentQuiet = Color(0xFFEAEFFF),
    ok = Color(0xFF017F31),
    okText = Color(0xFF15662F),
    okQuiet = Color(0xFFE4EFE5),
    warn = Color(0xFF9A5C00),
    warnText = Color(0xFF7D4E16),
    warnQuiet = Color(0xFFF3EBE3),
    danger = Color(0xFFC0393B),
    dangerText = Color(0xFF9E3537),
    dangerQuiet = Color(0xFFFBECEA),
    hair = Color(0x1714161C),
    hairStrong = Color(0x2E14161C),
    fgSoft = Color(0x0F14161C),
    fgSoftPressed = Color(0x1A14161C),
    field = Color(0xCCFFFFFF),
    scrim = Color(0x4214161C),
    skeleton = Color(0x1214161C),
    glass = Color(0x75FFFFFF),
    glassThick = Color(0x99FFFFFF),
    glassSolid = Color(0xFFFEFFFF),
    lens = Color(0x1414161C),
    rimTop = Color(0xE6FFFFFF),
    rimBottom = Color(0x1214161C),
    rimEdge = Color(0x8CFFFFFF),
    spec = Color(0x8CFFFFFF),
    shadowFloat = Color(0x4214161C),
    login = CatColors(CatLoginBase, Color(0xFFE5E8EC), Color(0xFF46556A)),
    totp = CatColors(CatTotpBase, Color(0xFFE0EDE2), Color(0xFF166A35)),
    api = CatColors(CatApiBase, Color(0xFFF3E9DE), Color(0xFF89550B)),
    token = CatColors(CatTokenBase, Color(0xFFDFECEC), Color(0xFF00666C)),
    db = CatColors(CatDbBase, Color(0xFFDFEBF6), Color(0xFF075F98)),
    key = CatColors(CatKeyBase, Color(0xFFF7E3EE), Color(0xFF933271)),
    ambAccent = Accent.copy(alpha = 0.30f),
    ambApi = CatApiBase.copy(alpha = 0.55f),
    ambToken = CatTokenBase.copy(alpha = 0.50f),
    ambKey = CatKeyBase.copy(alpha = 0.42f),
    // oklch(90% 0.06 80) 70%
    ambMain = Color(0xB3F5DDBC),
    isDark = false,
)

val EuDark = EuColors(
    paper = Color(0xFF1D1F24),
    bg = Color(0xFF2B2D31),
    surface = Color(0xFF313338),
    raised = Color(0xFF3B3D43),
    fg = Color(0xFFF2F3F5),
    muted = Color(0xFFB3B8C0),
    accent = Accent,
    onAccent = Color(0xFFFFFFFF),
    accentPressed = Color(0xFF6D7EF5),
    accentText = Color(0xFF9FB0F8),
    accentQuiet = Color(0xFF38405E),
    ok = Color(0xFF6ED274),
    okText = Color(0xFF9ADD9C),
    okQuiet = Color(0xFF3C4A42),
    warn = Color(0xFFEFB233),
    warnText = Color(0xFFF1C77C),
    warnQuiet = Color(0xFF4C463D),
    danger = Color(0xFFFA6863),
    dangerText = Color(0xFFFDA49D),
    dangerQuiet = Color(0xFF543E40),
    hair = Color(0x17F2F3F5),
    hairStrong = Color(0x2EF2F3F5),
    fgSoft = Color(0x0FF2F3F5),
    fgSoftPressed = Color(0x1AF2F3F5),
    field = Color(0xCC313338),
    scrim = Color(0x42F2F3F5),
    skeleton = Color(0x12F2F3F5),
    glass = Color(0x75313338),
    glassThick = Color(0x9E313338),
    glassSolid = Color(0xFF313337),
    lens = Color(0x1FFFFFFF),
    rimTop = Color(0x33FFFFFF),
    rimBottom = Color(0x4C000000),
    rimEdge = Color(0x1FFFFFFF),
    spec = Color(0x1AFFFFFF),
    shadowFloat = Color(0x99000000),
    login = CatColors(CatLoginBase, Color(0xFF393F49), Color(0xFFA7B0BE)),
    totp = CatColors(CatTotpBase, Color(0xFF31463A), Color(0xFF96BE9F)),
    api = CatColors(CatApiBase, Color(0xFF4E4034), Color(0xFFD1B292)),
    token = CatColors(CatTokenBase, Color(0xFF2E454A), Color(0xFF91BCBF)),
    db = CatColors(CatDbBase, Color(0xFF2F4357), Color(0xFF92B9DB)),
    key = CatColors(CatKeyBase, Color(0xFF53384B), Color(0xFFDBA1C2)),
    ambAccent = Accent.copy(alpha = 0.35f),
    ambApi = CatApiBase.copy(alpha = 0.45f),
    ambToken = CatTokenBase.copy(alpha = 0.45f),
    ambKey = CatKeyBase.copy(alpha = 0.40f),
    // oklch(45% 0.06 270) 60%
    ambMain = Color(0x99515C7E),
    isDark = true,
)

/** 桌面打包的思源黑体子集（EU Sans SC，可变字重 400 到 600），安卓用同一份。 */
@OptIn(ExperimentalTextApi::class)
val EuSans = FontFamily(
    Font(R.font.eu_sans_sc, FontWeight.Normal, variationSettings = FontVariation.Settings(FontVariation.weight(400))),
    Font(R.font.eu_sans_sc, FontWeight.Medium, variationSettings = FontVariation.Settings(FontVariation.weight(500))),
    Font(R.font.eu_sans_sc, FontWeight.SemiBold, variationSettings = FontVariation.Settings(FontVariation.weight(600))),
)

/** 等宽数字：倒计时、计数、时间都不跳宽。 */
private const val TNUM = "tnum"

@Immutable
data class EuType(
    val display: TextStyle,
    val title: TextStyle,
    val detail: TextStyle,
    val sub: TextStyle,
    val name: TextStyle,
    val body: TextStyle,
    val small: TextStyle,
    val mono: TextStyle,
    val monoLarge: TextStyle,
)

private fun sans(size: Int, weight: FontWeight, line: Int) = TextStyle(
    fontFamily = EuSans,
    fontWeight = weight,
    fontSize = size.sp,
    lineHeight = line.sp,
    letterSpacing = 0.sp,
    fontFeatureSettings = TNUM,
)

val EuTypeDefault = EuType(
    display = sans(26, FontWeight.SemiBold, 34),
    title = sans(22, FontWeight.SemiBold, 28),
    detail = sans(20, FontWeight.SemiBold, 26),
    sub = sans(18, FontWeight.SemiBold, 24),
    name = sans(16, FontWeight.Medium, 22),
    body = sans(15, FontWeight.Normal, 22),
    small = sans(14, FontWeight.Normal, 20),
    mono = TextStyle(fontFamily = FontFamily.Monospace, fontSize = 14.sp, lineHeight = 20.sp, letterSpacing = 0.sp),
    monoLarge = TextStyle(fontFamily = FontFamily.Monospace, fontSize = 16.sp, lineHeight = 22.sp, letterSpacing = 0.sp),
)

object EuDimens {
    val page = 16.dp
    val touch = 48.dp
    val mainButton = 52.dp
    val button = 48.dp
    val field = 48.dp
    val listRow = 72.dp
    val settingRow = 64.dp
    val optionRow = 52.dp
    val topBarRow = 56.dp
    val tabBar = 64.dp
    val tabBarSide = 16.dp
    val tabBarBottom = 8.dp
    val contentBottom = 112.dp
    val tile = 40.dp
    val tileLarge = 48.dp
    val indexTouch = 32.dp
    val indexVisual = 24.dp
    val indexSlotMax = 22.dp
    val bubble = 60.dp

    val rCtrl = 12.dp
    val rInner = 14.dp
    val rCard = 16.dp
    val rSurface = 20.dp
    val rSheet = 28.dp
    val rTabBar = 32.dp
    val rLens = 26.dp
}

object EuMotion {
    val Ease = CubicBezierEasing(0.22f, 1f, 0.36f, 1f)
    const val PRESS = 100
    const val FAST = 150
    const val STD = 250
    const val DONE = 500

    /** 系统「移除动画」时一律 0ms。 */
    fun <T> spec(ms: Int, reduce: Boolean): TweenSpec<T> = tween(if (reduce) 0 else ms, easing = Ease)
}

val LocalEuColors = staticCompositionLocalOf { EuLight }
val LocalEuType = staticCompositionLocalOf { EuTypeDefault }

/** 系统「降低透明度」或省电时为 true：玻璃全换实色。 */
val LocalReduceTransparency = staticCompositionLocalOf { false }

object Eu {
    val c: EuColors
        @Composable @ReadOnlyComposable get() = LocalEuColors.current
    val t: EuType
        @Composable @ReadOnlyComposable get() = LocalEuType.current
}
