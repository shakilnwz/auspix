package dev.auspix.speaker

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.media.AudioAttributes
import android.media.AudioFormat
import android.media.AudioTrack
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
import java.util.concurrent.CopyOnWriteArraySet
import kotlin.concurrent.thread
import kotlin.math.max

sealed class SpeakerState {
    data object Stopped : SpeakerState()
    data object Waiting : SpeakerState()
    data class Connected(val clientLabel: String, val sampleRate: Int, val channels: Int) : SpeakerState()
    data class Error(val message: String) : SpeakerState()
}

class SpeakerService : Service() {

    companion object {
        const val ACTION_START = "dev.auspix.speaker.START"
        const val ACTION_STOP = "dev.auspix.speaker.STOP"
        const val DEFAULT_PORT = 48210
        private const val CHANNEL_ID = "auspix_speaker"
        private const val NOTIFICATION_ID = 101
        private const val HEADER_SIZE = 12
        private const val CHUNK_BYTES = 3840

        private val mainHandler = Handler(Looper.getMainLooper())
        private val listeners = CopyOnWriteArraySet<(SpeakerState) -> Unit>()

        @Volatile
        var currentState: SpeakerState = SpeakerState.Stopped
            private set

        fun addListener(listener: (SpeakerState) -> Unit) {
            listeners.add(listener)
            listener(currentState)
        }

        fun removeListener(listener: (SpeakerState) -> Unit) {
            listeners.remove(listener)
        }

        private fun publishState(newState: SpeakerState) {
            currentState = newState
            mainHandler.post {
                for (listener in listeners) {
                    listener(newState)
                }
            }
        }
    }

    @Volatile
    private var running = false
    private var serverSocket: ServerSocket? = null
    private val socketLock = Any()
    private var activeClient: Socket? = null
    private var acceptThread: Thread? = null
    private var wakeLock: PowerManager.WakeLock? = null
    private var wifiLock: WifiManager.WifiLock? = null
    private var nsdManager: NsdManager? = null
    private var registrationListener: NsdManager.RegistrationListener? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        createNotificationChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            stopSelf()
            return START_NOT_STICKY
        }

        startForegroundWithNotification("Waiting for PC on port $DEFAULT_PORT")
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

    private fun createNotificationChannel() {
        val manager = getSystemService(NotificationManager::class.java)
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.notification_channel_name),
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            setShowBadge(false)
        }
        manager.createNotificationChannel(channel)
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

    private fun startForegroundWithNotification(text: String) {
        val notification = buildNotification(text)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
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

                    // Replace any lingering connection immediately so reconnects work cleanly.
                    setActiveClient(client)
                    thread(name = "auspix-play", isDaemon = true) {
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

    private fun handleClient(socket: Socket) {
        var track: AudioTrack? = null
        try {
            Process.setThreadPriority(Process.THREAD_PRIORITY_URGENT_AUDIO)
            socket.tcpNoDelay = true
            socket.soTimeout = 10_000

            val input = DataInputStream(socket.getInputStream())
            val header = ByteArray(HEADER_SIZE)
            input.readFully(header)

            if (header[0] != 'A'.code.toByte() ||
                header[1] != 'S'.code.toByte() ||
                header[2] != 'P'.code.toByte() ||
                header[3] != 'X'.code.toByte()
            ) {
                return
            }

            val bb = ByteBuffer.wrap(header, 4, 8).order(ByteOrder.BIG_ENDIAN)
            val version = bb.short.toInt() and 0xFFFF
            val sampleRate = bb.int
            val channels = bb.get().toInt() and 0xFF
            val bits = bb.get().toInt() and 0xFF

            if (version != 1 || sampleRate !in 8000..384000 || channels !in 1..2 || bits != 16) {
                return
            }

            val channelMask = if (channels == 1) {
                AudioFormat.CHANNEL_OUT_MONO
            } else {
                AudioFormat.CHANNEL_OUT_STEREO
            }
            val frameBytes = channels * 2
            val minBuf = AudioTrack.getMinBufferSize(sampleRate, channelMask, AudioFormat.ENCODING_PCM_16BIT)
            val target40ms = ((sampleRate * frameBytes * 40) / 1000).let { bytes ->
                bytes - (bytes % frameBytes)
            }
            val bufferSize = max(minBuf, target40ms)

            val audioTrack = AudioTrack.Builder()
                .setAudioAttributes(
                    AudioAttributes.Builder()
                        .setUsage(AudioAttributes.USAGE_MEDIA)
                        .setContentType(AudioAttributes.CONTENT_TYPE_MUSIC)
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
            track = audioTrack
            audioTrack.play()

            val remoteHost = socket.inetAddress?.hostAddress ?: "PC"
            val label = if (remoteHost == "127.0.0.1" || remoteHost == "::1") "PC (USB)" else remoteHost
            publishState(SpeakerState.Connected(label, sampleRate, channels))
            updateNotification("Playing from $label")

            val buf = ByteArray(CHUNK_BYTES)
            while (running) {
                val n = input.read(buf)
                if (n < 0) break
                if (n == 0) continue
                val written = audioTrack.write(buf, 0, n, AudioTrack.WRITE_BLOCKING)
                if (written < 0) break
            }
        } catch (_: EOFException) {
        } catch (_: Exception) {
        } finally {
            try {
                track?.stop()
            } catch (_: Exception) {
            }
            try {
                track?.release()
            } catch (_: Exception) {
            }
            try {
                socket.close()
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
