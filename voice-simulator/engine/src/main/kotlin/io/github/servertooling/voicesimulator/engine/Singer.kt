package io.github.servertooling.voicesimulator.engine

import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.exp
import kotlin.math.max
import kotlin.math.pow
import kotlin.math.sin
import kotlin.math.sqrt
import kotlin.random.Random

/** Vowel resonances of an adult man, after Peterson and Barney (1952). */
enum class Vowel(vararg val formants: Double) {
    AH(730.0, 1090.0, 2440.0, 3400.0, 4500.0),
    EH(530.0, 1840.0, 2480.0, 3500.0, 4500.0),
    EE(270.0, 2290.0, 3010.0, 3600.0, 4500.0),
    OH(570.0, 840.0, 2410.0, 3400.0, 4500.0),
    OO(300.0, 870.0, 2240.0, 3400.0, 4500.0),
}

/**
 * A synthetic singer: a buzz with the harmonics of the vocal folds, shaped by five resonators that
 * stand in for the throat and mouth. The pitch is exact, so it lines up with what an analyser shows.
 */
class Singer(
    private val voice: Voice,
    private val pitchHz: Double,
    /** Sings up and down a major scale, changing vowel on each note, rather than holding "ah". */
    private val scale: Boolean,
    seed: Int = 1,
) : Source {
    private val random = Random(seed)
    private val resonators = Array(BANDWIDTHS.size) { Resonator() }
    private val formants = Vowel.AH.formants.map { it * voice.tractScale }.toDoubleArray()

    private var table = FloatArray(TABLE_SIZE)
    private var phase = 0.0
    private var vibratoPhase = 0.0
    private var sampleInNote = 0
    private var noteIndex = 0
    private var level = 0.0
    private var targetLevel = 0.0

    private var noteHz = pitchHz
    private var glideHz = pitchHz
    private var vowel = Vowel.AH

    init {
        startNote()
        level = targetLevel
    }

    override fun mixInto(out: FloatArray, count: Int, gain: Float) {
        var done = 0
        while (done < count) {
            val left = noteLength - sampleInNote
            val block = minOf(BLOCK, count - done, left)
            renderBlock(out, done, block, gain)
            done += block
            sampleInNote += block
            if (sampleInNote == noteLength) {
                sampleInNote = 0
                if (scale) {
                    noteIndex++
                    startNote()
                }
            }
        }
    }

    private val noteLength = SAMPLE_RATE * 3 / 4

    private fun startNote() {
        if (scale) {
            noteHz = pitchHz * 2.0.pow(SCALE_STEPS[noteIndex % SCALE_STEPS.size] / 12.0)
            vowel = Vowel.entries[noteIndex % Vowel.entries.size]
        }
        table = glottalTable(noteHz * (1 + VIBRATO_DEPTH))
        targetLevel = REFERENCE_RMS / steadyRms()
    }

    private fun renderBlock(out: FloatArray, offset: Int, count: Int, gain: Float) {
        // Notes and vowels slide into each other over about 40 ms, as a singer's do.
        val slide = 1 - exp(-count / (0.04 * SAMPLE_RATE))
        glideHz += (noteHz - glideHz) * slide
        level += (targetLevel - level) * slide
        for (i in formants.indices) {
            formants[i] += (vowel.formants[i] * voice.tractScale - formants[i]) * slide
            resonators[i].tune(formants[i], BANDWIDTHS[i] * voice.tractScale)
        }
        vibratoPhase = (vibratoPhase + 2 * PI * VIBRATO_HZ * count / SAMPLE_RATE) % (2 * PI)
        val step = glideHz * (1 + VIBRATO_DEPTH * sin(vibratoPhase)) / SAMPLE_RATE * TABLE_SIZE

        for (i in offset until offset + count) {
            val index = phase.toInt()
            val fraction = (phase - index).toFloat()
            val here = table[index]
            val buzz = here + (table[(index + 1) and (TABLE_SIZE - 1)] - here) * fraction
            phase += step
            if (phase >= TABLE_SIZE) phase -= TABLE_SIZE

            var x = buzz + (random.nextDouble() * 2 - 1) * voice.breath
            for (resonator in resonators) x = resonator.process(x)
            out[i] += (x * level * gain).toFloat()
        }
    }

    /** RMS of the current vowel and note, worked out from its harmonics. */
    private fun steadyRms(): Double {
        val probe = Resonator()
        var power = 0.0
        for (h in 1..harmonics(noteHz)) {
            var amplitude = 1.0 / h
            for (i in BANDWIDTHS.indices) {
                probe.tune(vowel.formants[i] * voice.tractScale, BANDWIDTHS[i] * voice.tractScale)
                amplitude *= probe.magnitude(h * noteHz)
            }
            power += amplitude * amplitude / 2
        }
        return max(sqrt(power), 1e-6)
    }

    private fun harmonics(hz: Double) = max(1, (TOP_HZ / hz).toInt())

    /** One cycle of the vocal-fold buzz, with only harmonics that fit below [TOP_HZ]. */
    private fun glottalTable(hz: Double): FloatArray {
        val sums = DoubleArray(TABLE_SIZE)
        for (h in 1..minOf(harmonics(hz), TABLE_SIZE / 4)) {
            for (i in sums.indices) sums[i] += SINE[(i * h) and (TABLE_SIZE - 1)] / h
        }
        return FloatArray(TABLE_SIZE) { sums[it].toFloat() }
    }

    private companion object {
        const val TABLE_SIZE = 2048
        const val BLOCK = 64
        const val TOP_HZ = 16_000.0
        const val VIBRATO_HZ = 5.2
        const val VIBRATO_DEPTH = 0.008
        val BANDWIDTHS = doubleArrayOf(80.0, 100.0, 140.0, 200.0, 280.0)
        val SCALE_STEPS = intArrayOf(0, 2, 4, 5, 7, 9, 11, 12, 11, 9, 7, 5, 4, 2)
        val SINE = DoubleArray(TABLE_SIZE) { sin(2 * PI * it / TABLE_SIZE) }
    }
}

/** Two-pole resonator with unity gain at 0 Hz, the building block of formant synthesis. */
private class Resonator {
    private var a = 1.0
    private var b = 0.0
    private var c = 0.0
    private var y1 = 0.0
    private var y2 = 0.0

    fun tune(hz: Double, bandwidth: Double) {
        val r = exp(-PI * bandwidth / SAMPLE_RATE)
        c = -r * r
        b = 2 * r * cos(2 * PI * hz / SAMPLE_RATE)
        a = 1 - b - c
    }

    fun process(x: Double): Double {
        val y = a * x + b * y1 + c * y2
        y2 = y1
        y1 = y
        return y
    }

    fun magnitude(hz: Double): Double {
        val w = 2 * PI * hz / SAMPLE_RATE
        val re = 1 - b * cos(w) - c * cos(2 * w)
        val im = b * sin(w) + c * sin(2 * w)
        return a / sqrt(re * re + im * im)
    }
}
