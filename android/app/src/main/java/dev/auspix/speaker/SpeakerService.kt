package dev.auspix.speaker

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioRecord
import android.media.AudioTrack
import android.media.MediaRecorder
import android.media.audiofx.AcousticEchoCanceler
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
import java.io.DataInputStream
import java.io.EOFException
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
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import kotlin.concurrent.thread
import kotlin.math.max

sealed class SpeakerState {
    data object Stopped : SpeakerState()
    data object Waiting : SpeakerState()
    data class Connected(
        val clientLabel: String,
        val sampleRate: Int,
        val speakerEnabled: Boolean,
        val micEnabled: Boolean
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
        const val EXTRA_REQUEST_ID = "request_id"
        const val DEFAULT_PORT = 48210

        private const val CHANNEL_ID = "auspix_speaker"
        private const val APPROVAL_CHANNEL_ID = "auspix_approval"
        private const val NOTIFICATION_ID = 101
        private const val APPROVAL_NOTIFICATION_ID = 102

        private const val HEADER_SIZE = 16
        private const val PROTOCOL_VERSION = 3
        private const val MAX_IDENTITY_LEN = 64
        private const val FLAG_SPEAKER = 0x01
        private const val FLAG_MIC = 0x02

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

        private const val CHUNK_BYTES = 3840
        private const val MIC_CHUNK_BYTES = 1920
        private const val APPROVAL_TIMEOUT_MS = 30_000L

        private val mainHandler = Handler(Looper.getMainLooper())
        private val listeners = CopyOnWriteArraySet<(SpeakerState) -> Unit>()
        private val approvalListeners = CopyOnWriteArraySet<(PendingApproval?) -> Unit>()
        private val pendingRequests = ConcurrentHashMap<String, ApprovalRequest>()

        @Volatile
        var currentState: SpeakerState = SpeakerState.Stopped
            private set

        @Volatile
        var currentPending: PendingApproval? = null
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

        fun resolveApproval(requestId: String, allow: Boolean) {
            val req = pendingRequests[requestId] ?: return
            req.decision.compareAndSet(null, allow)
            req.latch.countDown()
            if (currentPending?.requestId == requestId) {
                publishPending(null)
            }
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
    }

    @Volatile
    private var running = false
    private var serverSocket: ServerSocket? = null
    private val socketLock = Any()
    private val approvalSerializeLock = Any()
    private var activeClient: Socket? = null
    private var acceptThread: Thread? = null
    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var nsdManager: NsdManager? = null
    private var registrationListener: NsdManager.RegistrationListener? = null
    private lateinit var pairingStore: PairingStore
    private val secureRandom = SecureRandom()

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        pairingStore = PairingStore(this)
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
        }

        val notifText = when (val st = currentState) {
            is SpeakerState.Connected -> activeNotificationText(st.clientLabel, st.speakerEnabled, st.micEnabled)
            else -> "Waiting for PC on port $DEFAULT_PORT"
        }
        startForegroundWithNotification(notifText)

