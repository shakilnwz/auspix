package dev.auspix.speaker

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.graphics.drawable.Icon
import android.media.AudioAttributes
import android.media.AudioDeviceInfo
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.AudioTrack
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
import android.media.audiofx.AudioEffect
import android.media.audiofx.NoiseSuppressor
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.Process
import android.util.Log
import java.io.DataInputStream
import java.io.EOFException
import java.io.OutputStream
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArraySet
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import java.util.concurrent.locks.ReentrantLock
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import kotlin.concurrent.thread
import kotlin.concurrent.withLock
import kotlin.math.max

sealed class SpeakerState {
    data object Stopped : SpeakerState()
    data object Waiting : SpeakerState()
    data class Connected(
        val clientLabel: String,
        val sampleRate: Int,
        val speakerEnabled: Boolean,
        val micEnabled: Boolean,
        val lowLatency: Boolean,
        val loudspeakerOn: Boolean
    ) : SpeakerState()
    data class Error(val message: String) : SpeakerState()
}

data class PendingApproval(
    val requestId: String,
    val clientId: String,
    val clientName: String,
    val remoteIp: String,
    val speakerEnabled: Boolean,
    val micEnabled: Boolean
)

class SpeakerService : Service() {

    private class ApprovalRequest(
        val info: PendingApproval,
        val latch: CountDownLatch = CountDownLatch(1),
        val decision: AtomicReference<Boolean?> = AtomicReference(null)
    )

    companion object {
        const val ACTION_START = "dev.auspix.speaker.START"
        const val ACTION_STOP = "dev.auspix.speaker.STOP"
        const val ACTION_APPROVE = "dev.auspix.speaker.APPROVE"
        const val ACTION_DENY = "dev.auspix.speaker.DENY"
        const val ACTION_MEDIA_PLAY_PAUSE = "dev.auspix.speaker.MEDIA_PLAY_PAUSE"
        const val ACTION_MEDIA_NEXT = "dev.auspix.speaker.MEDIA_NEXT"
        const val ACTION_MEDIA_PREV = "dev.auspix.speaker.MEDIA_PREV"
        const val EXTRA_REQUEST_ID = "request_id"
        const val DEFAULT_PORT = 48210
        const val APPROVAL_NOTIFICATION_ID = 102

        private const val CHANNEL_ID = "auspix_speaker"
        private const val APPROVAL_CHANNEL_ID = "auspix_approval"
        private const val NOTIFICATION_ID = 101

        private const val AUTH_NONE: Byte = 0x00
        private const val AUTH_PIN_REQUIRED: Byte = 0x01
        private const val NONCE_SIZE = 16
        private const val AUTH_MAC_SIZE = 32

        private const val ACK_OK: Byte = 0x00
        private const val ACK_MIC_PERMISSION_DENIED: Byte = 0x01
        private const val ACK_AUDIO_INIT_FAILED: Byte = 0x02
        private const val ACK_INVALID_PIN: Byte = 0x03
        private const val ACK_APPROVAL_PENDING: Byte = 0x04
        private const val ACK_REJECTED: Byte = 0x05
        private const val ACK_APPROVAL_TIMEOUT: Byte = 0x06

        private const val MIC_CHUNK_BYTES = 960
        private const val TCP_AUDIO_BUF_BYTES = 16384
        private const val DSCP_EF = 0xB8
        private const val APPROVAL_TIMEOUT_MS = 30_000L
        private const val MAX_CONCURRENT_HANDSHAKES = 4

        private val mainHandler = Handler(Looper.getMainLooper())
        private val listeners = CopyOnWriteArraySet<(SpeakerState) -> Unit>()
        private val approvalListeners = CopyOnWriteArraySet<(PendingApproval?) -> Unit>()
        private val mediaListeners = CopyOnWriteArraySet<(RemoteMediaState) -> Unit>()
        private val pendingRequests = ConcurrentHashMap<String, ApprovalRequest>()
        private val instanceRef = AtomicReference<SpeakerService?>(null)

        @Volatile
        var currentState: SpeakerState = SpeakerState.Stopped
            private set

        @Volatile
        var currentPending: PendingApproval? = null
            private set

        @Volatile
        var currentMediaState: RemoteMediaState = RemoteMediaState()
            private set

        @Volatile
        var activeAudioSessionId: Int = 0
            private set

        fun addListener(listener: (SpeakerState) -> Unit) {
            listeners.add(listener)
            listener(currentState)
        }

        fun removeListener(listener: (SpeakerState) -> Unit) {
            listeners.remove(listener)
        }

        fun addApprovalListener(listener: (PendingApproval?) -> Unit) {
            approvalListeners.add(listener)
            listener(currentPending)
        }

        fun removeApprovalListener(listener: (PendingApproval?) -> Unit) {
            approvalListeners.remove(listener)
        }

        fun addMediaListener(listener: (RemoteMediaState) -> Unit) {
            mediaListeners.add(listener)
            listener(currentMediaState)
        }

        fun removeMediaListener(listener: (RemoteMediaState) -> Unit) {
            mediaListeners.remove(listener)
        }

        fun resolveApproval(requestId: String, allow: Boolean) {
            val req = pendingRequests[requestId] ?: return
            req.decision.compareAndSet(null, allow)
            req.latch.countDown()
            if (currentPending?.requestId == requestId) {
                publishPending(null)
            }
        }

        fun sendMediaCommand(cmd: Int, arg: Long = 0L) {
            instanceRef.get()?.enqueueMediaCommand(cmd, arg)
        }

        fun setLoudspeakerEnabled(enabled: Boolean) {
            instanceRef.get()?.updateLoudspeakerLive(enabled)
        }

        fun onSettingsChanged() {
            instanceRef.get()?.refreshMediaSessionDisplay()
        }

        private fun publishState(newState: SpeakerState) {
            currentState = newState
            mainHandler.post {
                for (listener in listeners) {
                    listener(newState)
                }
            }
        }

        private fun publishPending(pending: PendingApproval?) {
            currentPending = pending
            mainHandler.post {
                for (listener in approvalListeners) {
                    listener(pending)
                }
            }
        }

        private fun publishMediaState(state: RemoteMediaState) {
            currentMediaState = state
            mainHandler.post {
                for (listener in mediaListeners) {
                    listener(state)
                }
            }
        }
    }

