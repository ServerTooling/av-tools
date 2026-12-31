package io.github.servertooling.voicesimulator.engine

/** One setting to listen to in a lesson. [effect] is null when the sound is left alone. */
class Demo(val label: String, val hear: String, val effect: (() -> Effect)? = null)

/**
 * Teaches one control. The demos are heard on the phone; [steps] are then done on the mixer while
 * the first demo, which has no effect, plays into the microphone.
 */
enum class Lesson(
    val title: String,
    val summary: String,
    val demos: List<Demo>,
    val steps: List<String>,
    val roomNoise: Boolean = false,
    val loudAndSoft: Boolean = false,
) {
    GAIN(
        "Gain",
        "Gain sets how strong the mic signal is as it enters the mixer. Set it first, because " +
            "the gate and compressor react to it.",
        listOf(
            Demo("Just right", "The voice is clean, with no hiss and no crackle."),
            Demo("Too low", "The channel is turned up later to make up for it, so hiss comes up too.") { TooLittleGain() },
            Demo("Too high", "Loud parts are cut off and sound rough. No other control can repair this.") { TooMuchGain() },
        ),
        listOf(
            "Play the voice at Loud, with the mic where a singer would hold it.",
            "Turn Gain up until the channel's 0 light comes on for most words.",
            "If the Pk light flashes, turn Gain down until it stops.",
        ),
    ),
    GATE(
        "Gate",
        "A gate mutes the mic when it gets quieter than the level you choose. It cuts room noise " +
            "between words.",
        listOf(
            Demo("No gate", "You hear the room between phrases."),
            Demo("Good", "The room goes quiet between phrases and the words are whole.") { Gate(-15.0) },
            Demo("Too high", "The ends of words and soft sounds are chopped off.") { Gate(4.0) },
        ),
        listOf(
            "Switch the channel's Gate on and set Depth to about 20 dB.",
            "Raise Threshold until the room goes quiet between phrases.",
            "Set the volume here to Soft. If words get chopped, lower Threshold.",
        ),
        roomNoise = true,
    ),
    PEQ(
        "PEQ",
        "The parametric EQ is four tone controls. For each one you choose a frequency, how wide " +
            "an area it affects, and how much to raise or lower it.",
        listOf(
            Demo("Flat", "The voice with nothing changed."),
            Demo("250 Hz up", "Muddy and boxy, like talking into a bucket.") { PeqBand(250.0, 12.0, 1.0) },
            Demo("250 Hz down", "Thinner and lighter. A small cut here often clears up a voice.") { PeqBand(250.0, -12.0, 1.0) },
            Demo("3 kHz up", "Words jump out, but it can turn harsh.") { PeqBand(3000.0, 12.0, 1.0) },
            Demo("3 kHz down", "Dull and far away. Words are harder to follow.") { PeqBand(3000.0, -12.0, 1.0) },
        ),
        listOf(
            "Switch PEQ on. On the LM band, raise the gain to about +10 dB.",
            "Sweep its frequency slowly from 100 Hz to 1 kHz. Stop where the voice sounds worst.",
            "Now lower that band to about -4 dB. Switch PEQ off and on to compare.",
            "Do the same with the HM band between 1 kHz and 6 kHz.",
        ),
    ),
    COMPRESSOR(
        "Compressor",
        "A compressor turns loud moments down automatically, so shouting and soft speech end up " +
            "closer in volume.",
        listOf(
            Demo("Off", "The voice swings between loud and soft."),
            Demo("Gentle", "Loud and soft are closer together and it still sounds natural.") { Compressor(-12.0, 3.0, 5.0) },
            Demo("Too much", "Everything is the same volume. It sounds squashed.") { Compressor(-24.0, 12.0, 15.0) },
        ),
        listOf(
            "Switch the channel's Compressor on and set Ratio to 3:1.",
            "Lower Threshold until the loud parts are turned down a few dB on its meter.",
            "Raise the compressor's Gain a little to bring the whole voice back up.",
        ),
        loudAndSoft = true,
    ),
}
