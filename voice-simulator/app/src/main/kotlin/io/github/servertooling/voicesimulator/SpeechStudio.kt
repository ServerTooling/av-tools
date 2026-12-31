package io.github.servertooling.voicesimulator

import android.content.Context
import android.os.Bundle
import android.speech.tts.TextToSpeech
import android.speech.tts.UtteranceProgressListener
import io.github.servertooling.voicesimulator.engine.Clip
import io.github.servertooling.voicesimulator.engine.SAMPLE_RATE
import io.github.servertooling.voicesimulator.engine.Voice
import io.github.servertooling.voicesimulator.engine.closestSource
import io.github.servertooling.voicesimulator.engine.measurePitch
import io.github.servertooling.voicesimulator.engine.parseWav
import io.github.servertooling.voicesimulator.engine.prepareSpeech
import io.github.servertooling.voicesimulator.engine.speechRecipe
import java.io.File
import java.util.Locale
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.math.abs
import kotlin.math.ln
import android.speech.tts.Voice as PhoneVoice

/** A phrase ready to loop. [pitchHz] is measured from the result, or null if it was unclear. */
class Recording(val samples: FloatArray, val pitchHz: Double?)

class SpeechUnavailable(message: String) : Exception(message)

/**
 * Turns the phone's own text-to-speech voices into the app's voices. Every call blocks, so use it
 * from one background thread.
 */
class SpeechStudio(private val context: Context) {
    private class Speaker(val voice: PhoneVoice, val pitchHz: Double)

    private val recordings = HashMap<Triple<String, Voice, Int>, Recording>()
    private var speech: TextToSpeech? = null
    private var speakers: List<Speaker> = emptyList()

    fun record(phrase: String, voice: Voice, semitones: Int): Recording {
        val key = Triple(phrase, voice, semitones)
        recordings[key]?.let { return it }
        if (speakers.isEmpty()) speakers = findSpeakers()

        val speaker = speakers[closestSource(voice, speakers.map { it.pitchHz })]
        val target = voice.pitchHz(semitones)
        val recipe = speechRecipe(voice, target, speaker.pitchHz)

        fun attempt(enginePitch: Double): Recording {
            val clip = say(phrase, speaker.voice, enginePitch, recipe.engineRate)
                ?: throw SpeechUnavailable("The phone's speech voice didn't answer. Try again.")
            val samples = prepareSpeech(clip, recipe.speedUp)
            return Recording(samples, measurePitch(samples, SAMPLE_RATE))
        }
        fun miss(recording: Recording) = recording.pitchHz?.let { abs(ln(it / target)) } ?: 1.0

        var best = attempt(recipe.enginePitch)
        val heard = best.pitchHz
        if (heard != null && miss(best) > 0.04) {
            // Engines don't all follow the pitch setting exactly, so correct once by what came out.
            val corrected = (recipe.enginePitch * target / heard).coerceIn(0.3, 3.0)
            val second = attempt(corrected)
            if (miss(second) < miss(best)) best = second
        }
        recordings[key] = best
        return best
    }

    fun close() {
        speech?.shutdown()
        speech = null
    }

    /** Measures the pitch of each English voice on the phone. Slow once, then remembered. */
    private fun findSpeakers(): List<Speaker> {
        val engine = speech ?: connect().also { speech = it }
        val offline = engine.voices.orEmpty().filter {
            it.locale.language == "en" && !it.isNetworkConnectionRequired &&
                TextToSpeech.Engine.KEY_FEATURE_NOT_INSTALLED !in it.features.orEmpty()
        }
        val candidates = offline
            .sortedWith(compareBy({ it.locale.country != "US" }, { it.name }))
            .take(MOST_SPEAKERS)
        val known = context.getSharedPreferences("speakers", Context.MODE_PRIVATE)
        val found = candidates.mapNotNull { voice ->
            val saved = known.getFloat(voice.name, 0f).toDouble()
            val pitch = if (saved > 0) saved else {
                say("Testing one two three four five.", voice, 1.0, 1.0)
                    ?.let { measurePitch(it.samples, it.sampleRate) }
                    ?.also { known.edit().putFloat(voice.name, it.toFloat()).apply() }
            }
            pitch?.let { Speaker(voice, it) }
        }
        if (found.isEmpty()) {
            throw SpeechUnavailable(
                "This phone has no offline English voice. Install Speech Services by Google " +
                    "from the Play Store, or use Singing.",
            )
        }
        return found
    }

    private fun connect(): TextToSpeech {
        val ready = CountDownLatch(1)
        var status = TextToSpeech.ERROR
        val engine = TextToSpeech(context) {
            status = it
            ready.countDown()
        }
        if (!ready.await(15, TimeUnit.SECONDS) || status != TextToSpeech.SUCCESS) {
            engine.shutdown()
            throw SpeechUnavailable("The phone's text-to-speech didn't start. Use Singing instead.")
        }
        return engine
    }

    private fun say(text: String, voice: PhoneVoice, pitch: Double, rate: Double): Clip? {
        val engine = speech ?: return null
        val file = File.createTempFile("speech", ".wav", context.cacheDir)
        val finished = CountDownLatch(1)
        var worked = false
        val id = file.name
        engine.setOnUtteranceProgressListener(object : UtteranceProgressListener() {
            override fun onStart(utteranceId: String?) = Unit
            override fun onDone(utteranceId: String?) = finish(utteranceId, true)
            override fun onError(utteranceId: String?, errorCode: Int) = finish(utteranceId, false)

            @Deprecated("Deprecated in Java")
            override fun onError(utteranceId: String?) = finish(utteranceId, false)

            private fun finish(utteranceId: String?, success: Boolean) {
                if (utteranceId != id) return
                worked = success
                finished.countDown()
            }
        })
        try {
            engine.language = Locale.US
            engine.voice = voice
            engine.setPitch(pitch.toFloat())
            engine.setSpeechRate(rate.toFloat())
            if (engine.synthesizeToFile(text, Bundle(), file, id) != TextToSpeech.SUCCESS) return null
            if (!finished.await(30, TimeUnit.SECONDS) || !worked) return null
            return try {
                parseWav(file.readBytes())
            } catch (_: IllegalArgumentException) {
                null
            }
        } finally {
            file.delete()
        }
    }

    private companion object {
        const val MOST_SPEAKERS = 8
    }
}
