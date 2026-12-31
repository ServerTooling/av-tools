package io.github.servertooling.voicesimulator

import android.app.Activity
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.database.ContentObserver
import android.media.AudioFocusRequest
import android.media.AudioManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.provider.Settings
import android.view.View
import android.view.ViewGroup.LayoutParams.MATCH_PARENT
import android.view.ViewGroup.LayoutParams.WRAP_CONTENT
import android.view.WindowInsets
import android.view.WindowManager
import android.widget.LinearLayout
import android.widget.ScrollView
import io.github.servertooling.voicesimulator.engine.HIGHEST_TONE_HZ
import io.github.servertooling.voicesimulator.engine.LOWEST_TONE_HZ
import io.github.servertooling.voicesimulator.engine.Lesson
import io.github.servertooling.voicesimulator.engine.LoopSource
import io.github.servertooling.voicesimulator.engine.LoudAndSoft
import io.github.servertooling.voicesimulator.engine.PinkNoiseSource
import io.github.servertooling.voicesimulator.engine.RoomNoise
import io.github.servertooling.voicesimulator.engine.Scene
import io.github.servertooling.voicesimulator.engine.Singer
import io.github.servertooling.voicesimulator.engine.Source
import io.github.servertooling.voicesimulator.engine.SweepSource
import io.github.servertooling.voicesimulator.engine.ToneSource
import io.github.servertooling.voicesimulator.engine.Voice
import io.github.servertooling.voicesimulator.engine.formatHz
import io.github.servertooling.voicesimulator.engine.nearestGeqBand
import io.github.servertooling.voicesimulator.engine.noteName
import java.util.concurrent.Executors
import kotlin.math.log2
import kotlin.math.pow
import kotlin.math.roundToInt

enum class Mode(val label: String) {
    SPEECH("Speech"), SINGING("Singing"), TONE("Test tone"), LEARN("Learn")
}

enum class Phrase(val label: String, val text: String) {
    MIC_CHECK("Mic check", "Check one, two. Check one, two. Testing the microphone, one, two, three."),
    READING(
        "Reading",
        "Alice was beginning to get very tired of sitting by her sister on the bank, " +
            "and of having nothing to do.",
    ),
    HARD_SOUNDS("S and P sounds", "Peter Piper picked a peck of pickled peppers. She sells sea shells by the sea shore."),
}

enum class Tone(val label: String) { STEADY("One tone"), SWEEP("Sweep"), PINK("Pink noise") }

enum class Loudness(val label: String, val db: Int) { SOFT("Soft", -24), NORMAL("Normal", -12), LOUD("Loud", 0) }

private class Step(val voice: Voice, val loudness: Loudness)

class MainActivity : Activity() {
    private var mode = Mode.SPEECH
    private val voices = sortedSetOf(Voice.WOMAN)
    private var phrase = Phrase.MIC_CHECK
    private var scale = false
    private var tone = Tone.STEADY
    private var toneHz = 1000.0
    private var semitones = 0
    private var levelDb = Loudness.NORMAL.db
    private var lesson = Lesson.GAIN
    private var demo = 0

    private var playing = false
    /** Position in "Run all voices", or null when it isn't running. */
    private var step: Int? = null
    private var message: String? = null
    private var recordings: Map<Voice, Recording> = emptyMap()
    private var toneSource: ToneSource? = null
    private var sweepSource: SweepSource? = null

    private val main = Handler(Looper.getMainLooper())
    private val player = Player()
    private val worker = Executors.newSingleThreadExecutor()
    private lateinit var studio: SpeechStudio
    private lateinit var audio: AudioManager
    private lateinit var focus: AudioFocusRequest
    /** Grows with every change, so speech that finishes late for an old choice is dropped. */
    private var request = 0

    private var release: AppRelease? = null
    private var updating = false
    private var updateProblem: String? = null
    private var updateCheckedAt: Long? = null
    private val updater = Executors.newSingleThreadExecutor()

    private lateinit var ui: Ui
    private val updates = mutableListOf<() -> Unit>()

