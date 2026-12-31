package io.github.servertooling.voicesimulator

import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.RippleDrawable
import android.graphics.drawable.StateListDrawable
import android.view.Gravity
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.widget.Button
import android.widget.LinearLayout
import android.widget.SeekBar
import android.widget.TextView

/** The app's few building blocks. */
class Ui(private val context: Context) {
    fun dp(value: Int) = (value * context.resources.displayMetrics.density).toInt()

    fun column() = LinearLayout(context).apply { orientation = LinearLayout.VERTICAL }

    fun text(size: Float, color: Int = TEXT, bold: Boolean = false) = TextView(context).apply {
        textSize = size
        setTextColor(color)
        if (bold) typeface = Typeface.create("sans-serif-medium", Typeface.NORMAL)
    }

    /** A button that turns amber while [View.isSelected]. */
    fun button(label: String, tall: Boolean = false, onClick: () -> Unit) = Button(context).apply {
        text = label
        isAllCaps = false
        textSize = if (tall) 17f else 15f
        stateListAnimator = null
        minWidth = 0
        minimumWidth = 0
        minHeight = dp(if (tall) 60 else 48)
        setPadding(dp(4), 0, dp(4), 0)
        setTextColor(ColorStateList(SELECTED_STATES, intArrayOf(ON_ACCENT, TEXT)))
        val fill = StateListDrawable().apply {
            addState(SELECTED_STATES[0], rounded(ACCENT))
            addState(SELECTED_STATES[1], rounded(RAISED))
        }
        background = RippleDrawable(ColorStateList.valueOf(0x40FFFFFF), fill, null)
        setOnClickListener { onClick() }
    }

    fun rounded(color: Int, radius: Int = 10) = GradientDrawable().apply {
        setColor(color)
        cornerRadius = dp(radius).toFloat()
    }

    /** Lays [buttons] out in rows of [perRow] equal columns. */
    fun rows(buttons: List<View>, perRow: Int): LinearLayout = column().apply {
        for (chunk in buttons.chunked(perRow)) {
            val row = LinearLayout(context).apply { gravity = Gravity.FILL_VERTICAL }
            chunk.forEachIndexed { i, button ->
                row.addView(button, LinearLayout.LayoutParams(0, MATCH_PARENT, 1f).apply {
                    if (i > 0) marginStart = dp(7)
                })
            }
            addView(row, LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT).apply {
                bottomMargin = dp(7)
            })
        }
    }

    fun slider(name: String, max: Int, onChange: (Int) -> Unit) = SeekBar(context).apply {
        this.max = max
        contentDescription = name
        minimumHeight = dp(44)
        progressTintList = ColorStateList.valueOf(ACCENT)
        thumbTintList = ColorStateList.valueOf(ACCENT)
        progressBackgroundTintList = ColorStateList.valueOf(MUTED)
        setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
            override fun onProgressChanged(bar: SeekBar, value: Int, fromUser: Boolean) {
                if (fromUser) onChange(value)
            }

            override fun onStartTrackingTouch(bar: SeekBar) = Unit
            override fun onStopTrackingTouch(bar: SeekBar) = Unit
        })
    }

    companion object {
        val TEXT = Color.parseColor("#EEF2F5")
        val MUTED = Color.parseColor("#A9B6C0")
        val CARD = Color.parseColor("#1D252C")
        val RAISED = Color.parseColor("#27313A")
        val ACCENT = Color.parseColor("#F2B84B")
        val ON_ACCENT = Color.parseColor("#1A1300")
        private val SELECTED_STATES =
            arrayOf(intArrayOf(android.R.attr.state_selected), intArrayOf())
    }
}
