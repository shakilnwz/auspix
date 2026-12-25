package dev.auspix.speaker

import android.os.SystemClock
import java.nio.ByteBuffer
import java.nio.ByteOrder

enum class MediaPlaybackState(val wireValue: Int) {
    NONE(0),
    STOPPED(1),
    PAUSED(2),
    PLAYING(3);

    companion object {
        fun fromWire(value: Int): MediaPlaybackState {
            return entries.firstOrNull { it.wireValue == value } ?: NONE
        }
    }
}

data class RemoteMediaState(
    val hasPlayer: Boolean = false,
    val canPlay: Boolean = false,
    val canPause: Boolean = false,
    val canSeek: Boolean = false,
    val canNext: Boolean = false,
    val canPrev: Boolean = false,
    val playbackState: MediaPlaybackState = MediaPlaybackState.NONE,
    val positionUs: Long = 0L,
    val durationUs: Long = 0L,
    val rateMilli: Int = 1000,
    val title: String = "",
    val artist: String = "",
    val playerName: String = "",
    val receivedElapsedMs: Long = SystemClock.elapsedRealtime()
) {
    val isPlaying: Boolean
        get() = playbackState == MediaPlaybackState.PLAYING

    val durationMs: Long
        get() = (durationUs / 1000L).coerceAtLeast(0L)

    fun estimatedPositionMs(nowElapsedMs: Long = SystemClock.elapsedRealtime()): Long {
        val baseMs = (positionUs / 1000L).coerceAtLeast(0L)
        if (!isPlaying) {
            return if (durationMs > 0L) baseMs.coerceIn(0L, durationMs) else baseMs
        }
        val deltaMs = (nowElapsedMs - receivedElapsedMs).coerceAtLeast(0L)
        val scaledDelta = (deltaMs * rateMilli.coerceAtLeast(100)) / 1000L
        val pos = baseMs + scaledDelta
        return if (durationMs > 0L) pos.coerceIn(0L, durationMs) else pos
    }
}

object AuspixProtocol {
    const val HEADER_SIZE = 16
    const val PROTOCOL_VERSION = 4
    const val MAX_IDENTITY_LEN = 64

    const val FLAG_SPEAKER = 0x01
    const val FLAG_MIC = 0x02
    const val FLAG_CONTROL = 0x04

    const val FRAME_HEADER_SIZE = 5
    const val MAX_FRAME_PAYLOAD = 65536

    const val FRAME_AUDIO_SPEAKER = 0x01
    const val FRAME_AUDIO_MIC = 0x02
    const val FRAME_MEDIA_STATE = 0x10
    const val FRAME_MEDIA_CMD = 0x11

    const val MEDIA_FLAG_HAS_PLAYER = 1 shl 0
    const val MEDIA_FLAG_CAN_PLAY = 1 shl 1
    const val MEDIA_FLAG_CAN_PAUSE = 1 shl 2
    const val MEDIA_FLAG_CAN_SEEK = 1 shl 3
    const val MEDIA_FLAG_CAN_NEXT = 1 shl 4
    const val MEDIA_FLAG_CAN_PREV = 1 shl 5

    const val MEDIA_CMD_PLAY_PAUSE = 1
    const val MEDIA_CMD_PLAY = 2
    const val MEDIA_CMD_PAUSE = 3
    const val MEDIA_CMD_SEEK_ABSOLUTE = 4
    const val MEDIA_CMD_SEEK_RELATIVE = 5
    const val MEDIA_CMD_NEXT = 6
    const val MEDIA_CMD_PREVIOUS = 7
    const val MEDIA_CMD_REQUEST_SYNC = 8

    private const val MEDIA_STATE_FIXED_SIZE = 22
    private const val MEDIA_CMD_PAYLOAD_SIZE = 9
    private const val MAX_MEDIA_STRING_BYTES = 256

    fun putFrameHeader(dst: ByteArray, frameType: Int, payloadLen: Int) {
        dst[0] = frameType.toByte()
        dst[1] = ((payloadLen ushr 24) and 0xFF).toByte()
        dst[2] = ((payloadLen ushr 16) and 0xFF).toByte()
        dst[3] = ((payloadLen ushr 8) and 0xFF).toByte()
        dst[4] = (payloadLen and 0xFF).toByte()
    }

    fun encodeMediaCommandFrame(cmd: Int, arg: Long = 0L): ByteArray {
        val out = ByteArray(FRAME_HEADER_SIZE + MEDIA_CMD_PAYLOAD_SIZE)
        putFrameHeader(out, FRAME_MEDIA_CMD, MEDIA_CMD_PAYLOAD_SIZE)
        out[5] = cmd.toByte()
        ByteBuffer.wrap(out, 6, 8).order(ByteOrder.BIG_ENDIAN).putLong(arg)
        return out
    }

    fun decodeMediaState(buf: ByteArray, len: Int): RemoteMediaState? {
        if (len < MEDIA_STATE_FIXED_SIZE + 6 || len > buf.size) return null
        val bb = ByteBuffer.wrap(buf, 0, len).order(ByteOrder.BIG_ENDIAN)
        val flags = bb.get().toInt() and 0xFF
        val playback = MediaPlaybackState.fromWire(bb.get().toInt() and 0xFF)
        val posUs = bb.long.coerceAtLeast(0L)
        val durUs = bb.long.coerceAtLeast(0L)
        val rateMilli = bb.int.let { if (it <= 0) 1000 else it }

        fun readStr(): String? {
            if (bb.remaining() < 2) return null
            val n = bb.short.toInt() and 0xFFFF
            if (n > MAX_MEDIA_STRING_BYTES || bb.remaining() < n) return null
            val strBytes = ByteArray(n)
            bb.get(strBytes)
            return String(strBytes, Charsets.UTF_8)
        }

        val title = readStr() ?: return null
        val artist = readStr() ?: return null
        val player = readStr() ?: return null

        return RemoteMediaState(
            hasPlayer = (flags and MEDIA_FLAG_HAS_PLAYER) != 0,
            canPlay = (flags and MEDIA_FLAG_CAN_PLAY) != 0,
            canPause = (flags and MEDIA_FLAG_CAN_PAUSE) != 0,
            canSeek = (flags and MEDIA_FLAG_CAN_SEEK) != 0,
            canNext = (flags and MEDIA_FLAG_CAN_NEXT) != 0,
            canPrev = (flags and MEDIA_FLAG_CAN_PREV) != 0,
            playbackState = playback,
            positionUs = posUs,
            durationUs = durUs,
            rateMilli = rateMilli,
            title = title,
            artist = artist,
            playerName = player,
            receivedElapsedMs = SystemClock.elapsedRealtime()
        )
    }
}
