package dev.auspix.speaker

import android.content.Context
import android.media.MediaMetadata
import android.media.session.MediaSession
import android.media.session.PlaybackState
import android.os.Handler
import android.os.Looper

class MediaSessionBridge(
    context: Context,
    private val onCommand: (cmd: Int, arg: Long) -> Unit
) {
    private val session: MediaSession = MediaSession(context, "AuspixMediaSession").apply {
        setCallback(object : MediaSession.Callback() {
            override fun onPlay() {
                onCommand(AuspixProtocol.MEDIA_CMD_PLAY, 0L)
            }

            override fun onPause() {
                onCommand(AuspixProtocol.MEDIA_CMD_PAUSE, 0L)
            }

            override fun onSeekTo(pos: Long) {
                onCommand(AuspixProtocol.MEDIA_CMD_SEEK_ABSOLUTE, pos.coerceAtLeast(0L) * 1000L)
            }

            override fun onFastForward() {
                onCommand(AuspixProtocol.MEDIA_CMD_SEEK_RELATIVE, 10_000_000L)
            }

            override fun onRewind() {
                onCommand(AuspixProtocol.MEDIA_CMD_SEEK_RELATIVE, -10_000_000L)
            }

            override fun onSkipToNext() {
                onCommand(AuspixProtocol.MEDIA_CMD_NEXT, 0L)
            }

            override fun onSkipToPrevious() {
                onCommand(AuspixProtocol.MEDIA_CMD_PREVIOUS, 0L)
            }
        }, Handler(Looper.getMainLooper()))
        isActive = true
    }

    val token: MediaSession.Token
        get() = session.sessionToken

    fun update(state: RemoteMediaState, clientLabel: String, showSeek: Boolean) {
        val title = state.title.ifBlank {
            if (state.hasPlayer && state.playerName.isNotBlank()) state.playerName else "PC Audio ($clientLabel)"
        }
        val artist = state.artist.ifBlank {
            if (state.playerName.isNotBlank() && state.playerName != title) {
                "${state.playerName} · $clientLabel"
            } else {
                clientLabel
            }
        }

        val metadata = MediaMetadata.Builder()
            .putString(MediaMetadata.METADATA_KEY_TITLE, title)
            .putString(MediaMetadata.METADATA_KEY_ARTIST, artist)
            .putString(MediaMetadata.METADATA_KEY_ALBUM, state.playerName)
            .apply {
                if (showSeek && state.canSeek && state.durationMs > 0L) {
                    putLong(MediaMetadata.METADATA_KEY_DURATION, state.durationMs)
                }
            }
            .build()
        session.setMetadata(metadata)

        var actions = 0L
        if (state.hasPlayer) {
            if (state.canPlay || state.canPause) {
                actions = actions or PlaybackState.ACTION_PLAY_PAUSE or PlaybackState.ACTION_PLAY or PlaybackState.ACTION_PAUSE
            }
            if (showSeek && state.canSeek) {
                actions = actions or PlaybackState.ACTION_SEEK_TO or PlaybackState.ACTION_FAST_FORWARD or PlaybackState.ACTION_REWIND
            }
            if (state.canNext) {
                actions = actions or PlaybackState.ACTION_SKIP_TO_NEXT
            }
            if (state.canPrev) {
                actions = actions or PlaybackState.ACTION_SKIP_TO_PREVIOUS
            }
        }

        val pbState = when {
            !state.hasPlayer -> PlaybackState.STATE_PLAYING
            state.playbackState == MediaPlaybackState.PLAYING -> PlaybackState.STATE_PLAYING
            state.playbackState == MediaPlaybackState.PAUSED -> PlaybackState.STATE_PAUSED
            state.playbackState == MediaPlaybackState.STOPPED -> PlaybackState.STATE_STOPPED
            else -> PlaybackState.STATE_NONE
        }
        val speed = if (pbState == PlaybackState.STATE_PLAYING) {
            (state.rateMilli / 1000f).coerceAtLeast(0.1f)
        } else {
            0f
        }
        val posMs = if (showSeek && state.canSeek && state.durationMs > 0L) {
            state.estimatedPositionMs()
        } else {
            PlaybackState.PLAYBACK_POSITION_UNKNOWN
        }

        val playbackState = PlaybackState.Builder()
            .setActions(actions)
            .setState(pbState, posMs, speed)
            .build()
        session.setPlaybackState(playbackState)
    }

    fun release() {
        try {
            session.isActive = false
            session.release()
        } catch (_: Exception) {
        }
    }
}
