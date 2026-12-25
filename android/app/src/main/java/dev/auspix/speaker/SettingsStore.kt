package dev.auspix.speaker

import android.content.Context

class SettingsStore(context: Context) {

    private val prefs = context.applicationContext.getSharedPreferences("auspix_settings", Context.MODE_PRIVATE)

    companion object {
        private const val KEY_LOW_LATENCY = "audio_low_latency"
        private const val KEY_LOUDSPEAKER_BOTH = "loudspeaker_both_mode"
        private const val KEY_SHOW_SEEK = "show_seek_controls"
    }

    var lowLatencyMode: Boolean
        @Synchronized get() = prefs.getBoolean(KEY_LOW_LATENCY, false)
        @Synchronized set(value) {
            prefs.edit().putBoolean(KEY_LOW_LATENCY, value).apply()
        }

    var loudspeakerInBothMode: Boolean
        @Synchronized get() = prefs.getBoolean(KEY_LOUDSPEAKER_BOTH, false)
        @Synchronized set(value) {
            prefs.edit().putBoolean(KEY_LOUDSPEAKER_BOTH, value).apply()
        }

    var showSeekControls: Boolean
        @Synchronized get() = prefs.getBoolean(KEY_SHOW_SEEK, true)
        @Synchronized set(value) {
            prefs.edit().putBoolean(KEY_SHOW_SEEK, value).apply()
        }
}