    @Volatile
    private var running = false
    private var serverSocket: ServerSocket? = null
    private val socketLock = Any()
    private val approvalSerializeLock = Any()
    private val handshakeSlots = Semaphore(MAX_CONCURRENT_HANDSHAKES)
    private var activeClient: Socket? = null
    private var activeOutput: OutputStream? = null
    private val activeWriteLock = ReentrantLock()
    private var acceptThread: Thread? = null
    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var nsdManager: NsdManager? = null
    private var registrationListener: NsdManager.RegistrationListener? = null
    private lateinit var pairingStore: PairingStore
    private lateinit var settingsStore: SettingsStore
    private val secureRandom = SecureRandom()
    private val controlExecutor = Executors.newSingleThreadExecutor { r ->
        Thread(r, "auspix-control").apply { isDaemon = true }
    }

    @Volatile
    private var mediaSessionBridge: MediaSessionBridge? = null

    @Volatile
    private var activeInBothMode: Boolean = false

    private var noisyReceiverRegistered = false
    private val becomingNoisyReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context?, intent: Intent?) {
            if (intent?.action == AudioManager.ACTION_AUDIO_BECOMING_NOISY) {
                if (currentMediaState.isPlaying) {
                    enqueueMediaCommand(AuspixProtocol.MEDIA_CMD_PAUSE, 0L)
                }
            }
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        instanceRef.set(this)
        pairingStore = PairingStore(this)
        settingsStore = SettingsStore(this)
        pairingStore.getOrCreatePin()
        createNotificationChannels()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopSelf()
                return START_NOT_STICKY
            }
            ACTION_APPROVE, ACTION_DENY -> {
                val reqId = intent.getStringExtra(EXTRA_REQUEST_ID) ?: ""
                resolveApproval(reqId, intent.action == ACTION_APPROVE)
                cancelApprovalNotification()
                return if (running) START_STICKY else START_NOT_STICKY
            }
            ACTION_MEDIA_PLAY_PAUSE -> {
                enqueueMediaCommand(AuspixProtocol.MEDIA_CMD_PLAY_PAUSE, 0L)
                return if (running) START_STICKY else START_NOT_STICKY
            }
            ACTION_MEDIA_NEXT -> {
                enqueueMediaCommand(AuspixProtocol.MEDIA_CMD_NEXT, 0L)
                return if (running) START_STICKY else START_NOT_STICKY
            }
            ACTION_MEDIA_PREV -> {
                enqueueMediaCommand(AuspixProtocol.MEDIA_CMD_PREVIOUS, 0L)
                return if (running) START_STICKY else START_NOT_STICKY
            }
        }

        val notifText = when (val st = currentState) {
            is SpeakerState.Connected -> activeNotificationText(st.clientLabel, st.speakerEnabled, st.micEnabled)
            else -> "Waiting for PC on port $DEFAULT_PORT"
        }
        startForegroundWithNotification(notifText)

        if (!running) {
            running = true
            registerNsdService()
            publishState(SpeakerState.Waiting)
            startServerLoop()
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running = false
        instanceRef.compareAndSet(this, null)
        for ((id, req) in pendingRequests) {
            req.decision.compareAndSet(null, false)
            req.latch.countDown()
            pendingRequests.remove(id)
        }
        publishPending(null)
        publishMediaState(RemoteMediaState())
        cancelApprovalNotification()
        unregisterNoisyReceiver()
        releaseMediaSession()
        unregisterNsdService()
        closeActiveClient()
        try {
            serverSocket?.close()
        } catch (_: Exception) {
        }
        serverSocket = null
        releaseStreamingLocks()
        controlExecutor.shutdownNow()
        activeAudioSessionId = 0
        publishState(SpeakerState.Stopped)
        super.onDestroy()
    }

    private fun routeLabel(speaker: Boolean, mic: Boolean): String {
        return when {
            speaker && mic -> "Speaker + Mic"
            mic -> "Mic"
            else -> "Speaker"
        }
    }

    private fun activeNotificationText(label: String, speaker: Boolean, mic: Boolean): String {
        return "${routeLabel(speaker, mic)} active ($label)"
    }

    private fun hasMicPermission(): Boolean {
        return checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
    }

    private fun createNotificationChannels() {
        val manager = getSystemService(NotificationManager::class.java)
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.notification_channel_name),
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            setShowBadge(false)
        }
        manager.createNotificationChannel(channel)

        val approvalChannel = NotificationChannel(
            APPROVAL_CHANNEL_ID,
            getString(R.string.approval_channel_name),
            NotificationManager.IMPORTANCE_HIGH
        ).apply {
            setShowBadge(true)
        }
        manager.createNotificationChannel(approvalChannel)
    }

    private fun servicePendingIntent(action: String, requestCode: Int): PendingIntent {
        val intent = Intent(this, SpeakerService::class.java).apply { this.action = action }
        return PendingIntent.getService(
            this,
            requestCode,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
    }

    private fun buildNotification(text: String): Notification {
        val openIntent = Intent(this, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val openPending = PendingIntent.getActivity(
            this,
            0,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )
        val stopPending = servicePendingIntent(ACTION_STOP, 1)

        val state = currentState
        val media = currentMediaState
        val bridge = mediaSessionBridge

        val builder = Notification.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_notification)
            .setOngoing(true)
            .setContentIntent(openPending)

        if (state is SpeakerState.Connected && bridge != null) {
            val title = media.title.ifBlank { getString(R.string.app_name) }
            val subtitle = when {
                media.artist.isNotBlank() && media.playerName.isNotBlank() -> "${media.artist} · ${media.playerName}"
                media.artist.isNotBlank() -> media.artist
                media.playerName.isNotBlank() -> "${media.playerName} · $text"
                else -> text
            }
            builder.setContentTitle(title)
            builder.setContentText(subtitle)

            val compactIndices = mutableListOf<Int>()
            var actionIdx = 0

            if (media.hasPlayer && media.canPrev) {
                builder.addAction(
                    Notification.Action.Builder(
                        Icon.createWithResource(this, android.R.drawable.ic_media_previous),
                        "Previous",
                        servicePendingIntent(ACTION_MEDIA_PREV, 20)
                    ).build()
                )
                compactIndices.add(actionIdx)
                actionIdx++
            }
            if (media.hasPlayer && (media.canPlay || media.canPause)) {
                val icon = if (media.isPlaying) android.R.drawable.ic_media_pause else android.R.drawable.ic_media_play
                val label = if (media.isPlaying) "Pause" else "Play"
                builder.addAction(
                    Notification.Action.Builder(
                        Icon.createWithResource(this, icon),
                        label,
                        servicePendingIntent(ACTION_MEDIA_PLAY_PAUSE, 21)
                    ).build()
                )
                compactIndices.add(actionIdx)
                actionIdx++
            }
            if (media.hasPlayer && media.canNext) {
                builder.addAction(
                    Notification.Action.Builder(
                        Icon.createWithResource(this, android.R.drawable.ic_media_next),
                        "Next",
                        servicePendingIntent(ACTION_MEDIA_NEXT, 22)
                    ).build()
                )
                if (compactIndices.size < 3) {
                    compactIndices.add(actionIdx)
                }
                actionIdx++
            }
            builder.addAction(
                Notification.Action.Builder(
                    Icon.createWithResource(this, android.R.drawable.ic_menu_close_clear_cancel),
                    getString(R.string.stop_action),
                    stopPending
                ).build()
            )
            if (compactIndices.isEmpty()) {
                compactIndices.add(actionIdx)
            }

            val mediaStyle = Notification.MediaStyle()
                .setMediaSession(bridge.token)
                .setShowActionsInCompactView(*compactIndices.take(3).toIntArray())
            builder.style = mediaStyle
        } else {
            builder.setContentTitle(getString(R.string.app_name))
            builder.setContentText(text)
            builder.addAction(
                Notification.Action.Builder(null, getString(R.string.stop_action), stopPending).build()
            )
        }

        return builder.build()
    }

    private fun showApprovalNotification(pending: PendingApproval) {
        try {
            val openIntent = Intent(this, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
            }
            val openPending = PendingIntent.getActivity(
                this,
                2,
                openIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val allowIntent = Intent(this, SpeakerService::class.java).apply {
                action = ACTION_APPROVE
                putExtra(EXTRA_REQUEST_ID, pending.requestId)
            }
            val allowPending = PendingIntent.getService(
                this,
                10,
                allowIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val denyIntent = Intent(this, SpeakerService::class.java).apply {
                action = ACTION_DENY
                putExtra(EXTRA_REQUEST_ID, pending.requestId)
            }
            val denyPending = PendingIntent.getService(
                this,
                11,
                denyIntent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val route = routeLabel(pending.speakerEnabled, pending.micEnabled)
            val body = "${pending.clientName} (${pending.remoteIp}) · $route"
            val notif = Notification.Builder(this, APPROVAL_CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_notification)
                .setContentTitle("Allow PC to connect?")
                .setContentText(body)
                .setCategory(Notification.CATEGORY_CALL)
                .setAutoCancel(true)
                .setContentIntent(openPending)
                .addAction(Notification.Action.Builder(null, "Allow", allowPending).build())
                .addAction(Notification.Action.Builder(null, "Deny", denyPending).build())
                .build()

            val manager = getSystemService(NotificationManager::class.java)
            manager.notify(APPROVAL_NOTIFICATION_ID, notif)
        } catch (_: Exception) {
        }
    }

    private fun cancelApprovalNotification() {
        try {
            val manager = getSystemService(NotificationManager::class.java)
            manager.cancel(APPROVAL_NOTIFICATION_ID)
        } catch (_: Exception) {
        }
    }

    private fun startForegroundWithNotification(text: String) {
        val notification = buildNotification(text)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            var types = ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK
            if (hasMicPermission()) {
                types = types or ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
            }
            startForeground(NOTIFICATION_ID, notification, types)
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(
                NOTIFICATION_ID,
                notification,
                ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK
            )
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun promoteForegroundSync(text: String) {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            if (running) startForegroundWithNotification(text)
            return
        }
        val latch = CountDownLatch(1)
        mainHandler.post {
            try {
                if (running) startForegroundWithNotification(text)
            } finally {
                latch.countDown()
            }
        }
        try {
            latch.await(1_500, TimeUnit.MILLISECONDS)
        } catch (_: InterruptedException) {
        }
    }

    private fun updateNotification(text: String) {
        try {
            val manager = getSystemService(NotificationManager::class.java)
            manager.notify(NOTIFICATION_ID, buildNotification(text))
        } catch (_: Exception) {
        }
    }

    private fun acquireStreamingLocks() {
        try {
            if (wakeLock == null) {
                val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
                wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "auspix:speaker").apply {
                    setReferenceCounted(false)
                }
            }
            wakeLock?.let { if (!it.isHeld) it.acquire() }
        } catch (_: Exception) {
        }

        try {
            if (wifiLock == null) {
                val wm = applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager
                val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                } else {
                    @Suppress("DEPRECATION")
                    WifiManager.WIFI_MODE_FULL_HIGH_PERF
                }
                wifiLock = wm.createWifiLock(mode, "auspix:wifi").apply {
                    setReferenceCounted(false)
                }
            }
            wifiLock?.let { if (!it.isHeld) it.acquire() }
        } catch (_: Exception) {
        }
    }

    private fun releaseStreamingLocks() {
        try {
            wakeLock?.let { if (it.isHeld) it.release() }
        } catch (_: Exception) {
        }
        wakeLock = null

        try {
            wifiLock?.let { if (it.isHeld) it.release() }
        } catch (_: Exception) {
        }
        wifiLock = null
    }

    private fun registerNoisyReceiver() {
        if (noisyReceiverRegistered) return
        try {
            val filter = IntentFilter(AudioManager.ACTION_AUDIO_BECOMING_NOISY)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                registerReceiver(becomingNoisyReceiver, filter, RECEIVER_NOT_EXPORTED)
            } else {
                registerReceiver(becomingNoisyReceiver, filter)
            }
            noisyReceiverRegistered = true
        } catch (_: Exception) {
        }
    }

    private fun unregisterNoisyReceiver() {
        if (!noisyReceiverRegistered) return
        noisyReceiverRegistered = false
        try {
            unregisterReceiver(becomingNoisyReceiver)
        } catch (_: Exception) {
        }
    }

    private fun initMediaSession(clientLabel: String) {
        releaseMediaSession()
        val bridge = MediaSessionBridge(this) { cmd, arg ->
            enqueueMediaCommand(cmd, arg)
        }
        bridge.update(currentMediaState, clientLabel, settingsStore.showSeekControls)
        mediaSessionBridge = bridge
    }

    private fun releaseMediaSession() {
        val bridge = mediaSessionBridge
        mediaSessionBridge = null
        bridge?.release()
    }

    private fun refreshMediaSessionDisplay() {
        val st = currentState
        if (st is SpeakerState.Connected) {
            mediaSessionBridge?.update(currentMediaState, st.clientLabel, settingsStore.showSeekControls)
            updateNotification(activeNotificationText(st.clientLabel, st.speakerEnabled, st.micEnabled))
        }
    }

    private fun applyCommunicationRoute(audioManager: AudioManager, loudspeakerOn: Boolean) {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                if (loudspeakerOn) {
                    val speaker = audioManager.availableCommunicationDevices
                        .firstOrNull { it.type == AudioDeviceInfo.TYPE_BUILTIN_SPEAKER }
                    if (speaker != null) {
                        audioManager.setCommunicationDevice(speaker)
                    }
                } else {
                    audioManager.clearCommunicationDevice()
                }
            } else {
                @Suppress("DEPRECATION")
                audioManager.isSpeakerphoneOn = loudspeakerOn
            }
        } catch (_: Exception) {
        }
    }

    private fun updateLoudspeakerLive(enabled: Boolean) {
        settingsStore.loudspeakerInBothMode = enabled
        if (activeInBothMode) {
            val audioManager = getSystemService(Context.AUDIO_SERVICE) as AudioManager
            applyCommunicationRoute(audioManager, enabled)
            val st = currentState
            if (st is SpeakerState.Connected) {
                publishState(st.copy(loudspeakerOn = enabled))
            }
        }
    }

    private fun broadcastAudioEffectSession(open: Boolean, audioSessionId: Int) {
        if (audioSessionId == AudioManager.ERROR || audioSessionId == 0) return
        try {
            val action = if (open) {
                AudioEffect.ACTION_OPEN_AUDIO_EFFECT_CONTROL_SESSION
            } else {
                AudioEffect.ACTION_CLOSE_AUDIO_EFFECT_CONTROL_SESSION
            }
            val intent = Intent(action).apply {
                putExtra(AudioEffect.EXTRA_AUDIO_SESSION, audioSessionId)
                putExtra(AudioEffect.EXTRA_PACKAGE_NAME, packageName)
                putExtra(AudioEffect.EXTRA_CONTENT_TYPE, AudioEffect.CONTENT_TYPE_MUSIC)
            }
            sendBroadcast(intent)
        } catch (_: Exception) {
        }
    }

    private fun enqueueMediaCommand(cmd: Int, arg: Long) {
        val frame = AuspixProtocol.encodeMediaCommandFrame(cmd, arg)
        try {
            controlExecutor.execute {
                val out = synchronized(socketLock) { activeOutput } ?: return@execute
                activeWriteLock.withLock {
                    try {
                        out.write(frame)
                        out.flush()
                    } catch (_: Exception) {
                    }
                }
            }
        } catch (_: Exception) {
        }
    }

    private fun registerNsdService() {
        try {
            val mgr = getSystemService(Context.NSD_SERVICE) as NsdManager
            nsdManager = mgr
            val info = NsdServiceInfo().apply {
                serviceName = "Auspix-${Build.MODEL}"
                serviceType = "_auspix._tcp."
                port = DEFAULT_PORT
            }
            val listener = object : NsdManager.RegistrationListener {
                override fun onServiceRegistered(serviceInfo: NsdServiceInfo) {}
                override fun onRegistrationFailed(serviceInfo: NsdServiceInfo, errorCode: Int) {}
                override fun onServiceUnregistered(serviceInfo: NsdServiceInfo) {}
                override fun onUnregistrationFailed(serviceInfo: NsdServiceInfo, errorCode: Int) {}
            }
            registrationListener = listener
            mgr.registerService(info, NsdManager.PROTOCOL_DNS_SD, listener)
        } catch (_: Exception) {
        }
    }

    private fun unregisterNsdService() {
        val mgr = nsdManager
        val listener = registrationListener
        nsdManager = null
        registrationListener = null
        if (mgr != null && listener != null) {
            try {
                mgr.unregisterService(listener)
            } catch (_: Exception) {
            }
        }
    }

    private fun setActiveClient(socket: Socket?, output: OutputStream?) {
        synchronized(socketLock) {
            val prev = activeClient
            activeClient = socket
            activeOutput = output
            if (prev != null && prev !== socket) {
                try {
                    prev.close()
                } catch (_: Exception) {
                }
            }
        }
    }

    private fun closeActiveClient() {
        setActiveClient(null, null)
    }

    private fun startServerLoop() {
        acceptThread = thread(name = "auspix-accept", isDaemon = true) {
            try {
                val srv = ServerSocket().apply {
                    reuseAddress = true
                    bind(InetSocketAddress(DEFAULT_PORT))
                }
                serverSocket = srv

                while (running) {
                    val client = try {
                        srv.accept()
                    } catch (_: Exception) {
                        if (!running) break
                        continue
                    }

                    if (!handshakeSlots.tryAcquire()) {
                        try {
                            client.close()
                        } catch (_: Exception) {
                        }
                        continue
                    }

                    // Do NOT displace an active session before authenticating and approving the new client.
                    thread(name = "auspix-session", isDaemon = true) {
                        var slotHeld = true
                        try {
                            handleClient(client) {
                                if (slotHeld) {
                                    slotHeld = false
                                    handshakeSlots.release()
                                }
                            }
                        } finally {
                            if (slotHeld) {
                                handshakeSlots.release()
                            }
                        }
                    }
                }
            } catch (e: Exception) {
                if (running) {
                    publishState(SpeakerState.Error(e.message ?: "Failed to listen on port $DEFAULT_PORT"))
                }
            }
        }
    }

    private fun computeAuthMac(pin: String, nonce: ByteArray, clientIdBytes: ByteArray, flags: Int): ByteArray {
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(pin.toByteArray(Charsets.UTF_8), "HmacSHA256"))
        mac.update(nonce)
        mac.update(clientIdBytes)
        mac.update(byteArrayOf(flags.toByte()))
        return mac.doFinal()
    }

    private fun awaitApproval(
        clientId: String,
        clientName: String,
        remoteIp: String,
        wantSpeaker: Boolean,
        wantMic: Boolean
    ): Boolean? {
        synchronized(approvalSerializeLock) {
            val reqId = UUID.randomUUID().toString()
            val pending = PendingApproval(reqId, clientId, clientName, remoteIp, wantSpeaker, wantMic)
            val req = ApprovalRequest(pending)
            pendingRequests[reqId] = req
            publishPending(pending)
            showApprovalNotification(pending)

            return try {
                val deadline = System.currentTimeMillis() + APPROVAL_TIMEOUT_MS
                while (running && System.currentTimeMillis() < deadline) {
                    if (req.latch.await(250, TimeUnit.MILLISECONDS)) {
                        break
                    }
                }
                req.decision.get()
            } finally {
                pendingRequests.remove(reqId)
                if (currentPending?.requestId == reqId) {
                    publishPending(null)
                }
                cancelApprovalNotification()
            }
        }
    }

    private fun writeAllToTrack(track: AudioTrack, buf: ByteArray, length: Int): Boolean {
        var offset = 0
        while (offset < length && running) {
            val written = track.write(buf, offset, length - offset, AudioTrack.WRITE_BLOCKING)
            if (written < 0) return false
            if (written == 0) break
            offset += written
        }
        return true
    }

    private fun handleClient(socket: Socket, onAuthComplete: () -> Unit) {
        var track: AudioTrack? = null
        var eqSessionOpened = false
        var trackSessionId = 0
        var recorder: AudioRecord? = null
        var aec: AcousticEchoCanceler? = null
        var ns: NoiseSuppressor? = null
        var micThread: Thread? = null
        var audioFocusRequest: AudioFocusRequest? = null
        var commModeChanged = false
        var prevAudioMode = AudioManager.MODE_NORMAL
        val audioManager = getSystemService(Context.AUDIO_SERVICE) as AudioManager
        val sessionActive = AtomicBoolean(true)

        try {
            socket.tcpNoDelay = true
            try {
                socket.receiveBufferSize = TCP_AUDIO_BUF_BYTES
                socket.sendBufferSize = TCP_AUDIO_BUF_BYTES
                socket.trafficClass = DSCP_EF
            } catch (_: Exception) {
            }
            socket.soTimeout = 3_000

            val input = DataInputStream(socket.getInputStream())
            val output = socket.getOutputStream()
            val header = ByteArray(AuspixProtocol.HEADER_SIZE)
            input.readFully(header)

            if (header[0] != 'A'.code.toByte() ||
                header[1] != 'S'.code.toByte() ||
                header[2] != 'P'.code.toByte() ||
                header[3] != 'X'.code.toByte()
            ) {
                return
            }

            val bb = ByteBuffer.wrap(header, 4, 12).order(ByteOrder.BIG_ENDIAN)
            val version = bb.short.toInt() and 0xFFFF
            val sampleRate = bb.int
            val speakerChannels = bb.get().toInt() and 0xFF
            val bits = bb.get().toInt() and 0xFF
            val flags = bb.get().toInt() and 0xFF
            val micChannels = bb.get().toInt() and 0xFF
            val clientIdLen = bb.get().toInt() and 0xFF
            val clientNameLen = bb.get().toInt() and 0xFF

            val wantSpeaker = (flags and AuspixProtocol.FLAG_SPEAKER) != 0
            val wantMic = (flags and AuspixProtocol.FLAG_MIC) != 0
            val allowedFlags = AuspixProtocol.FLAG_SPEAKER or AuspixProtocol.FLAG_MIC or AuspixProtocol.FLAG_CONTROL
            if (version != AuspixProtocol.PROTOCOL_VERSION ||
                sampleRate !in 8000..384000 ||
                bits != 16 ||
                (!wantSpeaker && !wantMic) ||
                (flags and allowedFlags.inv()) != 0 ||
                (wantSpeaker && speakerChannels !in 1..2) ||
                (wantMic && micChannels !in 1..2) ||
                clientIdLen > AuspixProtocol.MAX_IDENTITY_LEN ||
                clientNameLen > AuspixProtocol.MAX_IDENTITY_LEN
            ) {
                return
            }

            val clientIdBytes = ByteArray(clientIdLen)
            if (clientIdLen > 0) input.readFully(clientIdBytes)
            val clientNameBytes = ByteArray(clientNameLen)
            if (clientNameLen > 0) input.readFully(clientNameBytes)

            val clientId = String(clientIdBytes, Charsets.UTF_8)
            val remoteIp = socket.inetAddress?.hostAddress ?: "PC"
            val clientName = String(clientNameBytes, Charsets.UTF_8).ifBlank { remoteIp }
            val isLoopback = socket.inetAddress?.isLoopbackAddress == true

            // Send challenge (USB loopback skips PIN; Wi-Fi requires HMAC-SHA256 with the 6-digit PIN).
            val nonce = ByteArray(NONCE_SIZE)
            secureRandom.nextBytes(nonce)
            val authMode = if (isLoopback) AUTH_NONE else AUTH_PIN_REQUIRED
            val challenge = ByteArray(1 + NONCE_SIZE)
            challenge[0] = authMode
            System.arraycopy(nonce, 0, challenge, 1, NONCE_SIZE)
            output.write(challenge)
            output.flush()

            val clientMac = ByteArray(AUTH_MAC_SIZE)
            input.readFully(clientMac)
            socket.soTimeout = 0

            if (!isLoopback) {
                val expectedMac = computeAuthMac(pairingStore.getOrCreatePin(), nonce, clientIdBytes, flags)
                if (!MessageDigest.isEqual(clientMac, expectedMac)) {
                    Thread.sleep(400)
                    output.write(byteArrayOf(ACK_INVALID_PIN))
                    output.flush()
                    return
                }

                if (clientId.isEmpty() || !pairingStore.isTrusted(clientId)) {
                    output.write(byteArrayOf(ACK_APPROVAL_PENDING))
                    output.flush()

                    val decision = awaitApproval(clientId, clientName, remoteIp, wantSpeaker, wantMic)
                    if (!running || decision == false) {
                        output.write(byteArrayOf(ACK_REJECTED))
                        output.flush()
                        return
                    }
                    if (decision == null) {
                        output.write(byteArrayOf(ACK_APPROVAL_TIMEOUT))
                        output.flush()
                        return
                    }
                    if (clientId.isNotEmpty()) {
                        pairingStore.trustClient(clientId, clientName)
                    }
                }
            }

            // Authentication & approval succeeded: release handshake slot and elevate audio priority.
            onAuthComplete()
            Process.setThreadPriority(Process.THREAD_PRIORITY_URGENT_AUDIO)

            if (wantMic && !hasMicPermission()) {
                output.write(byteArrayOf(ACK_MIC_PERMISSION_DENIED))
                output.flush()
                return
            }

            val lowLatency = settingsStore.lowLatencyMode
            val bothMode = wantSpeaker && wantMic
            val loudspeakerOn = if (bothMode) settingsStore.loudspeakerInBothMode else false
            val frameBytes = if (wantSpeaker) speakerChannels * 2 else 4

            if (bothMode) {
                prevAudioMode = audioManager.mode
                try {
                    audioManager.mode = AudioManager.MODE_IN_COMMUNICATION
                    commModeChanged = true
                } catch (_: Exception) {
                }
                applyCommunicationRoute(audioManager, loudspeakerOn)
                activeInBothMode = true
            } else {
                activeInBothMode = false
            }

            if (wantSpeaker) {
                val channelMask = if (speakerChannels == 1) {
                    AudioFormat.CHANNEL_OUT_MONO
                } else {
                    AudioFormat.CHANNEL_OUT_STEREO
                }
                val minBuf = AudioTrack.getMinBufferSize(sampleRate, channelMask, AudioFormat.ENCODING_PCM_16BIT)
                val targetMs = when {
                    isLoopback && lowLatency -> 16
                    isLoopback -> 24
                    lowLatency -> 30
                    else -> 48
                }
                val targetBytes = ((sampleRate * frameBytes * targetMs) / 1000).let { bytes ->
                    bytes - (bytes % frameBytes)
                }
                val bufferSize = max(minBuf, targetBytes)

                val usage = if (bothMode) AudioAttributes.USAGE_VOICE_COMMUNICATION else AudioAttributes.USAGE_MEDIA
                val content = if (bothMode) AudioAttributes.CONTENT_TYPE_SPEECH else AudioAttributes.CONTENT_TYPE_MUSIC
                val perfMode = if (lowLatency) {
                    AudioTrack.PERFORMANCE_MODE_LOW_LATENCY
                } else {
                    AudioTrack.PERFORMANCE_MODE_NONE
                }

                val audioAttrs = AudioAttributes.Builder()
                    .setUsage(usage)
                    .setContentType(content)
                    .build()

                val audioTrack = AudioTrack.Builder()
                    .setAudioAttributes(audioAttrs)
                    .setAudioFormat(
                        AudioFormat.Builder()
                            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                            .setSampleRate(sampleRate)
                            .setChannelMask(channelMask)
                            .build()
                    )
                    .setTransferMode(AudioTrack.MODE_STREAM)
                    .setPerformanceMode(perfMode)
                    .setBufferSizeInBytes(bufferSize)
                    .build()

                if (audioTrack.state != AudioTrack.STATE_INITIALIZED) {
                    audioTrack.release()
                    output.write(byteArrayOf(ACK_AUDIO_INIT_FAILED))
                    output.flush()
                    return
                }
                track = audioTrack
                trackSessionId = audioTrack.audioSessionId
                activeAudioSessionId = trackSessionId

                // Broadcast audio effect session for media playback so Samsung SoundAlive, Dolby Atmos,
                // Wavelet, and stock Android Equalizer attach identically to YouTube.
                if (!bothMode) {
                    broadcastAudioEffectSession(true, trackSessionId)
                    eqSessionOpened = true
                }

                try {
                    val focusReq = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN)
                        .setAudioAttributes(audioAttrs)
                        .setOnAudioFocusChangeListener({ /* keep remote PC audio running */ }, mainHandler)
                        .build()
                    audioManager.requestAudioFocus(focusReq)
                    audioFocusRequest = focusReq
                } catch (_: Exception) {
                }
            }

            if (wantMic) {
                // Synchronously ensure microphone foreground service type is active before AudioRecord starts.
                promoteForegroundSync("Starting audio stream…")

                val micMask = if (micChannels == 1) {
                    AudioFormat.CHANNEL_IN_MONO
                } else {
                    AudioFormat.CHANNEL_IN_STEREO
                }
                val micFrameBytes = micChannels * 2
                val minRecBuf = AudioRecord.getMinBufferSize(sampleRate, micMask, AudioFormat.ENCODING_PCM_16BIT)
                val recTargetMs = if (isLoopback) 20 else 30
                val recTargetBytes = ((sampleRate * micFrameBytes * recTargetMs) / 1000).let { bytes ->
                    bytes - (bytes % micFrameBytes)
                }
                val recBufSize = max(minRecBuf, recTargetBytes)
                val audioSource = if (wantSpeaker) {
                    MediaRecorder.AudioSource.VOICE_COMMUNICATION
                } else {
                    MediaRecorder.AudioSource.MIC
                }

                val audioRecord = AudioRecord(
                    audioSource,
                    sampleRate,
                    micMask,
                    AudioFormat.ENCODING_PCM_16BIT,
                    recBufSize
                )
                if (audioRecord.state != AudioRecord.STATE_INITIALIZED) {
                    audioRecord.release()
                    output.write(byteArrayOf(ACK_AUDIO_INIT_FAILED))
                    output.flush()
                    return
                }
                recorder = audioRecord

                if (wantSpeaker && AcousticEchoCanceler.isAvailable()) {
                    try {
                        aec = AcousticEchoCanceler.create(audioRecord.audioSessionId)?.apply {
                            enabled = true
                        }
                    } catch (_: Exception) {
                    }
                }
                if (NoiseSuppressor.isAvailable()) {
                    try {
                        ns = NoiseSuppressor.create(audioRecord.audioSessionId)?.apply {
                            enabled = true
                        }
                    } catch (_: Exception) {
                    }
                }
            }

            // Authenticated & approved: now replace any previous session safely and acquire streaming locks.
            setActiveClient(socket, output)
            acquireStreamingLocks()
            if (wantSpeaker) {
                registerNoisyReceiver()
            }

            recorder?.startRecording()

            output.write(byteArrayOf(ACK_OK))
            output.flush()

            val label = if (isLoopback) "PC (USB)" else "$clientName ($remoteIp)"
            publishMediaState(RemoteMediaState())
            initMediaSession(label)
            publishState(SpeakerState.Connected(label, sampleRate, wantSpeaker, wantMic, lowLatency, loudspeakerOn))
            updateNotification(activeNotificationText(label, wantSpeaker, wantMic))

            if (wantMic && recorder != null) {
                val activeRecorder = recorder
                micThread = thread(name = "auspix-mic", isDaemon = true) {
                    try {
                        Process.setThreadPriority(Process.THREAD_PRIORITY_URGENT_AUDIO)
                        val framedMicBuf = ByteArray(AuspixProtocol.FRAME_HEADER_SIZE + MIC_CHUNK_BYTES)
                        while (running && sessionActive.get()) {
                            val read = activeRecorder.read(
                                framedMicBuf,
                                AuspixProtocol.FRAME_HEADER_SIZE,
                                MIC_CHUNK_BYTES,
                                AudioRecord.READ_BLOCKING
                            )
                            if (read <= 0) break
                            AuspixProtocol.putFrameHeader(framedMicBuf, AuspixProtocol.FRAME_AUDIO_MIC, read)
                            activeWriteLock.withLock {
                                output.write(framedMicBuf, 0, AuspixProtocol.FRAME_HEADER_SIZE + read)
                            }
                        }
                    } catch (_: Exception) {
                    } finally {
                        sessionActive.set(false)
                        try {
                            socket.close()
                        } catch (_: Exception) {
                        }
                    }
                }
            }

            // Protocol v4 framed reader loop (handles speaker PCM frames and MPRIS2 media state updates).
            val frameHdr = ByteArray(AuspixProtocol.FRAME_HEADER_SIZE)
            val payloadBuf = ByteArray(AuspixProtocol.MAX_FRAME_PAYLOAD)
            var trackStarted = false
            var currentPlaybackRate = sampleRate
            var audioFramesSinceDriftCheck = 0
            val fastDriftRate = sampleRate + max(1, sampleRate / 400) // +0.25% inaudible drift trim
            val backlogDropBytes = 1920 * 8 // ~80ms backed up in TCP recv buffer after a stall
            val backlogTrimBytes = 1920 * 3 // ~30ms backed up -> gently speed up to drain drift

            while (running && sessionActive.get()) {
                input.readFully(frameHdr)
                val frameType = frameHdr[0].toInt() and 0xFF
                val payloadLen = ((frameHdr[1].toInt() and 0xFF) shl 24) or
                    ((frameHdr[2].toInt() and 0xFF) shl 16) or
                    ((frameHdr[3].toInt() and 0xFF) shl 8) or
                    (frameHdr[4].toInt() and 0xFF)
                if (payloadLen < 0 || payloadLen > AuspixProtocol.MAX_FRAME_PAYLOAD) {
                    break
                }
                if (payloadLen > 0) {
                    input.readFully(payloadBuf, 0, payloadLen)
                }

                when (frameType) {
                    AuspixProtocol.FRAME_AUDIO_SPEAKER -> {
                        val activeTrack = track ?: continue
                        val alignedLen = payloadLen - (payloadLen % frameBytes)
                        if (alignedLen <= 0) continue

                        // If a Wi-Fi stall built up >80ms inside the socket buffer, drop this stale chunk
                        // so latency snaps back immediately instead of staying delayed.
                        if (trackStarted) {
                            val avail = try { input.available() } catch (_: Exception) { 0 }
                            if (avail >= backlogDropBytes) {
                                continue
                            }
                            audioFramesSinceDriftCheck++
                            if (audioFramesSinceDriftCheck >= 25) {
                                audioFramesSinceDriftCheck = 0
                                val desiredRate = if (avail >= backlogTrimBytes) fastDriftRate else sampleRate
                                if (desiredRate != currentPlaybackRate) {
                                    try {
                                        if (activeTrack.setPlaybackRate(desiredRate) == AudioTrack.SUCCESS) {
                                            currentPlaybackRate = desiredRate
                                        }
                                    } catch (_: Exception) {
                                    }
                                }
                            }
                        }

                        if (!writeAllToTrack(activeTrack, payloadBuf, alignedLen)) {
                            break
                        }
                        if (!trackStarted) {
                            activeTrack.play()
                            trackStarted = true
                        }
                    }

                    AuspixProtocol.FRAME_MEDIA_STATE -> {
                        val mediaState = AuspixProtocol.decodeMediaState(payloadBuf, payloadLen) ?: continue
                        publishMediaState(mediaState)
                        mediaSessionBridge?.update(mediaState, label, settingsStore.showSeekControls)
                        updateNotification(activeNotificationText(label, wantSpeaker, wantMic))
                    }
                }
            }
        } catch (_: EOFException) {
        } catch (e: Exception) {
            if (running && sessionActive.get()) {
                Log.w("Auspix", "session ended with error", e)
            }
        } finally {
            sessionActive.set(false)
            activeInBothMode = false
            try {
                socket.close()
            } catch (_: Exception) {
            }
            try {
                recorder?.stop()
            } catch (_: Exception) {
            }
            try {
                micThread?.join(500)
            } catch (_: Exception) {
            }
            try {
                aec?.release()
            } catch (_: Exception) {
            }
            try {
                ns?.release()
            } catch (_: Exception) {
            }
            try {
                recorder?.release()
            } catch (_: Exception) {
            }
            if (eqSessionOpened) {
                broadcastAudioEffectSession(false, trackSessionId)
            }
            try {
                track?.stop()
            } catch (_: Exception) {
            }
            try {
                track?.release()
            } catch (_: Exception) {
            }
            if (audioFocusRequest != null) {
                try {
                    audioManager.abandonAudioFocusRequest(audioFocusRequest)
                } catch (_: Exception) {
                }
            }
            if (commModeChanged) {
                try {
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                        audioManager.clearCommunicationDevice()
                    } else {
                        @Suppress("DEPRECATION")
                        audioManager.isSpeakerphoneOn = false
                    }
                    audioManager.mode = prevAudioMode
                } catch (_: Exception) {
                }
            }
            synchronized(socketLock) {
                if (activeClient === socket) {
                    activeClient = null
                    activeOutput = null
                    activeAudioSessionId = 0
                    unregisterNoisyReceiver()
                    releaseMediaSession()
                    releaseStreamingLocks()
                    publishMediaState(RemoteMediaState())
                    if (running) {
                        publishState(SpeakerState.Waiting)
                        updateNotification("Waiting for PC on port $DEFAULT_PORT")
                    }
                }
            }
        }
    }
}
