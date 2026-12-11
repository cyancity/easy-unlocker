package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.ItemLeasePrompt
import io.github.cyancity.easyunlocker.data.IcuRomanizer
import io.github.cyancity.easyunlocker.data.ItemMeta
import io.github.cyancity.easyunlocker.data.SortLetters
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 编辑页和条目相关弹层的截图：编辑、添加、保留名报错、更多菜单、排序首字母、删除确认、吊销关联租约。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class EditShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val openai = ShotData.items.first { it.id == "e16" }

    @Test fun editExisting() = rule.shoot("pr3-edit") {
        EditPane(false, openai.name, "Sellerpen 起草回信、面板助手调 GPT", openai.secret, "", "", {}, {}, { _, _, _, _ -> })
    }

    @Test fun addNewAndReservedError() = rule.shoot("pr3-edit-add", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) { v ->
        if (v.dark) {
            EditPane(true, "#items", "", "x", "", "#items 和 #bundle 是保留名，换一个名字。", {}, {}, { _, _, _, _ -> })
        } else {
            EditPane(true, "", "", "", "", "", {}, {}, { _, _, _, _ -> })
        }
    }

    @Test fun menuSheet() = rule.shoot("pr3-sheet-menu", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        val meta = ItemMeta.of(openai)
        Box(Modifier.fillMaxSize()) {
            EuSheetHost({}) { ItemMenuSheet(sortLetterSub(meta, 'O'), {}, {}, {}) }
        }
    }

    @Test fun sortSheet() = rule.shoot("pr3-sheet-sort", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        val cq = ShotData.items.first { it.id == "e5" }
        Box(Modifier.fillMaxSize()) {
            EuSheetHost({}) { SortLetterSheet('Z', SortLetters.autoLetter(ItemMeta.displayName(cq), IcuRomanizer)) {} }
        }
    }

    @Test fun deleteAndRevokeSheets() = rule.shoot("pr3-sheet-delete", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) { v ->
        Box(Modifier.fillMaxSize()) {
            EuSheetHost({}) {
                if (v.dark) {
                    RevokeItemLeasesSheet(ItemLeasePrompt("e16", "OpenAI 接口密钥", "已修改", 2), {}, {})
                } else {
                    ConfirmDeleteSheet("OpenAI 接口密钥", {}, {})
                }
            }
        }
    }
}
