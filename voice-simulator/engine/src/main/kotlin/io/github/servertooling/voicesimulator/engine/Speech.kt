package io.github.servertooling.voicesimulator.engine

import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.abs
import kotlin.math.ln
import kotlin.math.sqrt

/** Mono audio at any sample rate. */
class Clip(val samples: FloatArray, val sampleRate: Int)

/** Reads the 16-bit PCM WAV files that Android's text-to-speech engines write. */
fun parseWav(bytes: ByteArray): Clip {
    val data = ByteBuffer.wrap(bytes).order(ByteOrder.LITTLE_ENDIAN)
    fun tag(at: Int) = String(bytes, at, 4, Charsets.US_ASCII)
    require(bytes.size >= 12 && tag(0) == "RIFF" && tag(8) == "WAVE") { "Not a WAV file" }

    var channels = 0
    var rate = 0
    var at = 12
    while (at + 8 <= bytes.size) {
        val name = tag(at)
        val declared = data.getInt(at + 4)
        val body = at + 8
        // Some engines stream the file and leave the length wrong, so never read past the end.
        val size = if (declared < 0 || declared > bytes.size - body) bytes.size - body else declared
        when (name) {
            "fmt " -> {
                require(size >= 16) { "Broken WAV header" }
                channels = data.getShort(body + 2).toInt()
                rate = data.getInt(body + 4)
                require(data.getShort(body + 14).toInt() == 16) { "Only 16-bit WAV is supported" }
            }
            "data" -> {
                require(channels > 0 && rate > 0) { "WAV data came before its header" }
                val samples = FloatArray(size / 2 / channels) {
                    data.getShort(body + it * 2 * channels) / 32768f
                }
                return Clip(samples, rate)
            }
        }
        at = body + size + (size and 1)
    }
    throw IllegalArgumentException("WAV file has no audio")
}

/**
 * How to ask a text-to-speech voice for a [Voice].
 *
 * The engine changes pitch without touching the resonances. Playing the result faster by [speedUp]
 * then raises both, so the engine is asked for less pitch and slower speech to compensate.
 */
data class SpeechRecipe(val enginePitch: Double, val engineRate: Double, val speedUp: Double)

/** [sourcePitchHz] is the measured pitch of the phone's voice at its normal setting. */
fun speechRecipe(voice: Voice, targetHz: Double, sourcePitchHz: Double): SpeechRecipe {
    val speedUp = voice.tractScale / tractScaleOf(sourcePitchHz)
    return SpeechRecipe(
        enginePitch = (targetHz / (sourcePitchHz * speedUp)).coerceIn(0.3, 3.0),
        engineRate = 1 / speedUp,
        speedUp = speedUp,
    )
}

/** Guesses a speaker's throat size from their pitch: below about 165 Hz is usually a man. */
private fun tractScaleOf(pitchHz: Double) =
    if (pitchHz < 165) Voice.MAN.tractScale else Voice.WOMAN.tractScale

/** Index of the phone voice that needs the least bending to become [voice]. */
fun closestSource(voice: Voice, sourcePitches: List<Double>): Int =
    sourcePitches.indices.minBy {
        val tract = abs(ln(voice.tractScale / tractScaleOf(sourcePitches[it])))
        abs(ln(voice.pitchHz / sourcePitches[it])) + 3 * tract
    }

/** Turns engine output into a loop at the reference loudness with a short pause at the end. */
fun prepareSpeech(clip: Clip, speedUp: Double): FloatArray {
    val spoken = trimSilence(resample(clip.samples, clip.sampleRate * speedUp / SAMPLE_RATE))
    if (spoken.isEmpty()) return spoken
    val gain = (REFERENCE_RMS / speechRms(spoken)).toFloat()
    val result = FloatArray(spoken.size + SAMPLE_RATE / 2)
    for (i in spoken.indices) result[i] = spoken[i] * gain
    return result
}

