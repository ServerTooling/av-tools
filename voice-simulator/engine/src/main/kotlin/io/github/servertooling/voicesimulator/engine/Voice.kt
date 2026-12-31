package io.github.servertooling.voicesimulator.engine

import kotlin.math.log2
import kotlin.math.pow
import kotlin.math.roundToInt

const val SAMPLE_RATE = 48_000

/**
 * A kind of singer or speaker.
 *
 * [pitchHz] is the note the voice sits at when the pitch slider is centred. [tractScale] moves the
 * resonances (formants) relative to an adult man: shorter throats resonate higher, which is what
 * makes a child sound like a child and not like a man singing high.
 */
enum class Voice(
    val label: String,
    val pitchHz: Double,
    val tractScale: Double,
    val breath: Double,
) {
    DEEP_MAN("Deep man", 90.0, 0.94, 0.02),
    MAN("Man", 125.0, 1.0, 0.02),
    WOMAN("Woman", 210.0, 1.17, 0.04),
    HIGH_WOMAN("High woman", 330.0, 1.2, 0.05),
    CHILD("Child", 290.0, 1.36, 0.05);

    fun pitchHz(semitones: Int): Double = pitchHz * 2.0.pow(semitones / 12.0)
}

private val NOTE_NAMES = arrayOf("C", "C#", "D", "D#", "E", "F", "F#", "G", "G#", "A", "A#", "B")

/** Nearest musical note, such as "A4" for 440 Hz. */
fun noteName(hz: Double): String {
    val midi = (69 + 12 * log2(hz / 440.0)).roundToInt()
    return NOTE_NAMES[Math.floorMod(midi, 12)] + (Math.floorDiv(midi, 12) - 1)
}

/** The 28 third-octave faders of the QU-16 graphic EQ, in Hz. */
val GEQ_BANDS = doubleArrayOf(
    31.5, 40.0, 50.0, 63.0, 80.0, 100.0, 125.0, 160.0, 200.0, 250.0, 315.0, 400.0, 500.0, 630.0,
    800.0, 1000.0, 1250.0, 1600.0, 2000.0, 2500.0, 3150.0, 4000.0, 5000.0, 6300.0, 8000.0,
    10000.0, 12500.0, 16000.0,
)

fun nearestGeqBand(hz: Double): Double = GEQ_BANDS.minBy { kotlin.math.abs(log2(it / hz)) }

fun formatHz(hz: Double): String = when {
    hz < 100 && hz % 1.0 != 0.0 -> "%.1f Hz".format(hz)
    hz < 1000 -> "${hz.roundToInt()} Hz"
    else -> "%.2f".format(hz / 1000).trimEnd('0').trimEnd('.') + " kHz"
}
