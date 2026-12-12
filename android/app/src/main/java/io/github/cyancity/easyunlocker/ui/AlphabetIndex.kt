package io.github.cyancity.easyunlocker.ui

import android.os.Build
import android.view.HapticFeedbackConstants
import android.view.accessibility.AccessibilityManager
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.wrapContentHeight
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.isTraversalGroup
import androidx.compose.ui.semantics.onClick
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.traversalIndex
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.cyancity.easyunlocker.data.IndexBarModel
import io.github.cyancity.easyunlocker.data.IndexScrubber
import io.github.cyancity.easyunlocker.data.SortLetters
import kotlinx.coroutines.delay

/** 字母气泡的测试标记（读屏不读它，气泡本身不进无障碍树）。 */
internal const val INDEX_BUBBLE_TAG = "index-bubble"

/** TalkBack 读的组名：# 读作「数字和符号」。 */
fun groupSpoken(c: Char): String = if (c == SortLetters.OTHER) "数字和符号组" else "$c 组"

/**
 * A 到 Z 索引条 + 字母气泡（实现说明第 8 节）。铺满父级，自己只在 [top] 到底部 [bottom] 之间画：
 * 触控区是屏幕最右 32dp、整条高度；视觉是中间 24dp 的全圆胶囊。按下立刻跳，拖动跟手，
 * 每换到一个有条目的新字母震一下（走系统触摸反馈设置）；灰字母只显示气泡，不跳不震。
 * [pressedPreview] 只给截图测试用：直接画出按住某个字母的样子。
 */
