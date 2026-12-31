package io.github.servertooling.voicesimulator.engine

import kotlin.math.abs
import kotlin.math.pow
import kotlin.math.sign
import kotlin.math.sqrt
import kotlin.math.tanh

/** Every source plays at this RMS before the volume slider, so voices can be compared fairly. */
val REFERENCE_RMS: Double = 10.0.pow(-17.0 / 20)

/** Endless mono audio at [SAMPLE_RATE]. */
interface Source {
    /** Adds the next [count] samples to [out], scaled by [gain]. */
    fun mixInto(out: FloatArray, count: Int, gain: Float)
}

/** Plays a finished recording over and over. */
class LoopSource(private val samples: FloatArray) : Source {
    private var position = 0

    override fun mixInto(out: FloatArray, count: Int, gain: Float) {
        if (samples.isEmpty()) return
        for (i in 0 until count) {
            out[i] += samples[position] * gain
            if (++position == samples.size) position = 0
        }
    }
}

/** What is playing: all sources together, then through the effects in order. */
class Scene(val sources: List<Source>, val effects: List<Effect> = emptyList()) {
    companion object {
        val SILENCE = Scene(emptyList())
    }
}

/**
 * Sums the active sources and applies the volume. Setters may be called from any thread; [render]
 * belongs to the audio thread. Changes fade over a few milliseconds so they never click.
 */
class Mixer {
    @Volatile private var pending = Scene.SILENCE
    @Volatile private var targetGain = 1f

    private var active = Scene.SILENCE
    private var gain = 0f
    private var fade = 0f
    private var scratch = FloatArray(0)

    fun play(scene: Scene) {
        pending = scene
    }

    fun setLevelDb(db: Double) {
        targetGain = 10.0.pow(db / 20).toFloat()
    }

    fun render(out: FloatArray, count: Int = out.size) {
        if (scratch.size < count) scratch = FloatArray(count)
        val next = pending
        if (next !== active && fade <= 0f) active = next
        val fadeTarget = if (next !== active || active.sources.isEmpty()) 0f else 1f

        scratch.fill(0f, 0, count)
        if (active.sources.isNotEmpty()) {
            val share = (1 / sqrt(active.sources.size.toDouble())).toFloat()
            for (source in active.sources) source.mixInto(scratch, count, share)
            for (effect in active.effects) {
                for (i in 0 until count) scratch[i] = effect.process(scratch[i])
            }
        }
        for (i in 0 until count) {
            fade += (fadeTarget - fade).coerceIn(-FADE_STEP, FADE_STEP)
            gain += (targetGain - gain) * GAIN_SMOOTHING
            out[i] = limit(scratch[i] * gain * fade)
        }
    }

    private fun limit(x: Float): Float {
        val size = abs(x)
        if (size <= KNEE) return x
        return sign(x) * (KNEE + (1 - KNEE) * tanh((size - KNEE) / (1 - KNEE)))
    }

    private companion object {
        const val FADE_STEP = 1f / (0.02f * SAMPLE_RATE)
        const val GAIN_SMOOTHING = 1f / (0.01f * SAMPLE_RATE)
        const val KNEE = 0.85f
    }
}
