package dev.auspix.speaker

import android.content.Context
import java.security.SecureRandom
import java.util.Locale

class PairingStore(context: Context) {

    private val prefs = context.applicationContext.getSharedPreferences("auspix_security", Context.MODE_PRIVATE)
    private val random = SecureRandom()

    companion object {
        private const val KEY_PIN = "wifi_pin"
        private const val KEY_TRUSTED_IDS = "trusted_client_ids"
    }

    @Synchronized
    fun getOrCreatePin(): String {
        val existing = prefs.getString(KEY_PIN, null)
        if (existing != null && existing.length == 6 && existing.all { it in '0'..'9' }) {
            return existing
        }
        return rotatePin()
    }

    @Synchronized
    fun rotatePin(): String {
        val pin = String.format(Locale.US, "%06d", random.nextInt(1_000_000))
        prefs.edit().putString(KEY_PIN, pin).apply()
        return pin
    }

    @Synchronized
    fun isTrusted(clientId: String): Boolean {
        if (clientId.isEmpty()) return false
        val set = prefs.getStringSet(KEY_TRUSTED_IDS, null) ?: return false
        return set.contains(clientId)
    }

    @Synchronized
    fun trustClient(clientId: String, @Suppress("UNUSED_PARAMETER") clientName: String) {
        if (clientId.isEmpty()) return
        val existing = prefs.getStringSet(KEY_TRUSTED_IDS, null)
        val updated = if (existing != null) HashSet(existing) else HashSet()
        updated.add(clientId)
        prefs.edit().putStringSet(KEY_TRUSTED_IDS, updated).apply()
    }

    @Synchronized
    fun trustedCount(): Int {
        return prefs.getStringSet(KEY_TRUSTED_IDS, null)?.size ?: 0
    }

    @Synchronized
    fun clearTrustedClients() {
        prefs.edit().remove(KEY_TRUSTED_IDS).apply()
    }
}
