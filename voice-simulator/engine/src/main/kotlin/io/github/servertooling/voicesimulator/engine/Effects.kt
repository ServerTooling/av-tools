package io.github.servertooling.voicesimulator.engine

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.exp
import kotlin.math.log10
import kotlin.math.max
import kotlin.math.pow
import kotlin.math.sin
import kotlin.random.Random

/** Something a mixer channel does to the sound. Levels in dB are relative to [REFERENCE_RMS]. */
fun interface Effect {
    fun process(x: Float): Float
}

private fun fromDb(db: Double) = 10.0.pow(db / 20)

private fun smoothing(milliseconds: Double) = 1 - exp(-1000 / (milliseconds * SAMPLE_RATE))

/** One band of a parametric EQ (the bell filter from the Audio EQ Cookbook). */
class PeqBand(hz: Double, gainDb: Double, q: Double) : Effect {
    private val b0: Double
    private val b1: Double
    private val b2: Double
    private val a1: Double
    private val a2: Double
    private var x1 = 0.0
    private var x2 = 0.0
    private var y1 = 0.0
    private var y2 = 0.0

    init {
        val a = 10.0.pow(gainDb / 40)
        val w = 2 * PI * hz / SAMPLE_RATE
        val alpha = sin(w) / (2 * q)
        val a0 = 1 + alpha / a
        b0 = (1 + alpha * a) / a0
        b1 = -2 * cos(w) / a0
        b2 = (1 - alpha * a) / a0
        a1 = b1
        a2 = (1 - alpha / a) / a0
    }

    override fun process(x: Float): Float {
        val y = b0 * x + b1 * x1 + b2 * x2 - a1 * y1 - a2 * y2
        x2 = x1
        x1 = x.toDouble()
        y2 = y1
        y1 = y
        return y.toFloat()
    }
}

/** Mutes the sound while it stays below the threshold. */
class Gate(thresholdDb: Double, depthDb: Double = 40.0) : Effect {
    private val threshold = REFERENCE_RMS * fromDb(thresholdDb)
    private val closed = fromDb(-depthDb)
    private val hold = SAMPLE_RATE / 20
    private var envelope = 0.0
    private var sinceLoud = hold
    private var gain = closed

    override fun process(x: Float): Float {
        envelope = max(abs(x).toDouble(), envelope * (1 - RELEASE))
        sinceLoud = if (envelope > threshold) 0 else sinceLoud + 1
        gain += if (sinceLoud < hold) (1 - gain) * OPEN else (closed - gain) * CLOSE
        return (x * gain).toFloat()
    }

    private companion object {
        val RELEASE = smoothing(20.0)
        val OPEN = smoothing(1.0)
        val CLOSE = smoothing(40.0)
    }
}

/** Turns the sound down once it passes the threshold, then raises everything by [makeUpDb]. */
class Compressor(
    private val thresholdDb: Double,
    private val ratio: Double,
    private val makeUpDb: Double,
) : Effect {
    private var power = 0.0
    private var reductionDb = 0.0

    override fun process(x: Float): Float {
        power += (x.toDouble() * x - power) * DETECTOR
        val level = 10 * log10(power + 1e-12) - 20 * log10(REFERENCE_RMS)
        val wanted = max(0.0, level - thresholdDb) * (1 - 1 / ratio)
        reductionDb += (wanted - reductionDb) * if (wanted > reductionDb) ATTACK else RELEASE
        return (x * fromDb(makeUpDb - reductionDb)).toFloat()
    }

    private companion object {
        val DETECTOR = smoothing(10.0)
        val ATTACK = smoothing(10.0)
        val RELEASE = smoothing(200.0)
    }
}

/** A preamp turned up so far that the tops of the waves are cut off. */
class TooMuchGain(private val driveDb: Double = 24.0) : Effect {
    override fun process(x: Float): Float =
        ((x * fromDb(driveDb)).coerceIn(-1.0, 1.0) * REFERENCE_RMS * 1.4).toFloat()
}

/** A preamp set so low that turning the channel up later brings its hiss up too. */
class TooLittleGain : Effect {
    private val random = Random(3)

    override fun process(x: Float): Float =
        (x + (random.nextDouble() * 2 - 1) * REFERENCE_RMS * fromDb(-14.0)).toFloat()
}

/** Steady background sound of a room, for hearing what a gate does. */
class RoomNoise : Source {
    private val noise = PinkNoiseSource(seed = 5)

    override fun mixInto(out: FloatArray, count: Int, gain: Float) =
        noise.mixInto(out, count, gain * fromDb(-26.0).toFloat())
}

/** Makes someone drift between loud and soft every few seconds, for hearing what a compressor does. */
class LoudAndSoft(private val source: Source) : Source {
    private var position = 0L
    private var level = 1.0
    private var scratch = FloatArray(0)

    override fun mixInto(out: FloatArray, count: Int, gain: Float) {
        if (scratch.size < count) scratch = FloatArray(count)
        scratch.fill(0f, 0, count)
        source.mixInto(scratch, count, gain)
        for (i in 0 until count) {
            val soft = (position++ / (SECONDS * SAMPLE_RATE)) % 2 == 1L
            level += ((if (soft) SOFT else 1.0) - level) * GLIDE
            out[i] += (scratch[i] * level).toFloat()
        }
    }

    private companion object {
        const val SECONDS = 3
        val SOFT = fromDb(-16.0)
        val GLIDE = smoothing(60.0)
    }
}
