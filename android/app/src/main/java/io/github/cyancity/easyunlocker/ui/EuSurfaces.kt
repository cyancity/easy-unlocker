package io.github.cyancity.easyunlocker.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Outline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathOperation
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.asAndroidPath
import androidx.compose.ui.graphics.drawOutline
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/*
 * 玻璃和环境光。
 *
 * 环境光是画在 paper 上的四个淡色圆斑，静态。玻璃（顶栏、标签栏、气泡、弹层……）不做实时背景模糊：
 * 它下面先垫一层「同一位置的 paper + 环境光」（环境光本身就是平滑渐变，模糊前后看着一样），
 * 再叠半透明的玻璃色和玻璃边。效果和设计稿里没有内容压在下面时的模糊玻璃一致；
 * 列表滚到顶栏下面时被挡住而不是糊成一片，和设计的降级做法（实色玻璃）一样清楚。
 * 系统省电 / 降低透明度时（LocalReduceTransparency）整块换成 glassSolid。
 */

/** 环境光按哪块区域铺（整屏尺寸，px）；不给就用整个窗口。截图测试里给固定的手机尺寸。 */
val LocalAmbientRoot = compositionLocalOf<Size?> { null }

/** 整屏的环境光底。放在每个页面最底层。 */
@Composable
fun AmbientBackdrop(modifier: Modifier = Modifier) {
    val c = Eu.c
    Canvas(modifier.fillMaxSize()) {
        drawRect(c.paper)
        drawAmbient(c, size, Offset.Zero)
    }
}

/** 把整屏尺寸为 [root] 的环境光画到当前 DrawScope；[origin] 是当前元素在屏幕里的左上角。 */
fun DrawScope.drawAmbient(c: EuColors, root: Size, origin: Offset) {
    if (root.width <= 0f || root.height <= 0f) return
    translate(-origin.x, -origin.y) {
        // CSS 里写在后面的层在下面：先画左上角暖色椭圆，最后画右上主色。
        val rx = root.width * 0.60f
        val ry = root.height * 0.22f
        scale(1f, ry / rx, pivot = Offset.Zero) {
            drawCircle(
                Brush.radialGradient(0f to c.ambMain, 0.75f to c.ambMain.copy(alpha = 0f), center = Offset.Zero, radius = rx),
                radius = rx,
                center = Offset.Zero,
            )
        }
        blob(c.ambKey, Offset(root.width * 0.08f, root.height * 0.96f), 90.dp.toPx())
        blob(c.ambToken, Offset(root.width * 0.92f, root.height * 0.95f), 110.dp.toPx())
        blob(c.ambApi, Offset(root.width * 0.18f, 40.dp.toPx()), 96.dp.toPx())
        blob(c.ambAccent, Offset(root.width * 0.78f, 30.dp.toPx()), 120.dp.toPx())
    }
}

private fun DrawScope.blob(color: Color, center: Offset, radius: Float) {
    drawCircle(Brush.radialGradient(listOf(color, color.copy(alpha = 0f)), center = center, radius = radius), radius, center)
}

/**
 * 浮层阴影（--shadow-float）：浅色 y14 模糊36 扩展-10，深色 y16 模糊40 扩展-10。
 * Modifier.shadow 做不出负扩展，这里用 Paint.setShadowLayer 画在内缩 10dp 的形状上。
 */
fun Modifier.floatShadow(shape: Shape, c: EuColors): Modifier = drawBehind {
    val spread = 10.dp.toPx()
    val dy = (if (c.isDark) 16.dp else 14.dp).toPx()
    val blur = (if (c.isDark) 40.dp else 36.dp).toPx()
    val inner = Size((size.width - spread * 2).coerceAtLeast(1f), (size.height - spread * 2).coerceAtLeast(1f))
    val outline = shape.createOutline(inner, layoutDirection, this)
    val paint = android.graphics.Paint(android.graphics.Paint.ANTI_ALIAS_FLAG).apply {
        color = android.graphics.Color.TRANSPARENT
        setShadowLayer(blur / 2f, 0f, dy, c.shadowFloat.toArgb())
    }
    drawContext.canvas.nativeCanvas.let { canvas ->
        canvas.save()
        canvas.translate(spread, spread)
        canvas.drawPath(outline.toPath().asAndroidPath(), paint)
        canvas.restore()
    }
}

