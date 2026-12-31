package io.github.servertooling.voicesimulator.engine

import kotlin.math.PI
import kotlin.math.pow
import kotlin.math.sin
import kotlin.math.sqrt
import kotlin.random.Random

const val LOWEST_TONE_HZ = 60.0
const val HIGHEST_TONE_HZ = 16_000.0

/** One steady frequency. */
class ToneSource(@Volatile var hz: Double) : Source {
    private var phase = 0.0

    override fun mixInto(out: FloatArray, count: Int, gain: Float) {
        val amplitude = REFERENCE_RMS * sqrt(2.0) * gain
        val step = 2 * PI * hz / SAMPLE_RATE
        for (i in 0 until count) {
            out[i] += (sin(phase) * amplitude).toFloat()
            phase += step
            if (phase > 2 * PI) phase -= 2 * PI
        }
    }
}

/** Glides from the lowest to the highest tone, spending the same time in each octave, and repeats. */
class SweepSource(private val seconds: Double = 24.0) : Source {
    private var phase = 0.0
    private var position = 0L
    private val length = (seconds * SAMPLE_RATE).toLong()

    /** What is playing right now, for the screen. */
    @Volatile var currentHz = LOWEST_TONE_HZ
        private set

    override fun mixInto(out: FloatArray, count: Int, gain: Float) {
        val amplitude = REFERENCE_RMS * sqrt(2.0) * gain
        val growth = (HIGHEST_TONE_HZ / LOWEST_TONE_HZ).pow(1.0 / length)
        var hz = LOWEST_TONE_HZ * (HIGHEST_TONE_HZ / LOWEST_TONE_HZ).pow(position.toDouble() / length)
        for (i in 0 until count) {
            out[i] += (sin(phase) * amplitude).toFloat()
            phase += 2 * PI * hz / SAMPLE_RATE
            if (phase > 2 * PI) phase -= 2 * PI
            hz *= growth
            if (++position == length) {
                position = 0
                hz = LOWEST_TONE_HZ
            }
        }
        currentHz = hz
    }
}

/** Equal energy in every octave, so a flat system shows a flat line on an analyser. */
class PinkNoiseSource(seed: Int = 1) : Source {
    private val random = Random(seed)
    private val state = DoubleArray(7)

    // Paul Kellet's filter. The constant brings its output to the reference RMS.
    override fun mixInto(out: FloatArray, count: Int, gain: Float) {
        val amplitude = REFERENCE_RMS * gain / UNSCALED_RMS
        for (i in 0 until count) {
            val white = random.nextDouble() * 2 - 1
            state[0] = 0.99886 * state[0] + white * 0.0555179
            state[1] = 0.99332 * state[1] + white * 0.0750759
            state[2] = 0.96900 * state[2] + white * 0.1538520
            state[3] = 0.86650 * state[3] + white * 0.3104856
            state[4] = 0.55000 * state[4] + white * 0.5329522
            state[5] = -0.7616 * state[5] - white * 0.0168980
            val pink = state.sum() + white * 0.5362
            state[6] = white * 0.115926
            out[i] += (pink * amplitude).toFloat()
        }
    }

    private companion object {
        const val UNSCALED_RMS = 1.753
    }
}
