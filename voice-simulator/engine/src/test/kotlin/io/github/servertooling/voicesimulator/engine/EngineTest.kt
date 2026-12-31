package io.github.servertooling.voicesimulator.engine

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.abs
import kotlin.math.log10
import kotlin.math.log2
import kotlin.math.sqrt

class EngineTest {
    private fun play(source: Source, seconds: Double): FloatArray {
        val out = FloatArray((seconds * SAMPLE_RATE).toInt())
        source.mixInto(out, out.size, 1f)
        return out
    }

    private fun db(ratio: Double) = 20 * log10(ratio)
    private fun rms(x: FloatArray) = sqrt(x.sumOf { it.toDouble() * it } / x.size)

    @Test
    fun `every voice sings the pitch it was asked for`() {
        for (voice in Voice.entries) for (semitones in listOf(-7, 0, 7)) {
            val hz = voice.pitchHz(semitones)
            val heard = measurePitch(play(Singer(voice, hz, scale = false), 2.0), SAMPLE_RATE)
            assertNotNull("$voice $semitones", heard)
            assertEquals("$voice $semitones", 0.0, 12 * log2(heard!! / hz), 0.3)
        }
    }

    @Test
    fun `all sources are equally loud`() {
        val sources = Voice.entries.flatMap {
            listOf(Singer(it, it.pitchHz, false), Singer(it, it.pitchHz, true))
        } + ToneSource(1000.0) + SweepSource() + PinkNoiseSource()
        for (source in sources) {
            assertEquals("$source", 0.0, db(rms(play(source, 6.0)) / REFERENCE_RMS), 1.5)
        }
    }

    @Test
    fun `scale moves through different notes`() {
        val sung = play(Singer(Voice.MAN, 125.0, scale = true), 6.0)
        val third = sung.copyOfRange((1.6 * SAMPLE_RATE).toInt(), (2.2 * SAMPLE_RATE).toInt())
        assertEquals(125.0 * 1.26, measurePitch(third, SAMPLE_RATE)!!, 3.0)
    }

    @Test
    fun `mixer never clips and follows the volume`() {
        val mixer = Mixer()
        val out = FloatArray(SAMPLE_RATE * 2)
        mixer.play(Scene(Voice.entries.map { Singer(it, it.pitchHz, false) }))
        mixer.setLevelDb(0.0)
        mixer.render(out)
        assertTrue(out.all { abs(it) <= 1f })
        val loud = rms(out.copyOfRange(SAMPLE_RATE, out.size))
        mixer.setLevelDb(-20.0)
        mixer.render(out)
        assertEquals(-20.0, db(rms(out.copyOfRange(SAMPLE_RATE, out.size)) / loud), 0.5)
    }

    @Test
    fun `mixer fades to silence and between sources`() {
        val mixer = Mixer()
        val block = FloatArray(480)
        mixer.play(Scene(listOf(ToneSource(200.0))))
        repeat(100) { mixer.render(block) }
        assertTrue(rms(block) > 0.05)
        var last = block.last()
        for (next in listOf(Scene(listOf(ToneSource(300.0))), Scene.SILENCE)) {
            mixer.play(next)
            repeat(20) {
                mixer.render(block)
                for (sample in block) {
                    assertTrue("click", abs(sample - last) < 0.02)
                    last = sample
                }
            }
        }
        assertEquals(0.0, rms(block), 0.0)
    }

    @Test
    fun `wav files are read, also with a wrong length`() {
        val header = ByteBuffer.allocate(44 + 6).order(ByteOrder.LITTLE_ENDIAN)
        header.put("RIFF".toByteArray()).putInt(0).put("WAVEfmt ".toByteArray()).putInt(16)
            .putShort(1).putShort(1).putInt(24000).putInt(48000).putShort(2).putShort(16)
            .put("data".toByteArray()).putInt(-1)
            .putShort(0).putShort(16384).putShort(-16384)
        val clip = parseWav(header.array())
        assertEquals(24000, clip.sampleRate)
        assertEquals(listOf(0f, 0.5f, -0.5f), clip.samples.toList())
    }

    @Test
    fun `resampling keeps a tone and rejects aliases`() {
        fun tone(hz: Double, rate: Int) =
            FloatArray(rate) { kotlin.math.sin(2 * Math.PI * hz * it / rate).toFloat() }
        val up = resample(tone(1000.0, 24000), 0.5)
        assertEquals(SAMPLE_RATE.toDouble(), up.size.toDouble(), 2.0)
        assertEquals(0.707, rms(up), 0.01)
        assertTrue(rms(resample(tone(22000.0, 48000), 2.0)) < 0.02)
    }