    private val unplugged = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) = stop()
    }
    private val phoneVolume = object : ContentObserver(main) {
        override fun onChange(selfChange: Boolean) = render()
    }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        ui = Ui(this)
        studio = SpeechStudio(applicationContext)
        audio = getSystemService(AudioManager::class.java)
        focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
            .setAudioAttributes(MEDIA_AUDIO)
            .setOnAudioFocusChangeListener({ if (it < 0) stop() }, main)
            .build()
        volumeControlStream = AudioManager.STREAM_MUSIC
        setContentView(buildScreen())
        render()
    }

    override fun onStart() {
        super.onStart()
        val filter = IntentFilter(AudioManager.ACTION_AUDIO_BECOMING_NOISY)
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(unplugged, filter, RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(unplugged, filter)
        }
        contentResolver.registerContentObserver(Settings.System.CONTENT_URI, true, phoneVolume)
        render()
        if (BuildConfig.UPDATES) checkForUpdate()
    }

    override fun onStop() {
        stop()
        unregisterReceiver(unplugged)
        contentResolver.unregisterContentObserver(phoneVolume)
        super.onStop()
    }

    override fun onDestroy() {
        main.removeCallbacksAndMessages(null)
        worker.execute(studio::close)
        worker.shutdown()
        updater.shutdown()
        super.onDestroy()
    }

    // ---- Updating ----

    /** Looks once a day while the app is in use. Being offline isn't worth a message. */
    private fun checkForUpdate() {
        val now = SystemClock.elapsedRealtime()
        if (updateCheckedAt?.let { now - it < DAY_MS } == true) return
        updateCheckedAt = now
        updater.execute {
            runCatching { AppUpdate.check(BuildConfig.VERSION_CODE.toLong()) }
                .onSuccess { found -> runOnUiThread { offer(found) } }
        }
    }

    internal fun offer(found: AppRelease?) {
        release = found
        render()
    }

    private fun update() {
        val wanted = release ?: return
        if (updating) return
        stop()
        updating = true
        updateProblem = null
        render()
        updater.execute {
            val result = runCatching { AppUpdate.install(applicationContext, wanted) }
            runOnUiThread {
                updating = false
                if (result.isFailure) updateProblem = "The update couldn't be downloaded. Try again."
                render()
            }
        }
    }

    private fun buildUpdate(): View {
        val title = ui.text(15f)
        val button = ui.button("Update", onClick = ::update)
        return ui.column().apply {
            background = ui.rounded(Ui.CARD, 14)
            setPadding(ui.dp(14), ui.dp(12), ui.dp(14), ui.dp(12))
            addView(title)
            addView(button, spaced(8))
            updates += {
                visibility = if (release == null) View.GONE else View.VISIBLE
                title.text = updateProblem ?: "Version ${release?.version} is ready."
                button.text = if (updating) "Updating" else "Update"
                button.isEnabled = !updating
            }
        }
    }

    // ---- Playing ----

    private fun start() {
        message = null
        if (audio.requestAudioFocus(focus) != AudioManager.AUDIOFOCUS_REQUEST_GRANTED) {
            message = "Another app is using the sound, such as a call."
            step = null
            render()
            return
        }
        playing = true
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        load()
    }

    private fun stop() {
        request++
        playing = false
        step = null
        main.removeCallbacksAndMessages(null)
        player.stop()
        audio.abandonAudioFocusRequest(focus)
        window.clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        message = null
        render()
    }

    /** Applies a changed choice, at once or after [delay] ms so that sliding doesn't stutter. */
    private fun changed(delay: Long = 0) {
        if (step != null) stop()
        render()
        if (!playing) return
        request++
        later(LOAD, delay, ::load)
    }

    /** Runs [action] after [delay] ms, replacing any earlier one waiting under the same [token]. */
    private fun later(token: Any, delay: Long, action: () -> Unit) {
        main.removeCallbacksAndMessages(token)
        main.postAtTime(action, token, SystemClock.uptimeMillis() + delay)
    }

    private fun speaks() = mode == Mode.SPEECH || mode == Mode.LEARN

    /** Gets the sound ready for the current choices and plays it. */
    private fun load() {
        val mine = ++request
        if (!speaks()) {
            begin()
            return
        }
        val wanted = if (step != null) Voice.entries else voices.toList()
        val text = spokenPhrase().text
        val pitch = semitones
        // Phrases made before are ready at once, so only a real wait stops the sound and says so.
        later(PREPARING, 300) {
            message = "Preparing the voices. The first time can take a minute."
            player.stop()
            render()
        }
        worker.execute {
            val result = runCatching { wanted.associateWith { studio.record(text, it, pitch) } }
            main.post {
                if (mine != request || !playing) return@post
                main.removeCallbacksAndMessages(PREPARING)
                result.onSuccess {
                    recordings = it
                    message = null
                    begin()
                }.onFailure {
                    stop()
                    message = (it as? SpeechUnavailable)?.message ?: "The voices could not be prepared."
                    render()
                }
            }
        }
    }

    private fun begin() {
        if (step != null) playStep() else playScene(voices.toList(), levelDb)
    }

    private fun playScene(singing: List<Voice>, db: Int) {
        toneSource = null
        sweepSource = null
        val sources: List<Source> = when (mode) {
            Mode.TONE -> listOf(
                when (tone) {
                    Tone.STEADY -> ToneSource(toneHz).also { toneSource = it }
                    Tone.SWEEP -> SweepSource().also { sweepSource = it }
                    Tone.PINK -> PinkNoiseSource()
                },
            )
            Mode.SINGING -> singing.map { Singer(it, it.pitchHz(semitones), scale, seed = it.ordinal) }
            Mode.SPEECH -> singing.map { LoopSource(recordings.getValue(it).samples) }
            Mode.LEARN -> singing.map {
                val said = LoopSource(recordings.getValue(it).samples)
                if (lesson.loudAndSoft) LoudAndSoft(said) else said
            }
        }
        val effects = if (mode == Mode.LEARN) listOfNotNull(lesson.demos[demo].effect?.invoke()) else emptyList()
        val room = if (mode == Mode.LEARN && lesson.roomNoise) listOf(RoomNoise()) else emptyList()
        player.mixer.setLevelDb(db.toDouble())
        player.play(Scene(sources + room, effects))
        render()
        followSweep()
    }

    private fun followSweep() {
        if (sweepSource == null || !playing) return
        render()
        later(SWEEP, SWEEP_REFRESH_MS, ::followSweep)
    }

    private fun playStep() {
        val index = step ?: return
        if (index == STEPS.size) {
            stop()
            message = "Finished all voices."
            render()
            return
        }
        playScene(listOf(STEPS[index].voice), STEPS[index].loudness.db)
        main.postDelayed({
            step = index + 1
            playStep()
        }, STEP_MS)
    }

    // ---- Screen ----

    private fun spokenPhrase() = if (mode == Mode.LEARN) Phrase.MIC_CHECK else phrase

    private fun buildScreen(): View {
        val content = ui.column().apply { setPadding(ui.dp(18), ui.dp(14), ui.dp(18), ui.dp(14)) }
        content.addView(ui.text(21f, bold = true).apply { text = getString(R.string.app_name) })
        content.addView(buildUpdate(), spaced(12))
        content.addView(buildStatus(), spaced(12))

        section(content, "Sound") {
            choices(Mode.entries, 4, { it.label }, { it == mode }) { mode = it; changed() }
        }
        section(content, "Lesson", { mode == Mode.LEARN }) {
            choices(Lesson.entries, 2, { it.title }, { it == lesson }) { lesson = it; demo = 0; changed() }
        }
        content.addView(buildLesson(), spaced(4))
        section(content, "Voices (pick one or more)", { mode != Mode.TONE }) {
            choices(Voice.entries, 3, { it.label }, { it in voices }) {
                if (it !in voices) voices += it else if (voices.size > 1) voices -= it
                changed()
            }
        }
        section(content, "Phrase", { mode == Mode.SPEECH }) {
            choices(Phrase.entries, 3, { it.label }, { it == phrase }) { phrase = it; changed() }
        }
        section(content, "Style", { mode == Mode.SINGING }) {
            choices(listOf(false, true), 2, { if (it) "Sing a scale" else "Hold a note" }, { it == scale }) {
                scale = it
                changed()
            }
        }
        section(content, "Tone", { mode == Mode.TONE }) {
            choices(Tone.entries, 3, { it.label }, { it == tone }) { tone = it; changed() }
        }
        section(content, "Frequency", { mode == Mode.TONE && tone == Tone.STEADY }, { formatHz(toneHz) }) {
            val octaves = log2(HIGHEST_TONE_HZ / LOWEST_TONE_HZ)
            slider("Frequency", 480, { (log2(toneHz / LOWEST_TONE_HZ) / octaves * 480).roundToInt() }) {
                toneHz = LOWEST_TONE_HZ * 2.0.pow(octaves * it / 480)
                toneSource?.hz = toneHz
                render()
            }
        }
        section(content, "Pitch", { mode != Mode.TONE }, ::pitchLabel) {
            slider("Pitch", 24, { semitones + 12 }) {
                semitones = it - 12
                changed(delay = 400)
            }
        }
        section(content, "Volume", value = { "$levelDb dB, phone at ${phoneVolumePercent()}%".replace('-', '−') }) {
            ui.column().apply {
                addView(slider("Volume", 40, { levelDb + 40 }) { setLevel(it - 40) })
                addView(choices(Loudness.entries, 3, { it.label }, { it.db == levelDb }) { setLevel(it.db) })
            }
        }

        val scroll = ScrollView(this).apply { addView(content) }
        return ui.column().apply {
            addView(scroll, LinearLayout.LayoutParams(MATCH_PARENT, 0, 1f))
            addView(buildFooter())
            setOnApplyWindowInsetsListener { view, insets ->
                if (Build.VERSION.SDK_INT >= 30) {
                    val bars = insets.getInsets(
                        WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout(),
                    )
                    view.setPadding(bars.left, bars.top, bars.right, bars.bottom)
                    WindowInsets.CONSUMED
                } else {
                    @Suppress("DEPRECATION")
                    view.setPadding(0, insets.systemWindowInsetTop, 0, insets.systemWindowInsetBottom)
                    insets
                }
            }
        }
    }

    private fun buildStatus(): View {
        val title = ui.text(20f, bold = true)
        val detail = ui.text(14f, Ui.MUTED)
        updates += {
            title.text = statusTitle()
            detail.text = statusDetail()
            detail.visibility = if (detail.text.isEmpty()) View.GONE else View.VISIBLE
        }
        return ui.column().apply {
            background = ui.rounded(Ui.CARD, 14)
            setPadding(ui.dp(14), ui.dp(12), ui.dp(14), ui.dp(12))
            addView(title)
            addView(detail)
        }
    }

    private fun buildLesson(): View {
        val box = ui.column()
        var shown: Lesson? = null
        val demoButtons = mutableListOf<View>()
        val hear = ui.text(15f)
        updates += {
            box.visibility = if (mode == Mode.LEARN) View.VISIBLE else View.GONE
            if (shown != lesson) {
                shown = lesson
                box.removeAllViews()
                demoButtons.clear()
                box.addView(ui.text(15f).apply { text = lesson.summary })
                box.addView(heading("1. Hear it on this phone"), spaced(14))
                lesson.demos.forEachIndexed { i, choice ->
                    demoButtons += ui.button(choice.label) { demo = i; changed() }
                }
                box.addView(ui.rows(demoButtons, 3), spaced(7))
                box.addView(hear)
                box.addView(heading("2. Try it on the QU-16"), spaced(14))
                val steps = listOf(
                    "Choose \"${lesson.demos[0].label}\" above, so the mixer does all the work, " +
                        "and hold the mic at the phone's speaker.",
                ) + lesson.steps
                for (line in steps) box.addView(ui.text(15f).apply { text = "•  $line" }, spaced(5))
            }
            demoButtons.forEachIndexed { i, button -> button.isSelected = i == demo }
            hear.text = lesson.demos[demo].hear
        }
        return box
    }

    private fun buildFooter(): View {
        val play = ui.button("Play", tall = true) { if (playing) stop() else start() }
        play.isSelected = true
        val all = ui.button("Run all voices", tall = true) {
            stop()
            step = 0
            start()
        }
        updates += {
            play.text = if (playing) "Stop" else "Play"
            all.visibility = if (mode == Mode.SPEECH || mode == Mode.SINGING) View.VISIBLE else View.GONE
        }
        return LinearLayout(this).apply {
            setPadding(ui.dp(18), ui.dp(8), ui.dp(18), ui.dp(14))
            addView(play, LinearLayout.LayoutParams(0, WRAP_CONTENT, 1.3f))
            addView(all, LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f).apply { marginStart = ui.dp(9) })
        }
    }

    private fun statusTitle(): String {
        val names = voices.joinToString(" + ") { it.label }
        val index = step
        return when {
            playing && message != null -> "Getting ready"
            index != null && index < STEPS.size ->
                "${STEPS[index].voice.label}, ${STEPS[index].loudness.label.lowercase()} (${index + 1} of ${STEPS.size})"
            !playing -> if (message != null) "Stopped" else "Ready"
            mode == Mode.LEARN -> "${lesson.title}: ${lesson.demos[demo].label}"
            mode != Mode.TONE -> names
            tone == Tone.STEADY -> "${formatHz(toneHz)} tone"
            tone == Tone.SWEEP -> "Sweep: ${formatHz(sweepHz())}"
            else -> "Pink noise"
        }
    }

    private fun statusDetail(): String {
        message?.let { return it }
        if (!playing) return "Hold the mic close to the phone's speaker, then press Play."
        fun fader(hz: Double) = "Nearest QU-16 graphic EQ fader: ${formatHz(nearestGeqBand(hz))}"
        return when (mode) {
            Mode.TONE -> when (tone) {
                Tone.STEADY -> fader(toneHz)
                Tone.SWEEP -> fader(sweepHz())
                Tone.PINK -> "Equal energy in every octave"
            }
            else -> {
                val now = step?.let { listOf(STEPS[it].voice) } ?: voices.toList()
                "Main pitch " + now.joinToString(" + ") { voice ->
                    val hz = if (speaks()) recordings[voice]?.pitchHz else voice.pitchHz(semitones)
                    if (hz == null) "unclear" else "${formatHz(hz)} (${noteName(hz)})"
                }
            }
        }
    }

    private fun sweepHz() = sweepSource?.currentHz ?: LOWEST_TONE_HZ

    private fun pitchLabel() = when {
        semitones == 0 -> "Normal"
        semitones > 0 -> "$semitones semitones higher"
        else -> "${-semitones} semitones lower"
    }

    private fun phoneVolumePercent() =
        audio.getStreamVolume(AudioManager.STREAM_MUSIC) * 100 / audio.getStreamMaxVolume(AudioManager.STREAM_MUSIC)

    private fun setLevel(db: Int) {
        levelDb = db
        if (step == null) player.mixer.setLevelDb(db.toDouble())
        render()
    }

    private fun render() = updates.forEach { it() }

    private fun section(
        parent: LinearLayout,
        name: String,
        shown: () -> Boolean = { true },
        value: () -> String = { "" },
        build: () -> View,
    ) {
        val amount = ui.text(14f)
        val header = LinearLayout(this).apply {
            addView(heading(name), LinearLayout.LayoutParams(0, WRAP_CONTENT, 1f))
            addView(amount)
        }
        val box = ui.column().apply {
            addView(header)
            addView(build(), spaced(7))
        }
        updates += {
            box.visibility = if (shown()) View.VISIBLE else View.GONE
            amount.text = value()
        }
        parent.addView(box, spaced(10))
    }

    private fun heading(name: String) = ui.text(14f, Ui.MUTED, bold = true).apply { text = name }

    private fun <T> choices(
        all: List<T>, perRow: Int, label: (T) -> String, chosen: (T) -> Boolean, choose: (T) -> Unit,
    ): View {
        val buttons = all.map { item -> ui.button(label(item)) { choose(item) } }
        updates += { all.forEachIndexed { i, item -> buttons[i].isSelected = chosen(item) } }
        return ui.rows(buttons, perRow)
    }

    private fun slider(name: String, max: Int, position: () -> Int, onChange: (Int) -> Unit): View {
        val bar = ui.slider(name, max, onChange)
        updates += { if (bar.progress != position()) bar.progress = position() }
        return bar
    }

    private fun spaced(top: Int) = LinearLayout.LayoutParams(MATCH_PARENT, WRAP_CONTENT).apply {
        topMargin = ui.dp(top)
    }

    private companion object {
        val STEPS = Voice.entries.flatMap { voice -> Loudness.entries.map { Step(voice, it) } }
        const val STEP_MS = 5000L
        const val DAY_MS = 24 * 60 * 60 * 1000L
        const val SWEEP_REFRESH_MS = 100L
        val LOAD = Any()
        val PREPARING = Any()
        val SWEEP = Any()
    }
}
