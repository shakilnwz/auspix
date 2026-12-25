package dev.auspix.speaker

import android.Manifest
import android.app.Activity
import android.app.NotificationManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.media.audiofx.AudioEffect
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.TextUtils
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.SeekBar
import android.widget.Switch
import android.widget.TextView
import java.util.Locale

class MainActivity : Activity() {

    private companion object {
        const val REQ_RUNTIME_PERMISSIONS = 1001
        const val REQ_MIC_ONLY = 1002
        const val REQ_EQUALIZER = 1003
        const val SEEK_BAR_MAX = 1000
        const val SEEK_STEP_US = 10_000_000L
    }

    private lateinit var pairingStore: PairingStore
    private lateinit var settingsStore: SettingsStore

    private lateinit var approvalCard: LinearLayout
    private lateinit var approvalBodyText: TextView
    private lateinit var approveButton: Button
    private lateinit var denyButton: Button

    // Now Playing / Media Control card
    private lateinit var mediaCard: LinearLayout
    private lateinit var mediaPlayerText: TextView
    private lateinit var mediaTitleText: TextView
    private lateinit var mediaArtistText: TextView
    private lateinit var seekSection: LinearLayout
    private lateinit var seekBar: SeekBar
    private lateinit var posTimeText: TextView
    private lateinit var durTimeText: TextView
    private lateinit var rewindButton: Button
    private lateinit var prevButton: Button
    private lateinit var playPauseButton: Button
    private lateinit var nextButton: Button
    private lateinit var forwardButton: Button

    // Connection / Security card
    private lateinit var statusDot: View
    private lateinit var statusDotDrawable: GradientDrawable
    private lateinit var statusText: TextView
    private lateinit var addressText: TextView
    private lateinit var pinText: TextView
    private lateinit var trustedText: TextView
    private lateinit var forgetTrustedButton: Button
    private lateinit var formatText: TextView
    private lateinit var micPermText: TextView
    private lateinit var grantMicButton: Button

    // Audio & Controls settings card
    private lateinit var loudspeakerSwitch: Switch
    private lateinit var loudspeakerDescText: TextView
    private lateinit var lowLatencySwitch: Switch
    private lateinit var lowLatencyDescText: TextView
    private lateinit var showSeekSwitch: Switch
    private lateinit var eqButton: Button

    private lateinit var toggleButton: Button
    private lateinit var toggleButtonDrawable: GradientDrawable

    private var activePendingRequestId: String? = null
    private var latestMedia: RemoteMediaState = RemoteMediaState()
    private var userSeeking = false
    private var suppressSwitchCallbacks = false
    private var networkCallbackRegistered = false

    private var accentColor: Int = Color.parseColor("#FFD60A")
    private var textColor: Int = Color.WHITE
    private var dimColor: Int = Color.parseColor("#9BA3B0")
    private var cardBgColor: Int = Color.parseColor("#1D2026")
    private var cardBorderColor: Int = Color.parseColor("#2E333D")
    private var darkMode: Boolean = true

    private val uiHandler = Handler(Looper.getMainLooper())
    private val progressTicker = object : Runnable {
        override fun run() {
            updateSeekProgressOnly()
            if (latestMedia.isPlaying && SpeakerService.currentState is SpeakerState.Connected) {
                uiHandler.postDelayed(this, 500L)
            }
        }
    }

    private val stateListener: (SpeakerState) -> Unit = { st ->
        renderState(st)
    }

    private val approvalListener: (PendingApproval?) -> Unit = { pending ->
        renderPendingApproval(pending)
    }

    private val mediaListener: (RemoteMediaState) -> Unit = { media ->
        latestMedia = media
        renderMediaState(media)
    }

