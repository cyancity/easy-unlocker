package io.github.cyancity.easyunlocker.ui

import androidx.activity.ComponentActivity
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import io.github.cyancity.easyunlocker.crypto.OpenSshKey
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

/** 批准页的两个弹层：选条目（带搜索、首行新建）和就地新建，和 7.5 的写法对照。 */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [34], qualifiers = SHOT_QUALIFIERS)
class PickerShotsTest {
    @get:Rule val rule = createAndroidComposeRule<ComponentActivity>()

    private val ca = ShotData.item("ca1", "ops-ssh-ca", "key", "运维 SSH CA", "给跳板机签短时证书", note = OpenSshKey.generate().toPem())

    @Test fun searchMatchesNameTitleAliasAndPurpose() {
        val openai = ShotData.items.first { it.id == "e16" }
        assertTrue(pickerMatches(openai, "oai_api"))
        assertTrue(pickerMatches(openai, "接口密钥"))
        assertTrue(pickerMatches(openai, "起草回信"))
        assertTrue(pickerMatches(openai, "  "))
        assertFalse(pickerMatches(openai, "redis"))
        assertEquals(1, ShotData.items.count { pickerMatches(it, "redis") })
    }

    @Test fun pickerDefault() = rule.shoot("pr4-picker-default", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        EuSheetHost({}) { PickerSheet(ShotData.items, forCA = false, onAddNew = {}) {} }
    }

    @Test fun pickerSearch() = rule.shoot("pr4-picker-search", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) { PickerSheet(ShotData.items, forCA = false, onAddNew = {}, initialQuery = "openai") {} }
    }

    @Test fun pickerNoHit() = rule.shoot("pr4-picker-nohit", listOf(ShotVariant(360, 800, true))) {
        EuSheetHost({}) { PickerSheet(ShotData.items, forCA = false, onAddNew = {}, initialQuery = "STRIPE") {} }
    }

    @Test fun pickerCa() = rule.shoot("pr4-picker-ca", listOf(ShotVariant(412, 915, false))) {
        EuSheetHost({}) { PickerSheet(listOf(ca) + ShotData.items.take(6), forCA = true, onAddNew = {}) {} }
    }

    @Test fun addItem() = rule.shoot("pr4-additem", listOf(ShotVariant(360, 800, false), ShotVariant(412, 915, true))) {
        EuSheetHost({}) { AddItemSheet("r1", "STRIPE_WEBHOOK_SECRET", forCA = false, error = "", onChange = {}, onCancel = {}) { _, _, _, _ -> true } }
    }

    @Test fun addItemError() = rule.shoot("pr4-additem-error", listOf(ShotVariant(360, 800, false))) {
        EuSheetHost({}) { AddItemSheet("r1", "#items", forCA = true, error = "#items 和 #bundle 是保留名，换一个名字。", onChange = {}, onCancel = {}) { _, _, _, _ -> false } }
    }
}