        if (!running) {
            running = true
            acquireLocks()
            registerNsdService()
            publishState(SpeakerState.Waiting)
            startServerLoop()
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running = false
        for ((id, req) in pendingRequests) {
            req.decision.compareAndSet(null, false)
            req.latch.countDown()
            pendingRequests.remove(id)
        }
        publishPending(null)
        cancelApprovalNotification()
        unregisterNsdService()
        closeActiveClient()
        try {
            serverSocket?.close()
        } catch (_: Exception) {
        }
        serverSocket = null
        releaseLocks()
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

        val stopIntent = Intent(this, SpeakerService::class.java).apply {
            action = ACTION_STOP
        }
        val stopPending = PendingIntent.getService(
            this,
            1,
            stopIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        return Notification.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_notification)
            .setContentTitle(getString(R.string.app_name))
            .setContentText(text)
            .setOngoing(true)
            .setContentIntent(openPending)
            .addAction(Notification.Action.Builder(null, getString(R.string.stop_action), stopPending).build())
            .build()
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

    private fun updateNotification(text: String) {
        val manager = getSystemService(NotificationManager::class.java)
        manager.notify(NOTIFICATION_ID, buildNotification(text))
    }

    private fun acquireLocks() {
        try {
            val pm = getSystemService(Context.POWER_SERVICE) as PowerManager
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "auspix:speaker").apply {
                setReferenceCounted(false)
                acquire()
            }
        } catch (_: Exception) {
        }

        try {
            val wm = applicationContext.getSystemService(Context.WIFI_SERVICE) as WifiManager
            val mode = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                WifiManager.WIFI_MODE_FULL_LOW_LATENCY
            } else {
                @Suppress("DEPRECATION")
                WifiManager.WIFI_MODE_FULL_HIGH_PERF
            }
            wifiLock = wm.createWifiLock(mode, "auspix:wifi").apply {
                setReferenceCounted(false)
                acquire()
            }
        } catch (_: Exception) {
        }
    }

    private fun releaseLocks() {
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

    private fun setActiveClient(socket: Socket?) {
        synchronized(socketLock) {
            val prev = activeClient
            activeClient = socket
            if (prev != null && prev !== socket) {
                try {
                    prev.close()
                } catch (_: Exception) {
                }
            }
        }
    }

    private fun closeActiveClient() {
        setActiveClient(null)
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

                    // Do NOT displace an active session before authenticating and approving the new client.
                    thread(name = "auspix-session", isDaemon = true) {
                        handleClient(client)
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

    private fun handleClient(socket: Socket) {
        var track: AudioTrack? = null
        var recorder: AudioRecord? = null
        var aec: AcousticEchoCanceler? = null
        var ns: NoiseSuppressor? = null
        var micThread: Thread? = null
        val sessionActive = AtomicBoolean(true)

        try {
            Process.setThreadPriority(Process.THREAD_PRIORITY_URGENT_AUDIO)
            socket.tcpNoDelay = true
            socket.soTimeout = 3_000

            val input = DataInputStream(socket.getInputStream())
            val output = socket.getOutputStream()
            val header = ByteArray(HEADER_SIZE)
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

            val wantSpeaker = (flags and FLAG_SPEAKER) != 0
            val wantMic = (flags and FLAG_MIC) != 0
            if (version != PROTOCOL_VERSION ||
                sampleRate !in 8000..384000 ||
                bits != 16 ||
                (!wantSpeaker && !wantMic) ||
                (flags and (FLAG_SPEAKER or FLAG_MIC).inv()) != 0 ||
                (wantSpeaker && speakerChannels !in 1..2) ||
                (wantMic && micChannels !in 1..2) ||
                clientIdLen > MAX_IDENTITY_LEN ||
                clientNameLen > MAX_IDENTITY_LEN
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

            if (wantMic && !hasMicPermission()) {
                output.write(byteArrayOf(ACK_MIC_PERMISSION_DENIED))
                output.flush()
                return
            }

            if (wantSpeaker) {
                val channelMask = if (speakerChannels == 1) {
                    AudioFormat.CHANNEL_OUT_MONO
                } else {
                    AudioFormat.CHANNEL_OUT_STEREO
                }
                val frameBytes = speakerChannels * 2
                val minBuf = AudioTrack.getMinBufferSize(sampleRate, channelMask, AudioFormat.ENCODING_PCM_16BIT)
                val target40ms = ((sampleRate * frameBytes * 40) / 1000).let { bytes ->
                    bytes - (bytes % frameBytes)
                }
                val bufferSize = max(minBuf, target40ms)

                val usage = if (wantMic) AudioAttributes.USAGE_VOICE_COMMUNICATION else AudioAttributes.USAGE_MEDIA
                val content = if (wantMic) AudioAttributes.CONTENT_TYPE_SPEECH else AudioAttributes.CONTENT_TYPE_MUSIC

                val audioTrack = AudioTrack.Builder()
                    .setAudioAttributes(
                        AudioAttributes.Builder()
                            .setUsage(usage)
                            .setContentType(content)
                            .build()
                    )
                    .setAudioFormat(
                        AudioFormat.Builder()
                            .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                            .setSampleRate(sampleRate)
                            .setChannelMask(channelMask)
                            .build()
                    )
                    .setTransferMode(AudioTrack.MODE_STREAM)
                    .setPerformanceMode(AudioTrack.PERFORMANCE_MODE_LOW_LATENCY)
                    .setBufferSizeInBytes(bufferSize)
                    .build()

                if (audioTrack.state != AudioTrack.STATE_INITIALIZED) {
                    audioTrack.release()
                    output.write(byteArrayOf(ACK_AUDIO_INIT_FAILED))
                    output.flush()
                    return
                }
                track = audioTrack
            }

            if (wantMic) {
                val micMask = if (micChannels == 1) {
                    AudioFormat.CHANNEL_IN_MONO
                } else {
                    AudioFormat.CHANNEL_IN_STEREO
                }
                val micFrameBytes = micChannels * 2
                val minRecBuf = AudioRecord.getMinBufferSize(sampleRate, micMask, AudioFormat.ENCODING_PCM_16BIT)
                val rec40ms = ((sampleRate * micFrameBytes * 40) / 1000).let { bytes ->
                    bytes - (bytes % micFrameBytes)
                }
                val recBufSize = max(minRecBuf, rec40ms)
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

            if (wantMic) {
                mainHandler.post {
                    if (running) {
                        startForegroundWithNotification("Starting audio stream…")
                    }
                }
            }

            // Authenticated & approved: now replace any previous session safely.
            setActiveClient(socket)

            track?.play()
            recorder?.startRecording()

            output.write(byteArrayOf(ACK_OK))
            output.flush()

            val label = if (isLoopback) "PC (USB)" else "$clientName ($remoteIp)"
            publishState(SpeakerState.Connected(label, sampleRate, wantSpeaker, wantMic))
            updateNotification(activeNotificationText(label, wantSpeaker, wantMic))

            if (wantMic && recorder != null) {
                val activeRecorder = recorder
                micThread = thread(name = "auspix-mic", isDaemon = true) {
                    try {
                        Process.setThreadPriority(Process.THREAD_PRIORITY_URGENT_AUDIO)
                        val micBuf = ByteArray(MIC_CHUNK_BYTES)
                        while (running && sessionActive.get()) {
                            val read = activeRecorder.read(micBuf, 0, micBuf.size, AudioRecord.READ_BLOCKING)
                            if (read <= 0) break
                            output.write(micBuf, 0, read)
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

            if (wantSpeaker && track != null) {
                val activeTrack = track
                val spkBuf = ByteArray(CHUNK_BYTES)
                while (running && sessionActive.get()) {
                    val n = input.read(spkBuf)
                    if (n < 0) break
                    if (n == 0) continue
                    val written = activeTrack.write(spkBuf, 0, n, AudioTrack.WRITE_BLOCKING)
                    if (written < 0) break
                }
            } else {
                val drain = ByteArray(64)
                while (running && sessionActive.get()) {
                    val n = input.read(drain)
                    if (n < 0) break
                }
            }
        } catch (_: EOFException) {
        } catch (_: Exception) {
        } finally {
            sessionActive.set(false)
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
            try {
                track?.stop()
            } catch (_: Exception) {
            }
            try {
                track?.release()
            } catch (_: Exception) {
            }
            synchronized(socketLock) {
                if (activeClient === socket) {
                    activeClient = null
                    if (running) {
                        publishState(SpeakerState.Waiting)
                        updateNotification("Waiting for PC on port $DEFAULT_PORT")
                    }
                }
            }
        }
    }
}