    private val networkCallback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            uiHandler.post { refreshAddress() }
        }

        override fun onLost(network: Network) {
            uiHandler.post { refreshAddress() }
        }

        override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
            uiHandler.post { refreshAddress() }
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        pairingStore = PairingStore(this)
        settingsStore = SettingsStore(this)

        val nightFlags = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK
        darkMode = nightFlags != Configuration.UI_MODE_NIGHT_NO

        val bgColor = if (darkMode) Color.parseColor("#121418") else Color.parseColor("#F5F6F8")
        cardBgColor = if (darkMode) Color.parseColor("#1B1E24") else Color.WHITE
        cardBorderColor = if (darkMode) Color.parseColor("#2D323B") else Color.parseColor("#DCDFE6")
        textColor = if (darkMode) Color.parseColor("#F2F4F8") else Color.parseColor("#14161A")
        dimColor = if (darkMode) Color.parseColor("#9AA3B2") else Color.parseColor("#5C6470")
        accentColor = if (darkMode) Color.parseColor("#FFD60A") else Color.parseColor("#1E66F5")

        val scroll = ScrollView(this).apply {
            setBackgroundColor(bgColor)
            isFillViewport = true
        }

        val basePadH = dp(20)
        val basePadTop = dp(24)
        val basePadBottom = dp(28)

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_HORIZONTAL
            setPadding(basePadH, basePadTop, basePadH, basePadBottom)
        }

        // Handle Android 15+ edge-to-edge system bars and display cutout cleanly.
        root.setOnApplyWindowInsetsListener { view, insets ->
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val sys = insets.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout())
                view.setPadding(
                    basePadH + sys.left,
                    basePadTop + sys.top,
                    basePadH + sys.right,
                    basePadBottom + sys.bottom
                )
            } else {
                @Suppress("DEPRECATION")
                view.setPadding(
                    basePadH + insets.systemWindowInsetLeft,
                    basePadTop + insets.systemWindowInsetTop,
                    basePadH + insets.systemWindowInsetRight,
                    basePadBottom + insets.systemWindowInsetBottom
                )
            }
            insets
        }

        val title = TextView(this).apply {
            text = getString(R.string.app_name)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 28f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        root.addView(title, matchWrap())

        val subtitle = TextView(this).apply {
            text = getString(R.string.subtitle)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            setTextColor(dimColor)
        }
        root.addView(subtitle, matchWrap().apply { topMargin = dp(4); bottomMargin = dp(18) })

        // 1. Pending PC connection approval card.
        buildApprovalCard(root)

        // 2. Unified Now Playing & Media Control card (visible while connected).
        buildMediaCard(root)

        // 3. Connection, Address, PIN & Permissions card.
        buildStatusCard(root)

        // 4. Audio & Playback Settings card (Loudspeaker, EQ / Low Latency, Optional Seek, System EQ).
        buildSettingsCard(root)

        // 5. Primary Start / Stop button.
        toggleButtonDrawable = GradientDrawable().apply {
            cornerRadius = dp(10).toFloat()
        }
        toggleButton = Button(this).apply {
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(20), dp(14), dp(20), dp(14))
            background = toggleButtonDrawable
            setOnClickListener { onToggleClicked() }
        }
        root.addView(toggleButton, matchWrap().apply { bottomMargin = dp(18) })

        val hint = TextView(this).apply {
            text = "USB: Plug in cable with USB debugging enabled and connect from Omarchy.\n\nWi-Fi: Enter the 6-digit PIN on your PC and tap Allow for new PCs."
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
            setTextColor(dimColor)
        }
        root.addView(hint, matchWrap())

        scroll.addView(root)
        setContentView(scroll)

        syncSettingsSwitches()
        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        handleAutoStart(intent)
    }

    private fun buildApprovalCard(root: LinearLayout) {
        approvalCard = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(2), accentColor)
                cornerRadius = dp(12).toFloat()
            }
            setPadding(dp(18), dp(18), dp(18), dp(18))
        }

        val approvalTitle = TextView(this).apply {
            text = "Allow PC to connect?"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        approvalCard.addView(approvalTitle)

        approvalBodyText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            setTextColor(dimColor)
        }
        approvalCard.addView(approvalBodyText, matchWrap().apply { topMargin = dp(6); bottomMargin = dp(14) })

        val approvalActions = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
        }

        denyButton = makeOutlinedButton("Deny", 14f) { respondApproval(false) }
        approvalActions.addView(denyButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(8)
        })

        approveButton = Button(this).apply {
            text = "Allow"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            background = GradientDrawable().apply {
                setColor(accentColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(if (darkMode) Color.parseColor("#121418") else Color.WHITE)
            setOnClickListener { respondApproval(true) }
        }
        approvalActions.addView(approveButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        approvalCard.addView(approvalActions)
        root.addView(approvalCard, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildMediaCard(root: LinearLayout) {
        mediaCard = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
            background = makeCardBackground()
            setPadding(dp(18), dp(16), dp(18), dp(16))
        }

        mediaPlayerText = TextView(this).apply {
            text = "PC Media Control"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(accentColor)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
        }
        mediaCard.addView(mediaPlayerText, matchWrap())

        mediaTitleText = TextView(this).apply {
            text = "No active media player"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
        }
        mediaCard.addView(mediaTitleText, matchWrap().apply { topMargin = dp(4) })

        mediaArtistText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
            setTextColor(dimColor)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            visibility = View.GONE
        }
        mediaCard.addView(mediaArtistText, matchWrap().apply { topMargin = dp(2) })

        // Optional Seek section (shown only when enabled and active player supports seeking).
        seekSection = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
        }

        seekBar = SeekBar(this).apply {
            max = SEEK_BAR_MAX
            setOnSeekBarChangeListener(object : SeekBar.OnSeekBarChangeListener {
                override fun onProgressChanged(sb: SeekBar?, progress: Int, fromUser: Boolean) {
                    if (fromUser && latestMedia.durationMs > 0L) {
                        val targetMs = (latestMedia.durationMs * progress) / SEEK_BAR_MAX
                        posTimeText.text = formatTimeMs(targetMs)
                    }
                }

                override fun onStartTrackingTouch(sb: SeekBar?) {
                    userSeeking = true
                }

                override fun onStopTrackingTouch(sb: SeekBar?) {
                    userSeeking = false
                    val durMs = latestMedia.durationMs
                    if (durMs > 0L && sb != null) {
                        val targetUs = (durMs * sb.progress / SEEK_BAR_MAX) * 1000L
                        SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_SEEK_ABSOLUTE, targetUs)
                    }
                }
            })
        }
        seekSection.addView(seekBar, matchWrap().apply { topMargin = dp(10) })

        val timeRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
        }
        posTimeText = TextView(this).apply {
            text = "0:00"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            typeface = Typeface.MONOSPACE
            setTextColor(dimColor)
        }
        timeRow.addView(posTimeText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        durTimeText = TextView(this).apply {
            text = "0:00"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            typeface = Typeface.MONOSPACE
            setTextColor(dimColor)
            gravity = Gravity.END
        }
        timeRow.addView(durTimeText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        seekSection.addView(timeRow, matchWrap().apply { topMargin = dp(2) })
        mediaCard.addView(seekSection, matchWrap())

        // Transport controls row.
        val controlsRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        rewindButton = makeOutlinedButton("-10s", 12f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_SEEK_RELATIVE, -SEEK_STEP_US)
        }
        prevButton = makeOutlinedButton("Prev", 12f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_PREVIOUS)
        }
        playPauseButton = Button(this).apply {
            text = "Play / Pause"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(14), dp(10), dp(14), dp(10))
            background = GradientDrawable().apply {
                setColor(accentColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(if (darkMode) Color.parseColor("#121418") else Color.WHITE)
            setOnClickListener {
                SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_PLAY_PAUSE)
            }
        }
        nextButton = makeOutlinedButton("Next", 12f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_NEXT)
        }
        forwardButton = makeOutlinedButton("+10s", 12f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_SEEK_RELATIVE, SEEK_STEP_US)
        }

        val smallBtnParams = { endMargin: Int ->
            LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
                if (endMargin > 0) marginEnd = dp(6)
            }
        }
        controlsRow.addView(rewindButton, smallBtnParams(6))
        controlsRow.addView(prevButton, smallBtnParams(6))
        controlsRow.addView(
            playPauseButton,
            LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1.6f).apply {
                marginEnd = dp(6)
            }
        )
        controlsRow.addView(nextButton, smallBtnParams(6))
        controlsRow.addView(forwardButton, smallBtnParams(0))

        mediaCard.addView(controlsRow, matchWrap().apply { topMargin = dp(12) })
        root.addView(mediaCard, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildStatusCard(root: LinearLayout) {
        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = makeCardBackground()
            setPadding(dp(18), dp(18), dp(18), dp(18))
        }

        val statusRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        statusDotDrawable = GradientDrawable().apply {
            shape = GradientDrawable.OVAL
            setColor(dimColor)
        }
        statusDot = View(this).apply {
            background = statusDotDrawable
        }
        statusRow.addView(statusDot, LinearLayout.LayoutParams(dp(10), dp(10)).apply {
            marginEnd = dp(10)
        })

        statusText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        statusRow.addView(statusText, wrapWrap())
        card.addView(statusRow)

        val wifiLabel = TextView(this).apply {
            text = "Wi-Fi Address"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(wifiLabel, wrapWrap().apply { topMargin = dp(16) })

        addressText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 20f)
            typeface = Typeface.MONOSPACE
            setTextColor(textColor)
            setTextIsSelectable(true)
        }
        card.addView(addressText, wrapWrap().apply { topMargin = dp(4) })

        val pinLabel = TextView(this).apply {
            text = "Wi-Fi PIN"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(pinLabel, wrapWrap().apply { topMargin = dp(14) })

        val pinRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        pinText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 23f)
            typeface = Typeface.create(Typeface.MONOSPACE, Typeface.BOLD)
            setTextColor(accentColor)
            setTextIsSelectable(true)
        }
        pinRow.addView(pinText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        val rotatePinButton = makeOutlinedButton("New PIN", 12f) {
            pairingStore.rotatePin()
            refreshSecurityInfo()
        }
        pinRow.addView(rotatePinButton, wrapWrap())
        card.addView(pinRow, matchWrap().apply { topMargin = dp(4) })

        val trustedRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        trustedText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        trustedRow.addView(trustedText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        forgetTrustedButton = makeOutlinedButton("Forget", 12f) {
            pairingStore.clearTrustedClients()
            refreshSecurityInfo()
        }
        trustedRow.addView(forgetTrustedButton, wrapWrap())
        card.addView(trustedRow, matchWrap().apply { topMargin = dp(10) })

        formatText = TextView(this).apply {
            text = "48 kHz · Speaker / Mic · 16-bit PCM"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(formatText, wrapWrap().apply { topMargin = dp(12) })

        val micRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        micPermText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        micRow.addView(micPermText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        grantMicButton = makeOutlinedButton("Allow Mic", 12f) {
            requestPermissions(arrayOf(Manifest.permission.RECORD_AUDIO), REQ_MIC_ONLY)
        }
        micRow.addView(grantMicButton, wrapWrap())
        card.addView(micRow, matchWrap().apply { topMargin = dp(8) })

        root.addView(card, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildSettingsCard(root: LinearLayout) {
        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = makeCardBackground()
            setPadding(dp(18), dp(16), dp(18), dp(16))
        }

        val header = TextView(this).apply {
            text = "Audio & Controls"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        card.addView(header, matchWrap().apply { bottomMargin = dp(10) })

        // Loudspeaker toggle for Both mode (live switchable).
        val lsResult = addSwitchRow(
            card,
            title = "Loudspeaker (Both Mode)",
            subtitle = "Use built-in loudspeaker instead of earpiece when Speaker + Mic is active",
            topMarginDp = 0
        ) { checked ->
            settingsStore.loudspeakerInBothMode = checked
            SpeakerService.setLoudspeakerEnabled(checked)
        }
        loudspeakerSwitch = lsResult.first
        loudspeakerDescText = lsResult.second

        // Low-latency vs System EQ audio mode toggle.
        val llResult = addSwitchRow(
            card,
            title = "Low-Latency Mode",
            subtitle = "Off = System EQ & Dolby/SoundAlive (like YouTube). On = FastMixer (skips EQ)",
            topMarginDp = 12
        ) { checked ->
            settingsStore.lowLatencyMode = checked
            refreshLowLatencySubtitle()
        }
        lowLatencySwitch = llResult.first
        lowLatencyDescText = llResult.second

        // Optional Seek Controls toggle.
        val seekResult = addSwitchRow(
            card,
            title = "Show Seek Controls",
            subtitle = "Display timeline scrubber and ±10s skip when PC player supports seeking",
            topMarginDp = 12
        ) { checked ->
            settingsStore.showSeekControls = checked
            SpeakerService.onSettingsChanged()
            renderMediaState(latestMedia)
        }
        showSeekSwitch = seekResult.first

        // Direct Phone Equalizer shortcut (shown if device has an Equalizer panel like Samsung SoundAlive).
        eqButton = makeOutlinedButton("Open Phone Equalizer", 13f) {
            openSystemEqualizer()
        }
        val eqIntent = buildEqualizerIntent()
        eqButton.visibility = if (eqIntent.resolveActivity(packageManager) != null) View.VISIBLE else View.GONE
        card.addView(eqButton, matchWrap().apply { topMargin = dp(14) })

        root.addView(card, matchWrap().apply { bottomMargin = dp(16) })
    }

    private fun addSwitchRow(
        parent: LinearLayout,
        title: String,
        subtitle: String,
        topMarginDp: Int,
        onToggle: (Boolean) -> Unit
    ): Pair<Switch, TextView> {
        val row = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        val textCol = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
        }
        val titleView = TextView(this).apply {
            text = title
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        val subView = TextView(this).apply {
            text = subtitle
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        textCol.addView(titleView, matchWrap())
        textCol.addView(subView, matchWrap().apply { topMargin = dp(2) })

        row.addView(textCol, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(10)
        })

        val sw = Switch(this).apply {
            setOnCheckedChangeListener { _, isChecked ->
                if (!suppressSwitchCallbacks) {
                    onToggle(isChecked)
                }
            }
        }
        row.addView(sw, wrapWrap())

        parent.addView(row, matchWrap().apply {
            if (topMarginDp > 0) topMargin = dp(topMarginDp)
        })
        return sw to subView
    }

    private fun makeCardBackground(): GradientDrawable {
        return GradientDrawable().apply {
            setColor(cardBgColor)
            setStroke(dp(1), cardBorderColor)
            cornerRadius = dp(12).toFloat()
        }
    }

    private fun makeOutlinedButton(label: String, textSizeSp: Float, onClick: () -> Unit): Button {
        return Button(this).apply {
            text = label
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, textSizeSp)
            setPadding(dp(10), dp(8), dp(10), dp(8))
            minWidth = 0
            minimumWidth = 0
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(textColor)
            setOnClickListener { onClick() }
        }
    }

    private fun buildEqualizerIntent(): Intent {
        return Intent(AudioEffect.ACTION_DISPLAY_AUDIO_EFFECT_CONTROL_PANEL).apply {
            val sessionId = SpeakerService.activeAudioSessionId
            if (sessionId > 0) {
                putExtra(AudioEffect.EXTRA_AUDIO_SESSION, sessionId)
            }
            putExtra(AudioEffect.EXTRA_PACKAGE_NAME, packageName)
            putExtra(AudioEffect.EXTRA_CONTENT_TYPE, AudioEffect.CONTENT_TYPE_MUSIC)
        }
    }

    private fun openSystemEqualizer() {
        try {
            val intent = buildEqualizerIntent()
            if (intent.resolveActivity(packageManager) != null) {
                @Suppress("DEPRECATION")
                startActivityForResult(intent, REQ_EQUALIZER)
            }
        } catch (_: Exception) {
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleAutoStart(intent)
    }

    override fun onStart() {
        super.onStart()
        syncSettingsSwitches()
        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        registerNetworkCallback()
        SpeakerService.addListener(stateListener)
        SpeakerService.addApprovalListener(approvalListener)
        SpeakerService.addMediaListener(mediaListener)
    }

    override fun onStop() {
        uiHandler.removeCallbacks(progressTicker)
        unregisterNetworkCallback()
        SpeakerService.removeListener(stateListener)
        SpeakerService.removeApprovalListener(approvalListener)
        SpeakerService.removeMediaListener(mediaListener)
        super.onStop()
    }

    private fun registerNetworkCallback() {
        if (networkCallbackRegistered) return
        try {
            val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            val req = NetworkRequest.Builder()
                .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
                .build()
            cm.registerNetworkCallback(req, networkCallback)
            networkCallbackRegistered = true
        } catch (_: Exception) {
        }
    }

    private fun unregisterNetworkCallback() {
        if (!networkCallbackRegistered) return
        networkCallbackRegistered = false
        try {
            val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
            cm.unregisterNetworkCallback(networkCallback)
        } catch (_: Exception) {
        }
    }

    private fun syncSettingsSwitches() {
        suppressSwitchCallbacks = true
        loudspeakerSwitch.isChecked = settingsStore.loudspeakerInBothMode
        lowLatencySwitch.isChecked = settingsStore.lowLatencyMode
        showSeekSwitch.isChecked = settingsStore.showSeekControls
        suppressSwitchCallbacks = false
        refreshLowLatencySubtitle()
    }

    private fun refreshLowLatencySubtitle() {
        val st = SpeakerService.currentState
        val pendingChange = st is SpeakerState.Connected && st.speakerEnabled && st.lowLatency != settingsStore.lowLatencyMode
        lowLatencyDescText.text = when {
            pendingChange -> "Change takes effect on next connection"
            settingsStore.lowLatencyMode -> "FastMixer active (lowest delay, skips phone EQ)"
            else -> "Off = System EQ & Dolby/SoundAlive (matches YouTube)"
        }
    }

    private fun respondApproval(allow: Boolean) {
        val reqId = activePendingRequestId ?: return
        SpeakerService.resolveApproval(reqId, allow)
        try {
            val manager = getSystemService(NotificationManager::class.java)
            manager.cancel(SpeakerService.APPROVAL_NOTIFICATION_ID)
        } catch (_: Exception) {
        }
        refreshSecurityInfo()
    }

    private fun renderPendingApproval(pending: PendingApproval?) {
        if (pending == null) {
            activePendingRequestId = null
            approvalCard.visibility = View.GONE
            refreshSecurityInfo()
            return
        }
        activePendingRequestId = pending.requestId
        val route = when {
            pending.speakerEnabled && pending.micEnabled -> "Speaker + Mic"
            pending.micEnabled -> "Mic"
            else -> "Speaker"
        }
        approvalBodyText.text = "${pending.clientName} (${pending.remoteIp}) · $route"
        approvalCard.visibility = View.VISIBLE
    }

    private fun renderMediaState(media: RemoteMediaState) {
        val connected = SpeakerService.currentState is SpeakerState.Connected
        mediaCard.visibility = if (connected) View.VISIBLE else View.GONE
        if (!connected) {
            uiHandler.removeCallbacks(progressTicker)
            return
        }

        if (!media.hasPlayer) {
            mediaPlayerText.text = "PC Media Control"
            mediaTitleText.text = "No active media player on PC"
            mediaArtistText.visibility = View.GONE
            seekSection.visibility = View.GONE
            rewindButton.visibility = View.GONE
            forwardButton.visibility = View.GONE
            prevButton.isEnabled = false
            prevButton.alpha = 0.4f
            nextButton.isEnabled = false
            nextButton.alpha = 0.4f
            playPauseButton.text = "Play / Pause"
            playPauseButton.isEnabled = false
            playPauseButton.alpha = 0.45f
            uiHandler.removeCallbacks(progressTicker)
            return
        }

        mediaPlayerText.text = media.playerName.ifBlank { "PC Media" }
        mediaTitleText.text = media.title.ifBlank { "Active Media" }
        if (media.artist.isNotBlank()) {
            mediaArtistText.text = media.artist
            mediaArtistText.visibility = View.VISIBLE
        } else {
            mediaArtistText.visibility = View.GONE
        }

        val canToggle = media.canPlay || media.canPause
        playPauseButton.text = if (media.isPlaying) "Pause" else "Play"
        playPauseButton.isEnabled = canToggle
        playPauseButton.alpha = if (canToggle) 1f else 0.45f

        prevButton.isEnabled = media.canPrev
        prevButton.alpha = if (media.canPrev) 1f else 0.4f
        nextButton.isEnabled = media.canNext
        nextButton.alpha = if (media.canNext) 1f else 0.4f

        val seekEnabled = settingsStore.showSeekControls && media.canSeek
        val showBar = seekEnabled && media.durationMs > 0L
        seekSection.visibility = if (showBar) View.VISIBLE else View.GONE
        rewindButton.visibility = if (seekEnabled) View.VISIBLE else View.GONE
        forwardButton.visibility = if (seekEnabled) View.VISIBLE else View.GONE

        if (showBar) {
            durTimeText.text = formatTimeMs(media.durationMs)
            updateSeekProgressOnly()
        }

        uiHandler.removeCallbacks(progressTicker)
        if (showBar && media.isPlaying) {
            uiHandler.postDelayed(progressTicker, 500L)
        }
    }

    private fun updateSeekProgressOnly() {
        if (userSeeking) return
        val durMs = latestMedia.durationMs
        if (durMs <= 0L) return
        val posMs = latestMedia.estimatedPositionMs()
        posTimeText.text = formatTimeMs(posMs)
        val progress = ((posMs * SEEK_BAR_MAX) / durMs).toInt().coerceIn(0, SEEK_BAR_MAX)
        seekBar.progress = progress
    }

    private fun formatTimeMs(ms: Long): String {
        val totalSec = (ms / 1000L).coerceAtLeast(0L)
        val hours = totalSec / 3600L
        val mins = (totalSec % 3600L) / 60L
        val secs = totalSec % 60L
        return if (hours > 0L) {
            String.format(Locale.US, "%d:%02d:%02d", hours, mins, secs)
        } else {
            String.format(Locale.US, "%d:%02d", mins, secs)
        }
    }

    private fun refreshSecurityInfo() {
        val pin = pairingStore.getOrCreatePin()
        pinText.text = "${pin.substring(0, 3)} ${pin.substring(3, 6)}"
        val count = pairingStore.trustedCount()
        trustedText.text = if (count == 0) "Trusted PCs: None" else "Trusted PCs: $count"
        forgetTrustedButton.visibility = if (count > 0) View.VISIBLE else View.GONE
    }

    private fun hasMicPermission(): Boolean {
        return checkSelfPermission(Manifest.permission.RECORD_AUDIO) == PackageManager.PERMISSION_GRANTED
    }

    private fun missingStartPermissions(): Array<String> {
        val list = mutableListOf<String>()
        if (!hasMicPermission()) {
            list.add(Manifest.permission.RECORD_AUDIO)
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            list.add(Manifest.permission.POST_NOTIFICATIONS)
        }
        return list.toTypedArray()
    }

    private fun refreshAddress() {
        val ip = NetUtils.localWifiIPv4()
        addressText.text = if (ip == "No Wi-Fi") ip else "$ip:${SpeakerService.DEFAULT_PORT}"
    }

    private fun refreshMicStatus() {
        if (hasMicPermission()) {
            micPermText.text = "Microphone: Ready"
            micPermText.setTextColor(dimColor)
            grantMicButton.visibility = View.GONE
        } else {
            micPermText.text = "Microphone: Permission needed for Mic mode"
            micPermText.setTextColor(Color.parseColor("#E5A93B"))
            grantMicButton.visibility = View.VISIBLE
        }
    }

    private fun handleAutoStart(intent: Intent?) {
        if (intent?.getBooleanExtra("auto_start", false) == true) {
            if (SpeakerService.currentState is SpeakerState.Stopped) {
                startSpeakerService()
            }
        }
    }

    private fun onToggleClicked() {
        if (SpeakerService.currentState is SpeakerState.Stopped) {
            val missing = missingStartPermissions()
            if (missing.isNotEmpty()) {
                requestPermissions(missing, REQ_RUNTIME_PERMISSIONS)
                return
            }
            startSpeakerService()
        } else {
            stopService(Intent(this, SpeakerService::class.java))
        }
    }

    override fun onRequestPermissionsResult(
        requestCode: Int,
        permissions: Array<out String>,
        grantResults: IntArray
    ) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults)
        refreshMicStatus()
        if (requestCode == REQ_RUNTIME_PERMISSIONS) {
            startSpeakerService()
        } else if (requestCode == REQ_MIC_ONLY && SpeakerService.currentState !is SpeakerState.Stopped && hasMicPermission()) {
            startSpeakerService()
        }
    }

    private fun startSpeakerService() {
        val intent = Intent(this, SpeakerService::class.java).apply {
            action = SpeakerService.ACTION_START
        }
        startForegroundService(intent)
    }

    private fun renderState(state: SpeakerState) {
        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        refreshLowLatencySubtitle()

        val dotColor: Int
        val btnBg: Int
        val btnFg: Int

        when (state) {
            is SpeakerState.Stopped -> {
                statusText.text = "Stopped"
                formatText.text = "48 kHz · Speaker / Mic · 16-bit PCM"
                dotColor = dimColor
                toggleButton.text = "Start Auspix"
                btnBg = accentColor
                btnFg = if (darkMode) Color.parseColor("#121418") else Color.WHITE
                loudspeakerDescText.text = "Use built-in loudspeaker instead of earpiece when Speaker + Mic is active"
            }
            is SpeakerState.Waiting -> {
                statusText.text = "Waiting for PC…"
                formatText.text = "Listening on port ${SpeakerService.DEFAULT_PORT}"
                dotColor = Color.parseColor("#E5A93B")
                toggleButton.text = "Stop Auspix"
                btnBg = cardBgColor
                btnFg = textColor
                loudspeakerDescText.text = "Use built-in loudspeaker instead of earpiece when Speaker + Mic is active"
            }
            is SpeakerState.Connected -> {
                val modeDesc = when {
                    state.speakerEnabled && state.micEnabled -> "Speaker + Mic"
                    state.micEnabled -> "Mic"
                    else -> "Speaker"
                }
                statusText.text = "$modeDesc · ${state.clientLabel}"
                val specDesc = when {
                    state.speakerEnabled && state.micEnabled -> {
                        val outKind = if (state.loudspeakerOn) "Loudspeaker" else "Earpiece / Headset"
                        "$outKind + Mono mic"
                    }
                    state.micEnabled -> "Mono mic in"
                    else -> if (state.lowLatency) "Stereo out (Low Latency)" else "Stereo out (System EQ)"
                }
                formatText.text = "${state.sampleRate / 1000} kHz · $specDesc · 16-bit PCM"
                dotColor = Color.parseColor("#34C759")
                toggleButton.text = "Stop Auspix"
                btnBg = Color.parseColor("#D94A4A")
                btnFg = Color.WHITE

                if (state.speakerEnabled && state.micEnabled) {
                    loudspeakerDescText.text = if (state.loudspeakerOn) {
                        "Active: routing Both mode to phone loudspeaker"
                    } else {
                        "Active: routing Both mode to earpiece / headset (toggle live anytime)"
                    }
                } else {
                    loudspeakerDescText.text = "Applies when connected in Speaker + Mic (Both) mode"
                }
            }
            is SpeakerState.Error -> {
                statusText.text = "Error: ${state.message}"
                formatText.text = "48 kHz · Speaker / Mic · 16-bit PCM"
                dotColor = Color.parseColor("#D94A4A")
                toggleButton.text = "Stop Auspix"
                btnBg = cardBgColor
                btnFg = textColor
            }
        }

        statusDotDrawable.setColor(dotColor)
        toggleButtonDrawable.setColor(btnBg)
        toggleButtonDrawable.setStroke(dp(1), if (state is SpeakerState.Stopped) accentColor else cardBorderColor)
        toggleButton.setTextColor(btnFg)

        renderMediaState(latestMedia)
    }

    private fun matchWrap() = LinearLayout.LayoutParams(
        LinearLayout.LayoutParams.MATCH_PARENT,
        LinearLayout.LayoutParams.WRAP_CONTENT
    )

    private fun wrapWrap() = LinearLayout.LayoutParams(
        LinearLayout.LayoutParams.WRAP_CONTENT,
        LinearLayout.LayoutParams.WRAP_CONTENT
    )

    private fun dp(value: Int): Int {
        return TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP,
            value.toFloat(),
            resources.displayMetrics
        ).toInt()
    }
}