@Composable
fun AlphabetIndexOverlay(
    model: IndexBarModel,
    top: Dp,
    bottom: Dp,
    onJump: (Char) -> Unit,
    modifier: Modifier = Modifier,
    pressedPreview: Char? = null,
) {
    val c = Eu.c
    val view = LocalView.current
    val context = LocalContext.current
    val density = LocalDensity.current
    val reduce = LocalReduceMotion.current
    val jump by rememberUpdatedState(onJump)
    BoxWithConstraints(modifier.fillMaxSize().padding(top = top, bottom = bottom)) {
        val n = model.letters.size
        if (n == 0) return@BoxWithConstraints
        val slot = minOf(EuDimens.indexSlotMax, maxHeight / n)
        val barH = slot * n
        val barTop = (maxHeight - barH) / 2
        val slotPx = with(density) { slot.toPx() }

        var pressed by remember { mutableStateOf(pressedPreview != null) }
        var current by remember { mutableStateOf(pressedPreview) }
        // 气泡显示的字母：松手后还要停 400ms，所以和 current 分开存。
        var bubbleLetter by remember { mutableStateOf(pressedPreview) }
        var fingerY by remember { mutableFloatStateOf(pressedPreview?.let { model.letters.indexOf(it) * slotPx + slotPx / 2 } ?: 0f) }
        var bubbleShown by remember { mutableStateOf(pressedPreview != null) }
        var releaseTick by remember { mutableIntStateOf(0) }
        LaunchedEffect(releaseTick) {
            if (releaseTick > 0) {
                delay(400)
                if (!pressed) bubbleShown = false
            }
        }
        val scrubber = remember(model) { IndexScrubber(model) }

        fun handle(y: Float) {
            fingerY = y
            val step = scrubber.move(y, slotPx)
            scrubber.current?.let { bubbleLetter = it }
            when (step) {
                is IndexScrubber.Step.Jump -> {
                    current = step.letter
                    jump(step.letter)
                    view.performHapticFeedback(
                        if (Build.VERSION.SDK_INT >= 34) HapticFeedbackConstants.SEGMENT_TICK else HapticFeedbackConstants.CLOCK_TICK,
                    )
                    val am = context.getSystemService(AccessibilityManager::class.java)
                    if (am?.isEnabled == true) {
                        @Suppress("DEPRECATION")
                        view.announceForAccessibility("${groupSpoken(step.letter)}，${model.counts[step.letter] ?: 0} 条")
                    }
                }
                is IndexScrubber.Step.Dim -> current = step.letter
                IndexScrubber.Step.Same -> {}
            }
        }

        // 手势协程只起一次，用最新的模型和格高（审查 P1-5）：后台同步或待批准刷新重建索引时，
        // 正在拖的手指不被打断；真被取消（手势被系统收走、页面切走）也一定走收尾，气泡和底框不会卡住。
        val onMove by rememberUpdatedState<(Float) -> Unit> { y -> handle(y) }
        val onRelease by rememberUpdatedState<() -> Unit> {
            pressed = false
            scrubber.release()
            current = null
            releaseTick++
        }

        // 字母条
        Box(
            Modifier
                .align(Alignment.TopEnd)
                .offset(y = barTop)
                .width(EuDimens.indexTouch)
                .height(barH)
                .semantics {
                    isTraversalGroup = true
                    traversalIndex = 1f
                    contentDescription = "按字母跳转"
                }
                .pointerInput(Unit) {
                    awaitEachGesture {
                        val down = awaitFirstDown(requireUnconsumed = false)
                        down.consume()
                        pressed = true
                        bubbleShown = true
                        try {
                            onMove(down.position.y)
                            do {
                                val e = awaitPointerEvent()
                                e.changes.forEach { it.consume() }
                                e.changes.firstOrNull()?.let { onMove(it.position.y) }
                            } while (e.changes.any { it.pressed })
                        } finally {
                            onRelease()
                        }
                    }
                },
            contentAlignment = Alignment.TopCenter,
        ) {
            val trackShape = RoundedCornerShape(50)
            Column(
                Modifier
                    .width(EuDimens.indexVisual)
                    .height(barH)
                    .then(
                        if (pressed) {
                            Modifier
                                .floatShadow(trackShape, c)
                                .clip(trackShape)
                                .background(if (LocalReduceTransparency.current) c.glassSolid else c.surface)
                                .background(c.glassThick)
                                .border(1.dp, c.hairStrong, trackShape)
                        } else {
                            Modifier
                        },
                    ),
            ) {
                val slotDp = slot.value
                model.letters.forEachIndexed { i, letter ->
                    val on = model.enabled(letter)
                    val isCur = pressed && letter == current
                    val count = model.counts[letter] ?: 0
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .height(slot)
                            .then(
                                if (on) {
                                    Modifier.semantics {
                                        role = Role.Button
                                        contentDescription = "跳到${groupSpoken(letter)}，$count 条"
                                        onClick { jump(letter); true }
                                    }
                                } else {
                                    Modifier.clearAndSetSemantics { }
                                },
                            ),
                        contentAlignment = Alignment.Center,
                    ) {
                        val color = when {
                            isCur -> c.accentText
                            on -> c.fg
                            else -> c.muted
                        }
                        val a = if (on || isCur) 1f else 0.45f
                        if (model.showsLabel(i, slotDp)) {
                            Text(
                                letter.toString(),
                                style = Eu.t.small.copy(
                                    fontSize = 14.sp,
                                    lineHeight = 14.sp,
                                    fontWeight = if (isCur) FontWeight.SemiBold else FontWeight.Medium,
                                ),
                                color = color,
                                // 压缩时格子比字矮：字可以溢出格子画，不裁。
                                modifier = Modifier.wrapContentHeight(unbounded = true).alpha(a).clearAndSetSemantics { },
                            )
                        } else {
                            Box(Modifier.size(4.dp).alpha(a).clip(CircleShape).background(color))
                        }
                    }
                }
            }
        }

        // 字母气泡：右沿离屏幕右边 52dp，竖直以手指为中心，夹在条的上沿 -10 到下沿 -50 之间。
        val bubbleAlpha by animateFloatAsState(if (bubbleShown) 1f else 0f, EuMotion.spec(EuMotion.FAST, reduce), label = "bubble-a")
        val bubbleScale by animateFloatAsState(if (bubbleShown) 1f else 0.96f, EuMotion.spec(EuMotion.FAST, reduce), label = "bubble-s")
        val shownLetter = bubbleLetter
        if (bubbleAlpha > 0f && shownLetter != null) {
            val fingerDp = with(density) { fingerY.toDp() }
            val bubbleTop = (barTop + fingerDp - EuDimens.bubble / 2).coerceIn(barTop - 10.dp, maxOf(barTop - 10.dp, barTop + barH - 50.dp))
            val dim = !model.enabled(shownLetter)
            Box(
                Modifier
                    .align(Alignment.TopEnd)
                    .offset(x = -52.dp, y = bubbleTop)
                    .size(EuDimens.bubble)
                    .graphicsLayer { alpha = bubbleAlpha; scaleX = bubbleScale; scaleY = bubbleScale }
                    .euGlass(CircleShape, GlassKind.Thick, float = true)
                    .testTag(INDEX_BUBBLE_TAG),
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    shownLetter.toString(),
                    style = Eu.t.title.copy(fontSize = 30.sp, lineHeight = 36.sp),
                    color = if (dim) c.muted else c.fg,
                    modifier = Modifier.clearAndSetSemantics { },
                )
            }
        }
    }
}
