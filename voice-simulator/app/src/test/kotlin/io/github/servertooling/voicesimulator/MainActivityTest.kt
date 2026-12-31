package io.github.servertooling.voicesimulator

import android.graphics.Bitmap
import android.graphics.Canvas
import android.view.View
import android.view.ViewGroup
import android.widget.TextView
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File

/** Drives the real screen and saves pictures of it to app/build/screenshots. */
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w411dp-h914dp-xxhdpi")
class MainActivityTest {
    private val controller = Robolectric.buildActivity(MainActivity::class.java).setup()
    private val root: View = controller.get().window.decorView

    private fun texts(view: View = root): List<TextView> = when {
        view.visibility != View.VISIBLE -> emptyList()
        view is TextView -> listOf(view)
        view is ViewGroup -> (0 until view.childCount).flatMap { texts(view.getChildAt(it)) }
        else -> emptyList()
    }

    private fun shows(text: String) = texts().any { it.text.toString() == text }
    private fun tap(text: String) = texts().first { it.text.toString() == text && it.isClickable }.performClick()

    private fun picture(name: String) {
        root.measure(
            View.MeasureSpec.makeMeasureSpec(root.width, View.MeasureSpec.EXACTLY),
            View.MeasureSpec.makeMeasureSpec(root.height, View.MeasureSpec.EXACTLY),
        )
        root.layout(0, 0, root.width, root.height)
        val bitmap = Bitmap.createBitmap(root.width, root.height, Bitmap.Config.ARGB_8888)
        root.draw(Canvas(bitmap))
        val file = File("build/screenshots/$name.png").apply { parentFile!!.mkdirs() }
        file.outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test
    fun `speech screen`() {
        assertTrue(shows("Ready"))
        assertTrue(shows("Mic check"))
        picture("speech")
    }

    @Test
    fun `singing plays two voices and stops`() {
        tap("Singing")
        tap("Man")
        tap("Play")
        assertTrue(shows("Man + Woman"))
        assertTrue(shows("Main pitch 125 Hz (B2) + 210 Hz (G#3)"))
        picture("singing")
        tap("Loud")
        assertTrue(texts().any { it.text.startsWith("0 dB") })
        tap("Stop")
        assertTrue(shows("Ready"))
    }

    @Test
    fun `the last voice can't be switched off`() {
        tap("Woman")
        assertTrue(texts().first { it.text == "Woman" }.isSelected)
    }

    @Test
    fun `run all voices steps through and changing something ends it`() {
        tap("Singing")
        tap("Run all voices")
        assertTrue(shows("Deep man, soft (1 of 15)"))
        org.robolectric.shadows.ShadowLooper.idleMainLooper(5, java.util.concurrent.TimeUnit.SECONDS)
        assertTrue(shows("Deep man, normal (2 of 15)"))
        tap("Sing a scale")
        assertTrue(shows("Ready"))
    }

    @Test
    fun `tone names the nearest fader`() {
        tap("Test tone")
        assertFalse(shows("Run all voices"))
        tap("Play")
        assertTrue(shows("1 kHz tone"))
        assertTrue(shows("Nearest QU-16 graphic EQ fader: 1 kHz"))
        picture("tone")
        tap("Stop")
    }

    @Test
    fun `each lesson shows its own demos`() {
        tap("Learn")
        tap("PEQ")
        tap("250 Hz up")
        assertTrue(shows("Muddy and boxy, like talking into a bucket."))
        picture("learn")
        tap("Gate")
        assertTrue(shows("You hear the room between phrases."))
        assertEquals(0, texts().count { it.text == "250 Hz up" })
    }

    @Test
    fun `a newer release shows the Update button`() {
        assertFalse(shows("Update"))
        controller.get().offer(AppRelease("1.0.9", 9, "https://example.com/a.apk"))
        assertTrue(shows("Version 1.0.9 is ready."))
        assertTrue(shows("Update"))
        picture("update")
    }

    @Test
    fun `picks the newest finished release of this app`() {
        fun release(tag: String, file: String = "voice-simulator.apk", draft: Boolean = false) =
            """{"tag_name": "$tag", "draft": $draft, "prerelease": false,
                "assets": [{"name": "$file", "browser_download_url": "https://example.com/$tag"}]}"""
        val releases = listOf(
            release("camera-control-v1.0.50", "camera-control.deb"),
            release("voice-simulator-v1.0.30", draft = true),
            release("voice-simulator-v1.0.20", "notes.txt"),
            release("voice-simulator-v1.0.9"),
            release("voice-simulator-v1.0.10"),
        ).joinToString(prefix = "[", postfix = "]")
        val found = AppUpdate.newest(releases, installed = 8)!!
        assertEquals("1.0.10", found.version)
        assertEquals("https://example.com/voice-simulator-v1.0.10", found.apkUrl)
        assertEquals(null, AppUpdate.newest(releases, installed = 10))
    }
}