/** Reads [input] at [step] samples per output sample, with a windowed-sinc filter against aliasing. */
internal fun resample(input: FloatArray, step: Double): FloatArray {
    val cutoff = minOf(1.0, 1 / step) * 0.95
    val reach = (16 / cutoff).toInt()
    return FloatArray((input.size / step).toInt()) { n ->
        val centre = n * step
        val first = maxOf(0, centre.toInt() - reach + 1)
        val last = minOf(input.size - 1, centre.toInt() + reach)
        var sum = 0.0
        for (i in first..last) {
            val x = i - centre
            val window = 0.5 + 0.5 * kotlin.math.cos(Math.PI * x / (reach + 1))
            val angle = Math.PI * x * cutoff
            val sinc = if (abs(angle) < 1e-9) 1.0 else kotlin.math.sin(angle) / angle
            sum += input[i] * sinc * window * cutoff
        }
        sum.toFloat()
    }
}

private fun trimSilence(samples: FloatArray): FloatArray {
    val peak = samples.maxOfOrNull { abs(it) } ?: 0f
    if (peak < 1e-4f) return FloatArray(0)
    val floor = peak * 0.02f
    return samples.copyOfRange(
        samples.indexOfFirst { abs(it) > floor },
        samples.indexOfLast { abs(it) > floor } + 1,
    )
}

/** RMS of the parts where someone is talking, so pauses don't make a phrase louder. */
internal fun speechRms(samples: FloatArray): Double {
    val frame = SAMPLE_RATE / 50
    val powers = (0..(samples.size - 1) / frame).map { f ->
        val end = minOf(samples.size, (f + 1) * frame)
        (f * frame until end).sumOf { samples[it].toDouble() * samples[it] } / (end - f * frame)
    }
    val threshold = powers.max() / 1000
    return sqrt(powers.filter { it > threshold }.average())
}

/** Median pitch of a voice recording, or null when nothing in it has a clear pitch. */
fun measurePitch(samples: FloatArray, sampleRate: Int): Double? {
    val skip = maxOf(1, sampleRate / 12_000)
    val rate = sampleRate.toDouble() / skip
    val x = FloatArray(samples.size / skip) { n ->
        var sum = 0f
        for (i in 0 until skip) sum += samples[n * skip + i]
        sum / skip
    }
    val shortest = (rate / 700).toInt()
    val longest = (rate / 60).toInt()
    val window = (rate * 0.04).toInt()
    val loudest = x.maxOfOrNull { abs(it) } ?: return null
    if (loudest == 0f) return null

    val found = ArrayList<Double>()
    var start = 0
    while (start + window + longest + 1 < x.size) {
        pitchOfFrame(x, start, window, shortest, longest, loudest)?.let { found += rate / it }
        start += (rate * 0.015).toInt()
    }
    return if (found.size < 5) null else found.sorted()[found.size / 2]
}

/** Period of one frame in samples, by normalised autocorrelation. */
private fun pitchOfFrame(
    x: FloatArray, start: Int, window: Int, shortest: Int, longest: Int, loudest: Float,
): Double? {
    var energy = 0.0
    for (i in start until start + window) energy += x[i].toDouble() * x[i]
    if (energy / window < loudest * loudest * 0.004) return null

    val scores = DoubleArray(longest + 2)
    for (lag in shortest - 1..longest + 1) {
        var cross = 0.0
        var shifted = 0.0
        for (i in start until start + window) {
            cross += x[i].toDouble() * x[i + lag]
            shifted += x[i + lag].toDouble() * x[i + lag]
        }
        scores[lag] = cross / sqrt(energy * shifted + 1e-12)
    }
    val best = (shortest..longest).maxOf { scores[it] }
    if (best < 0.75) return null
    // The first peak nearly as good as the best is the true period; later ones are its multiples.
    val lag = (shortest..longest).first {
        scores[it] >= best * 0.93 && scores[it] >= scores[it - 1] && scores[it] >= scores[it + 1]
            || it == longest
    }
    val curve = scores[lag - 1] - 2 * scores[lag] + scores[lag + 1]
    val shift = if (curve == 0.0) 0.0 else (scores[lag - 1] - scores[lag + 1]) / (2 * curve)
    return lag + shift.coerceIn(-0.5, 0.5)
}