private fun Outline.toPath(): Path = when (this) {
    is Outline.Rectangle -> Path().apply { addRect(rect) }
    is Outline.Rounded -> Path().apply { addRoundRect(roundRect) }
    is Outline.Generic -> path
}

enum class GlassKind { Regular, Thick }

/**
 * 玻璃面：垫底（paper + 环境光，或 glassSolid）→ 玻璃色 → 左上高光 → 顶部高光线、底部暗线、四周描边。
 * [float] = 浮层（标签栏、弹层、气泡、提示）多一层浮层阴影。
 */
@Composable
fun Modifier.euGlass(shape: Shape, kind: GlassKind = GlassKind.Regular, float: Boolean = false): Modifier {
    val c = Eu.c
    val solid = LocalReduceTransparency.current
    val view = LocalView.current
    val root = LocalAmbientRoot.current
    var origin by remember { mutableStateOf(Offset.Zero) }
    val tint = if (kind == GlassKind.Thick) c.glassThick else c.glass
    return this
        .then(if (float) Modifier.floatShadow(shape, c) else Modifier)
        .onGloballyPositioned { origin = it.positionInRoot() }
        .clip(shape)
        .drawBehind {
            if (solid) {
                drawRect(c.glassSolid)
            } else {
                drawRect(c.paper)
                drawAmbient(c, root ?: Size(view.width.toFloat(), view.height.toFloat()), origin)
                // 浮层下面多半压着白卡内容，环境光透出来要比顶栏淡。
                if (float) drawRect(c.surface.copy(alpha = 0.4f))
                drawRect(tint)
                // 左上角 radial-gradient(120% 70% at 0 0, spec, transparent 55%)
                val rx = size.width * 1.2f
                val ry = size.height * 0.7f
                if (rx > 0f && ry > 0f) {
                    scale(1f, ry / rx, pivot = Offset.Zero) {
                        drawCircle(
                            Brush.radialGradient(0f to c.spec, 0.55f to c.spec.copy(alpha = 0f), center = Offset.Zero, radius = rx),
                            radius = rx,
                            center = Offset.Zero,
                        )
                    }
                }
            }
            drawRims(shape, c)
        }
}

/** 玻璃边：inset 0 1 rimTop、inset 0 -1 rimBottom、inset 0 0 0 1 rimEdge。 */
fun DrawScope.drawRims(shape: Shape, c: EuColors, top: Boolean = true, bottom: Boolean = true) {
    val outline = shape.createOutline(size, layoutDirection, this)
    val base = outline.toPath()
    val px = 1.dp.toPx()
    fun band(dx: Float, dy: Float, color: Color) {
        val shifted = Path().apply { addPath(base, Offset(dx, dy)) }
        val ring = Path().apply { op(base, shifted, PathOperation.Difference) }
        drawPath(ring, color)
    }
    clipPath(base) {
        if (top) band(0f, px, c.rimTop)
        if (bottom) band(0f, -px, c.rimBottom)
        // 四周 1dp：外形减去内缩 1dp 的同形
        // 比 2dp 还窄或还矮时内缩尺寸会变负，有的 Shape 会直接抛异常，所以夹到 0。
        val innerOutline = shape.createOutline(
            Size((size.width - 2 * px).coerceAtLeast(0f), (size.height - 2 * px).coerceAtLeast(0f)),
            layoutDirection,
            this,
        )
        val inner = Path().apply { addPath(innerOutline.toPath(), Offset(px, px)) }
        drawPath(Path().apply { op(base, inner, PathOperation.Difference) }, c.rimEdge)
    }
}

/** 镜片：中性的选中态（标签栏、筛选胶囊）。lens 底 + 顶部 1dp 高光。 */
fun Modifier.lens(shape: Shape, c: EuColors): Modifier = this
    .clip(shape)
    .drawBehind {
        drawOutline(shape.createOutline(size, layoutDirection, this), c.lens)
        drawRims(shape, c, top = true, bottom = false)
    }

/** 卡片：实色 surface + 1dp hair 描边，不加阴影。 */
fun Modifier.euCard(shape: Shape, c: EuColors, color: Color = c.surface, stroke: Color = c.hair, strokeWidth: Dp = 1.dp): Modifier = this
    .clip(shape)
    .drawBehind {
        val outline = shape.createOutline(size, layoutDirection, this)
        drawOutline(outline, color)
        drawOutline(outline, stroke, style = androidx.compose.ui.graphics.drawscope.Stroke(strokeWidth.toPx() * 2))
    }
