package io.github.servertooling.voicesimulator

import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
import io.github.servertooling.voicesimulator.engine.Mixer
import io.github.servertooling.voicesimulator.engine.SAMPLE_RATE
import io.github.servertooling.voicesimulator.engine.Scene

val MEDIA_AUDIO: AudioAttributes = AudioAttributes.Builder()
    .setUsage(AudioAttributes.USAGE_MEDIA)
    .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
    .build()

/** Sends the [mixer] to the phone's current output, on a thread that lives only while playing. */
class Player {
    val mixer = Mixer()
    private val lock = Any()
    private var playing = false
    private var threadAlive = false

    fun play(scene: Scene) {
        mixer.play(scene)
        synchronized(lock) {
            playing = true
            if (threadAlive) return
            threadAlive = true
            Thread(::run, "audio").apply { priority = Thread.MAX_PRIORITY }.start()
        }
    }

    fun stop() {
        mixer.play(Scene.SILENCE)
        synchronized(lock) { playing = false }
    }

    private fun run() {
        val format = AudioFormat.Builder()
            .setEncoding(AudioFormat.ENCODING_PCM_FLOAT)
            .setSampleRate(SAMPLE_RATE)
            .setChannelMask(AudioFormat.CHANNEL_OUT_MONO)
            .build()
        val smallest = AudioTrack.getMinBufferSize(
            SAMPLE_RATE, AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_FLOAT,
        )
        val track = AudioTrack.Builder()
            .setAudioAttributes(MEDIA_AUDIO)
            .setAudioFormat(format)
            .setBufferSizeInBytes(maxOf(smallest * 2, BLOCK * 4 * 4))
            .build()
        val block = FloatArray(BLOCK)
        var tail = TAIL_BLOCKS
        track.play()
        while (true) {
            mixer.render(block)
            if (track.write(block, 0, BLOCK, AudioTrack.WRITE_BLOCKING) < 0) tail = 0
            synchronized(lock) {
                // After Stop, keep going briefly so the fade-out is heard and not a click.
                if (playing && tail > 0) tail = TAIL_BLOCKS else tail--
                if (tail < 0) threadAlive = false
            }
            if (tail < 0) break
        }
        track.stop()
        track.release()
    }

    private companion object {
        const val BLOCK = 480
        const val TAIL_BLOCKS = 6
    }
}