    @Test
    fun `recipe reaches the target pitch and keeps the speaking speed`() {
        for (voice in Voice.entries) for (source in listOf(110.0, 200.0)) {
            val recipe = speechRecipe(voice, voice.pitchHz, source)
            assertEquals(voice.pitchHz, source * recipe.enginePitch * recipe.speedUp, 0.01)
            assertEquals(1.0, recipe.engineRate * recipe.speedUp, 1e-9)
        }
    }

    @Test
    fun `men come from male phone voices and children from female ones`() {
        val phone = listOf(205.0, 112.0)
        assertEquals(1, closestSource(Voice.DEEP_MAN, phone))
        assertEquals(1, closestSource(Voice.MAN, phone))
        assertEquals(0, closestSource(Voice.WOMAN, phone))
        assertEquals(0, closestSource(Voice.CHILD, phone))
    }

    @Test
    fun `silence and noise have no pitch`() {
        assertNull(measurePitch(FloatArray(SAMPLE_RATE), SAMPLE_RATE))
        assertNull(measurePitch(play(PinkNoiseSource(), 1.0).also { x ->
            for (i in x.indices.reversed()) if (i > 0) x[i] -= x[i - 1]
        }, SAMPLE_RATE))
        assertEquals(0, prepareSpeech(Clip(FloatArray(100), 24000), 1.0).size)
    }

    private fun through(effect: Effect, x: FloatArray) = FloatArray(x.size) { effect.process(x[it]) }

    /** Level change in dB once the effect has settled. */
    private fun change(effect: Effect, hz: Double, levelDb: Double = 0.0): Double {
        val x = play(ToneSource(hz), 2.0)
        for (i in x.indices) x[i] *= Math.pow(10.0, levelDb / 20).toFloat()
        val y = through(effect, x)
        fun end(a: FloatArray) = rms(a.copyOfRange(SAMPLE_RATE, a.size))
        return db(end(y) / end(x))
    }

    @Test
    fun `peq changes its own frequency and leaves far ones alone`() {
        assertEquals(12.0, change(PeqBand(250.0, 12.0, 1.0), 250.0), 0.1)
        assertEquals(-12.0, change(PeqBand(3000.0, -12.0, 1.0), 3000.0), 0.1)
        assertEquals(0.0, change(PeqBand(250.0, 12.0, 1.0), 8000.0), 0.3)
    }

    @Test
    fun `gate passes loud sound and mutes quiet sound`() {
        assertEquals(0.0, change(Gate(-15.0), 500.0), 0.1)
        assertEquals(-40.0, change(Gate(-15.0), 500.0, levelDb = -26.0), 1.0)
    }

    @Test
    fun `compressor brings loud and soft together`() {
        val loud = change(Compressor(-12.0, 3.0, 5.0), 500.0)
        val soft = change(Compressor(-12.0, 3.0, 5.0), 500.0, levelDb = -16.0)
        assertEquals(5.0 - 8.0, loud, 0.3)
        assertEquals(5.0, soft, 0.3)
    }

    @Test
    fun `every lesson starts plain and its other demos change the sound`() {
        for (lesson in Lesson.entries) {
            assertNull("$lesson", lesson.demos.first().effect)
            for (demo in lesson.demos.drop(1)) {
                val dry = play(LoudAndSoft(Singer(Voice.WOMAN, 210.0, true)), 6.0)
                // Leave gaps, as between phrases, with only the room to hear.
                for (i in dry.indices) if (i / (SAMPLE_RATE / 2) % 2 == 1) dry[i] = 0f
                RoomNoise().mixInto(dry, dry.size, 1f)
                val wet = through(demo.effect!!(), dry)
                assertTrue("${demo.label}", rms(FloatArray(dry.size) { wet[it] - dry[it] }) > 0.002)
                assertTrue("${demo.label} level", abs(db(rms(wet) / rms(dry))) < 12)
            }
        }
    }

    @Test
    fun `labels`() {
        assertEquals("A4", noteName(440.0))
        assertEquals("C4", noteName(261.6))
        assertEquals(2500.0, nearestGeqBand(2600.0), 0.0)
        assertEquals("2.5 kHz", formatHz(2500.0))
        assertEquals("31.5 Hz", formatHz(31.5))
    }
}
