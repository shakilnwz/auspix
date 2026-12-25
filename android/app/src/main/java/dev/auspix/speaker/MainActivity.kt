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
import android.transition.TransitionManager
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
    private lateinit var rootContainer: LinearLayout

    // Header
    private lateinit var headerSubtitle: TextView
    private lateinit var statusPill: LinearLayout
    private lateinit var statusPillDrawable: GradientDrawable
    private lateinit var statusDot: View
    private lateinit var statusDotDrawable: GradientDrawable
    private lateinit var statusPillText: TextView

    // Pending approval banner
    private lateinit var approvalCard: LinearLayout
    private lateinit var approvalBodyText: TextView

    // State 1: Setup / Waiting group
    private lateinit var setupGroup: LinearLayout
    private lateinit var addressText: TextView
    private lateinit var pinText: TextView
    private lateinit var trustedText: TextView
    private lateinit var forgetTrustedButton: Button
    private lateinit var micWarningRow: LinearLayout
    private lateinit var primaryActionButton: Button
    private lateinit var primaryActionDrawable: GradientDrawable
    private lateinit var errorBannerText: TextView

    // State 2: Connected / Now Playing group
    private lateinit var connectedGroup: LinearLayout
    private lateinit var mediaPlayerText: TextView
    private lateinit var audioSpecBadge: TextView
    private lateinit var mediaTitleText: TextView
    private lateinit var mediaArtistText: TextView
    private lateinit var seekSection: LinearLayout
    private lateinit var seekBar: SeekBar
    private lateinit var posTimeText: TextView
    private lateinit var durTimeText: TextView
    private lateinit var prevButton: Button
    private lateinit var playPauseButton: Button
    private lateinit var nextButton: Button
    private lateinit var seekJumpRow: LinearLayout
    private lateinit var rewindButton: Button
    private lateinit var forwardButton: Button
    private lateinit var quickActionRow: LinearLayout
    private lateinit var quickLoudspeakerBtn: Button
    private lateinit var quickLoudspeakerDrawable: GradientDrawable
    private lateinit var quickEqBtn: Button

    // Collapsible Settings accordion
    private lateinit var settingsHeaderTitle: TextView
    private lateinit var settingsHeaderMeta: TextView
    private lateinit var settingsChevron: TextView
    private lateinit var settingsBody: LinearLayout
    private lateinit var connectedInfoBlock: LinearLayout
    private lateinit var connectedInfoText: TextView
    private lateinit var loudspeakerSwitch: Switch
    private lateinit var loudspeakerDescText: TextView
    private lateinit var lowLatencySwitch: Switch
    private lateinit var lowLatencyDescText: TextView
    private lateinit var showSeekSwitch: Switch
    private lateinit var eqButton: Button

    // Bottom Disconnect button (shown while connected)
    private lateinit var disconnectButton: Button

    private var activePendingRequestId: String? = null
    private var latestMedia: RemoteMediaState = RemoteMediaState()
    private var userSeeking = false
    private var suppressSwitchCallbacks = false
    private var settingsExpanded = false
    private var networkCallbackRegistered = false
    private var hasSystemEqualizer = false

    // Unified Auspix palette (prioritizing Android dark gold / light blue)
    private var darkMode: Boolean = true
    private var bgColor: Int = 0
    private var cardBgColor: Int = 0
    private var elevatedColor: Int = 0
    private var cardBorderColor: Int = 0
    private var textColor: Int = 0
    private var dimColor: Int = 0
    private var accentColor: Int = 0
    private var accentInkColor: Int = 0
    private var liveColor: Int = 0
    private var warnColor: Int = 0
    private var dangerColor: Int = 0

    private val uiHandler = Handler(Looper.getMainLooper())
    private val progressTicker = object : Runnable {
        override fun run() {
            updateSeekProgressOnly()
            if (latestMedia.isPlaying && SpeakerService.currentState is SpeakerState.Connected) {
                uiHandler.postDelayed(this, 500L)
            }
        }
    }

    private val stateListener: (SpeakerState) -> Unit = { st -> renderState(st) }
    private val approvalListener: (PendingApproval?) -> Unit = { p -> renderPendingApproval(p) }
    private val mediaListener: (RemoteMediaState) -> Unit = { m ->
        latestMedia = m
        renderMediaState(m)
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
        hasSystemEqualizer = buildEqualizerIntent().resolveActivity(packageManager) != null

        initPalette()

        val scroll = ScrollView(this).apply {
            setBackgroundColor(bgColor)
            isFillViewport = true
        }

        val basePadH = dp(18)
        val basePadTop = dp(20)
        val basePadBottom = dp(24)

        rootContainer = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(basePadH, basePadTop, basePadH, basePadBottom)
        }

        // Edge-to-edge WindowInsets handling for Android 15 (targetSdk 35).
        rootContainer.setOnApplyWindowInsetsListener { view, insets ->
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

        buildHeader(rootContainer)
        buildApprovalCard(rootContainer)
        buildSetupGroup(rootContainer)
        buildConnectedGroup(rootContainer)
        buildSettingsAccordion(rootContainer)
        buildDisconnectButton(rootContainer)

        scroll.addView(rootContainer)
        setContentView(scroll)

        syncSettingsSwitches()
        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        handleAutoStart(intent)
    }

    private fun initPalette() {
        val nightFlags = resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK
        darkMode = nightFlags != Configuration.UI_MODE_NIGHT_NO

        if (darkMode) {
            bgColor = Color.parseColor("#121418")
            cardBgColor = Color.parseColor("#1B1E24")
            elevatedColor = Color.parseColor("#232730")
            cardBorderColor = Color.parseColor("#2D323B")
            textColor = Color.parseColor("#F2F4F8")
            dimColor = Color.parseColor("#9AA3B2")
            accentColor = Color.parseColor("#FFD60A")
            accentInkColor = Color.parseColor("#121418")
            liveColor = Color.parseColor("#34C759")
            warnColor = Color.parseColor("#E5A93B")
            dangerColor = Color.parseColor("#D94A4A")
        } else {
            bgColor = Color.parseColor("#F5F6F8")
            cardBgColor = Color.WHITE
            elevatedColor = Color.parseColor("#ECEFF4")
            cardBorderColor = Color.parseColor("#DCDFE6")
            textColor = Color.parseColor("#14161A")
            dimColor = Color.parseColor("#5C6470")
            accentColor = Color.parseColor("#1E66F5")
            accentInkColor = Color.WHITE
            liveColor = Color.parseColor("#16A34A")
            warnColor = Color.parseColor("#D97706")
            dangerColor = Color.parseColor("#DC2626")
        }
    }

    private fun buildHeader(root: LinearLayout) {
        val header = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            background = makeCardBackground()
            setPadding(dp(16), dp(14), dp(16), dp(14))
        }

        val brandCol = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
        }
        val title = TextView(this).apply {
            text = getString(R.string.app_name)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 21f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        headerSubtitle = TextView(this).apply {
            text = getString(R.string.subtitle)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
        }
        brandCol.addView(title, matchWrap())
        brandCol.addView(headerSubtitle, matchWrap().apply { topMargin = dp(2) })

        header.addView(brandCol, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(10)
        })

        statusPillDrawable = GradientDrawable().apply {
            setColor(elevatedColor)
            setStroke(dp(1), cardBorderColor)
            cornerRadius = dp(999).toFloat()
        }
        statusPill = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            background = statusPillDrawable
            setPadding(dp(11), dp(6), dp(11), dp(6))
        }

        statusDotDrawable = GradientDrawable().apply {
            shape = GradientDrawable.OVAL
            setColor(dimColor)
        }
        statusDot = View(this).apply {
            background = statusDotDrawable
        }
        statusPill.addView(statusDot, LinearLayout.LayoutParams(dp(8), dp(8)).apply {
            marginEnd = dp(7)
        })

        statusPillText = TextView(this).apply {
            text = "Stopped"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(dimColor)
        }
        statusPill.addView(statusPillText, wrapWrap())

        header.addView(statusPill, wrapWrap())
        root.addView(header, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildApprovalCard(root: LinearLayout) {
        approvalCard = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(2), accentColor)
                cornerRadius = dp(14).toFloat()
            }
            setPadding(dp(16), dp(16), dp(16), dp(16))
        }

        val approvalTitle = TextView(this).apply {
            text = "Allow PC to connect?"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        approvalCard.addView(approvalTitle)

        approvalBodyText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
            setTextColor(dimColor)
        }
        approvalCard.addView(approvalBodyText, matchWrap().apply { topMargin = dp(5); bottomMargin = dp(14) })

        val actions = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        val denyBtn = makeElevatedButton("Deny", 14f) { respondApproval(false) }
        val allowBtn = makeAccentButton("Allow", 14f) { respondApproval(true) }

        actions.addView(denyBtn, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(8)
        })
        actions.addView(allowBtn, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        approvalCard.addView(actions)

        root.addView(approvalCard, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildSetupGroup(root: LinearLayout) {
        setupGroup = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
        }

        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = makeCardBackground()
            setPadding(dp(18), dp(18), dp(18), dp(18))
        }

        card.addView(makeSectionLabel("WI-FI ADDRESS"), wrapWrap())
        addressText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 19f)
            typeface = Typeface.MONOSPACE
            setTextColor(textColor)
            setTextIsSelectable(true)
        }
        card.addView(addressText, wrapWrap().apply { topMargin = dp(4) })

        card.addView(makeSectionLabel("6-DIGIT WI-FI PIN"), wrapWrap().apply { topMargin = dp(16) })

        val pinRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        pinText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 26f)
            typeface = Typeface.create(Typeface.MONOSPACE, Typeface.BOLD)
            setTextColor(accentColor)
            setTextIsSelectable(true)
        }
        pinRow.addView(pinText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        val rotatePinButton = makeElevatedButton("New PIN", 12f) {
            pairingStore.rotatePin()
            refreshSecurityInfo()
        }
        pinRow.addView(rotatePinButton, wrapWrap())
        card.addView(pinRow, matchWrap().apply { topMargin = dp(4) })

        // Subtle divider
        card.addView(makeDivider(), dividerParams(topDp = 14, bottomDp = 12))

        val trustedRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        trustedText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        trustedRow.addView(trustedText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        forgetTrustedButton = makeElevatedButton("Forget", 12f) {
            pairingStore.clearTrustedClients()
            refreshSecurityInfo()
        }
        trustedRow.addView(forgetTrustedButton, wrapWrap())
        card.addView(trustedRow, matchWrap())

        // Mic permission banner (only visible when RECORD_AUDIO is not granted)
        micWarningRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            visibility = View.GONE
        }
        val micWarnText = TextView(this).apply {
            text = "Mic permission needed for Mic / Both mode"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(warnColor)
        }
        micWarningRow.addView(micWarnText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(8)
        })
        val grantMicBtn = makeElevatedButton("Allow Mic", 12f) {
            requestPermissions(arrayOf(Manifest.permission.RECORD_AUDIO), REQ_MIC_ONLY)
        }
        micWarningRow.addView(grantMicBtn, wrapWrap())
        card.addView(micWarningRow, matchWrap().apply { topMargin = dp(10) })

        errorBannerText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dangerColor)
            visibility = View.GONE
        }
        card.addView(errorBannerText, matchWrap().apply { topMargin = dp(10) })

        primaryActionDrawable = GradientDrawable().apply {
            cornerRadius = dp(12).toFloat()
        }
        primaryActionButton = Button(this).apply {
            text = "Start Auspix"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(18), dp(14), dp(18), dp(14))
            background = primaryActionDrawable
            setOnClickListener { onToggleClicked() }
        }
        card.addView(primaryActionButton, matchWrap().apply { topMargin = dp(16) })

        val hint = TextView(this).apply {
            text = "USB connects automatically over ADB. On Wi-Fi, enter the PIN on your PC."
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(hint, matchWrap().apply { topMargin = dp(12) })

        setupGroup.addView(card, matchWrap())
        root.addView(setupGroup, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildConnectedGroup(root: LinearLayout) {
        connectedGroup = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
        }

        val playerCard = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = makeCardBackground()
            setPadding(dp(18), dp(18), dp(18), dp(18))
        }

        // Top row: Player name + audio spec chip
        val topMeta = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        mediaPlayerText = TextView(this).apply {
            text = "PC Media"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(accentColor)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
        }
        topMeta.addView(mediaPlayerText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(8)
        })

        audioSpecBadge = TextView(this).apply {
            text = "48 kHz · System EQ"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            setTextColor(dimColor)
            background = GradientDrawable().apply {
                setColor(elevatedColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(999).toFloat()
            }
            setPadding(dp(10), dp(4), dp(10), dp(4))
        }
        topMeta.addView(audioSpecBadge, wrapWrap())
        playerCard.addView(topMeta, matchWrap())

        mediaTitleText = TextView(this).apply {
            text = "Streaming PC Audio"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 19f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
            maxLines = 2
            ellipsize = TextUtils.TruncateAt.END
        }
        playerCard.addView(mediaTitleText, matchWrap().apply { topMargin = dp(10) })

        mediaArtistText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
            setTextColor(dimColor)
            maxLines = 1
            ellipsize = TextUtils.TruncateAt.END
            visibility = View.GONE
        }
        playerCard.addView(mediaArtistText, matchWrap().apply { topMargin = dp(3) })

        // Optional Seek timeline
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
        seekSection.addView(seekBar, matchWrap().apply { topMargin = dp(14) })

        val timeRow = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        posTimeText = TextView(this).apply {
            text = "0:00"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            typeface = Typeface.MONOSPACE
            setTextColor(dimColor)
        }
        durTimeText = TextView(this).apply {
            text = "0:00"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            typeface = Typeface.MONOSPACE
            setTextColor(dimColor)
            gravity = Gravity.END
        }
        timeRow.addView(posTimeText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        timeRow.addView(durTimeText, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        seekSection.addView(timeRow, matchWrap().apply { topMargin = dp(2) })
        playerCard.addView(seekSection, matchWrap())

        // Primary transport row: Prev · Play/Pause · Next
        val primaryRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }
        prevButton = makeElevatedButton("Prev", 13f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_PREVIOUS)
        }
        playPauseButton = makeAccentButton("Play / Pause", 15f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_PLAY_PAUSE)
        }
        nextButton = makeElevatedButton("Next", 13f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_NEXT)
        }

        primaryRow.addView(prevButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(8)
        })
        primaryRow.addView(playPauseButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1.8f).apply {
            marginEnd = dp(8)
        })
        primaryRow.addView(nextButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        playerCard.addView(primaryRow, matchWrap().apply { topMargin = dp(16) })

        // Secondary optional seek jump row: -10s · +10s
        seekJumpRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            visibility = View.GONE
        }
        rewindButton = makeElevatedButton("-10s", 12f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_SEEK_RELATIVE, -SEEK_STEP_US)
        }
        forwardButton = makeElevatedButton("+10s", 12f) {
            SpeakerService.sendMediaCommand(AuspixProtocol.MEDIA_CMD_SEEK_RELATIVE, SEEK_STEP_US)
        }
        seekJumpRow.addView(rewindButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f).apply {
            marginEnd = dp(8)
        })
        seekJumpRow.addView(forwardButton, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        playerCard.addView(seekJumpRow, matchWrap().apply { topMargin = dp(8) })

        // Contextual 1-tap quick bar (Loudspeaker pill in Both mode, Equalizer pill in Speaker mode)
        quickActionRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            visibility = View.GONE
        }
        quickLoudspeakerDrawable = GradientDrawable().apply {
            cornerRadius = dp(10).toFloat()
        }
        quickLoudspeakerBtn = Button(this).apply {
            text = "Loudspeaker: Off"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(12), dp(10), dp(12), dp(10))
            background = quickLoudspeakerDrawable
            visibility = View.GONE
            setOnClickListener {
                val nextVal = !settingsStore.loudspeakerInBothMode
                settingsStore.loudspeakerInBothMode = nextVal
                syncSettingsSwitches()
                SpeakerService.setLoudspeakerEnabled(nextVal)
            }
        }
        quickEqBtn = makeElevatedButton("Phone Equalizer", 13f) {
            openSystemEqualizer()
        }.apply {
            visibility = View.GONE
        }

        quickActionRow.addView(quickLoudspeakerBtn, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        quickActionRow.addView(quickEqBtn, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))
        playerCard.addView(quickActionRow, matchWrap().apply { topMargin = dp(12) })

        connectedGroup.addView(playerCard, matchWrap())
        root.addView(connectedGroup, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildSettingsAccordion(root: LinearLayout) {
        val accordionCard = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = makeCardBackground()
        }

        val headerRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            setPadding(dp(18), dp(14), dp(18), dp(14))
            setOnClickListener { toggleSettingsAccordion() }
        }

        settingsHeaderTitle = TextView(this).apply {
            text = "Settings"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        headerRow.addView(settingsHeaderTitle, LinearLayout.LayoutParams(0, LinearLayout.LayoutParams.WRAP_CONTENT, 1f))

        settingsHeaderMeta = TextView(this).apply {
            text = "System EQ"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        headerRow.addView(settingsHeaderMeta, wrapWrap().apply { marginEnd = dp(8) })

        settingsChevron = TextView(this).apply {
            text = "▾"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            setTextColor(dimColor)
        }
        headerRow.addView(settingsChevron, wrapWrap())
        accordionCard.addView(headerRow, matchWrap())

        settingsBody = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
            setPadding(dp(18), 0, dp(18), dp(16))
        }

        settingsBody.addView(makeDivider(), dividerParams(topDp = 0, bottomDp = 12))

        // Compact Connection info shown inside accordion only while connected.
        connectedInfoBlock = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            visibility = View.GONE
        }
        connectedInfoText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            typeface = Typeface.MONOSPACE
            setTextColor(dimColor)
        }
        connectedInfoBlock.addView(connectedInfoText, matchWrap())
        connectedInfoBlock.addView(makeDivider(), dividerParams(topDp = 12, bottomDp = 12))
        settingsBody.addView(connectedInfoBlock, matchWrap())

        val lsPair = addSwitchRow(
            settingsBody,
            title = "Loudspeaker (Both Mode)",
            subtitle = "Use phone loudspeaker instead of earpiece when Speaker + Mic is active",
            topMarginDp = 0
        ) { checked ->
            settingsStore.loudspeakerInBothMode = checked
            SpeakerService.setLoudspeakerEnabled(checked)
        }
        loudspeakerSwitch = lsPair.first
        loudspeakerDescText = lsPair.second

        val llPair = addSwitchRow(
            settingsBody,
            title = "Low-Latency Mode",
            subtitle = "Off = System EQ & SoundAlive (matches YouTube). On = FastMixer",
            topMarginDp = 12
        ) { checked ->
            settingsStore.lowLatencyMode = checked
            refreshLowLatencySubtitle()
        }
        lowLatencySwitch = llPair.first
        lowLatencyDescText = llPair.second

        val seekPair = addSwitchRow(
            settingsBody,
            title = "Show Seek Controls",
            subtitle = "Show timeline scrubber and ±10s buttons when PC player supports seeking",
            topMarginDp = 12
        ) { checked ->
            settingsStore.showSeekControls = checked
            SpeakerService.onSettingsChanged()
            renderMediaState(latestMedia)
        }
        showSeekSwitch = seekPair.first

        eqButton = makeElevatedButton("Open Phone Equalizer", 13f) {
            openSystemEqualizer()
        }
        eqButton.visibility = if (hasSystemEqualizer) View.VISIBLE else View.GONE
        settingsBody.addView(eqButton, matchWrap().apply { topMargin = dp(14) })

        accordionCard.addView(settingsBody, matchWrap())
        root.addView(accordionCard, matchWrap().apply { bottomMargin = dp(14) })
    }

    private fun buildDisconnectButton(root: LinearLayout) {
        disconnectButton = Button(this).apply {
            text = "Stop Auspix"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(16), dp(13), dp(16), dp(13))
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), dangerColor)
                cornerRadius = dp(12).toFloat()
            }
            setTextColor(dangerColor)
            visibility = View.GONE
            setOnClickListener { stopService(Intent(this@MainActivity, SpeakerService::class.java)) }
        }
        root.addView(disconnectButton, matchWrap())
    }

    private fun toggleSettingsAccordion() {
        TransitionManager.beginDelayedTransition(rootContainer)
        settingsExpanded = !settingsExpanded
        settingsBody.visibility = if (settingsExpanded) View.VISIBLE else View.GONE
        settingsChevron.text = if (settingsExpanded) "▴" else "▾"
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

        val textCol = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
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

    private fun makeSectionLabel(label: String): TextView {
        return TextView(this).apply {
            text = label
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 11f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(dimColor)
            letterSpacing = 0.06f
        }
    }

    private fun makeDivider(): View {
        return View(this).apply {
            setBackgroundColor(cardBorderColor)
        }
    }

    private fun dividerParams(topDp: Int = 0, bottomDp: Int = 0): LinearLayout.LayoutParams {
        return LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, dp(1)).apply {
            if (topDp > 0) topMargin = dp(topDp)
            if (bottomDp > 0) bottomMargin = dp(bottomDp)
        }
    }

    private fun makeCardBackground(): GradientDrawable {
        return GradientDrawable().apply {
            setColor(cardBgColor)
            setStroke(dp(1), cardBorderColor)
            cornerRadius = dp(14).toFloat()
        }
    }

    private fun makeElevatedButton(label: String, textSizeSp: Float, onClick: () -> Unit): Button {
        return Button(this).apply {
            text = label
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, textSizeSp)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(12), dp(10), dp(12), dp(10))
            minWidth = 0
            minimumWidth = 0
            background = GradientDrawable().apply {
                setColor(elevatedColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(10).toFloat()
            }
            setTextColor(textColor)
            setOnClickListener { onClick() }
        }
    }

    private fun makeAccentButton(label: String, textSizeSp: Float, onClick: () -> Unit): Button {
        return Button(this).apply {
            text = label
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, textSizeSp)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(14), dp(11), dp(14), dp(11))
            minWidth = 0
            minimumWidth = 0
            background = GradientDrawable().apply {
                setColor(accentColor)
                cornerRadius = dp(10).toFloat()
            }
            setTextColor(accentInkColor)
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
        settingsHeaderMeta.text = if (settingsStore.lowLatencyMode) "Low Latency" else "System EQ"
        lowLatencyDescText.text = when {
            pendingChange -> "Takes effect on next connection"
            settingsStore.lowLatencyMode -> "FastMixer active (lowest delay, skips phone EQ)"
            else -> "Off = System EQ & SoundAlive (matches YouTube)"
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
        TransitionManager.beginDelayedTransition(rootContainer)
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
        if (!connected) {
            uiHandler.removeCallbacks(progressTicker)
            return
        }

        if (!media.hasPlayer) {
            mediaPlayerText.text = "PC Media"
            mediaTitleText.text = "No active media player"
            mediaArtistText.visibility = View.GONE
            seekSection.visibility = View.GONE
            seekJumpRow.visibility = View.GONE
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
        seekJumpRow.visibility = if (seekEnabled) View.VISIBLE else View.GONE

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
        val formattedPin = "${pin.substring(0, 3)} ${pin.substring(3, 6)}"
        pinText.text = formattedPin
        val count = pairingStore.trustedCount()
        trustedText.text = if (count == 0) "Trusted PCs: None" else "Trusted PCs: $count"
        forgetTrustedButton.visibility = if (count > 0) View.VISIBLE else View.GONE

        val ip = NetUtils.localWifiIPv4()
        val addr = if (ip == "No Wi-Fi") ip else "$ip:${SpeakerService.DEFAULT_PORT}"
        connectedInfoText.text = "Wi-Fi: $addr\nPIN:   $formattedPin  ·  Trusted PCs: $count"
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
        refreshSecurityInfo()
    }

    private fun refreshMicStatus() {
        micWarningRow.visibility = if (hasMicPermission()) View.GONE else View.VISIBLE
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
        TransitionManager.beginDelayedTransition(rootContainer)
        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        refreshLowLatencySubtitle()

        when (state) {
            is SpeakerState.Stopped -> {
                headerSubtitle.text = getString(R.string.subtitle)
                styleStatusPill("Stopped", dimColor, elevatedColor, cardBorderColor)
                setupGroup.visibility = View.VISIBLE
                connectedGroup.visibility = View.GONE
                connectedInfoBlock.visibility = View.GONE
                disconnectButton.visibility = View.GONE
                settingsHeaderTitle.text = "Settings"
                errorBannerText.visibility = View.GONE

                primaryActionButton.text = "Start Auspix"
                primaryActionDrawable.setColor(accentColor)
                primaryActionDrawable.setStroke(dp(1), accentColor)
                primaryActionButton.setTextColor(accentInkColor)
                loudspeakerDescText.text = "Use phone loudspeaker instead of earpiece when Speaker + Mic is active"
            }

            is SpeakerState.Waiting -> {
                headerSubtitle.text = "Listening on port ${SpeakerService.DEFAULT_PORT}"
                styleStatusPill("Waiting", warnColor, elevatedColor, cardBorderColor)
                setupGroup.visibility = View.VISIBLE
                connectedGroup.visibility = View.GONE
                connectedInfoBlock.visibility = View.GONE
                disconnectButton.visibility = View.GONE
                settingsHeaderTitle.text = "Settings"
                errorBannerText.visibility = View.GONE

                primaryActionButton.text = "Stop Listening"
                primaryActionDrawable.setColor(elevatedColor)
                primaryActionDrawable.setStroke(dp(1), cardBorderColor)
                primaryActionButton.setTextColor(textColor)
                loudspeakerDescText.text = "Use phone loudspeaker instead of earpiece when Speaker + Mic is active"
            }

            is SpeakerState.Connected -> {
                val routeName = when {
                    state.speakerEnabled && state.micEnabled -> "Speaker + Mic"
                    state.micEnabled -> "Mic"
                    else -> "Speaker"
                }
                headerSubtitle.text = "$routeName · ${state.clientLabel}"
                styleStatusPill("Live", liveColor, tintAlpha(liveColor, 34), tintAlpha(liveColor, 110))

                setupGroup.visibility = View.GONE
                connectedGroup.visibility = View.VISIBLE
                connectedInfoBlock.visibility = View.VISIBLE
                disconnectButton.visibility = View.VISIBLE
                settingsHeaderTitle.text = "Connection & Settings"

                val khz = state.sampleRate / 1000
                audioSpecBadge.text = when {
                    state.speakerEnabled && state.micEnabled -> {
                        if (state.loudspeakerOn) "$khz kHz · Loudspeaker" else "$khz kHz · Call Mode"
                    }
                    state.micEnabled -> "$khz kHz · Mono Mic"
                    else -> if (state.lowLatency) "$khz kHz · Low Latency" else "$khz kHz · System EQ"
                }

                val isBoth = state.speakerEnabled && state.micEnabled
                val showQuickEq = !isBoth && state.speakerEnabled && hasSystemEqualizer
                quickLoudspeakerBtn.visibility = if (isBoth) View.VISIBLE else View.GONE
                quickEqBtn.visibility = if (showQuickEq) View.VISIBLE else View.GONE
                quickActionRow.visibility = if (isBoth || showQuickEq) View.VISIBLE else View.GONE

                if (isBoth) {
                    quickLoudspeakerBtn.text = if (state.loudspeakerOn) "Loudspeaker: On" else "Loudspeaker: Off"
                    if (state.loudspeakerOn) {
                        quickLoudspeakerDrawable.setColor(accentColor)
                        quickLoudspeakerDrawable.setStroke(dp(1), accentColor)
                        quickLoudspeakerBtn.setTextColor(accentInkColor)
                    } else {
                        quickLoudspeakerDrawable.setColor(elevatedColor)
                        quickLoudspeakerDrawable.setStroke(dp(1), cardBorderColor)
                        quickLoudspeakerBtn.setTextColor(textColor)
                    }
                    loudspeakerDescText.text = if (state.loudspeakerOn) {
                        "Active: routing Both mode to built-in loudspeaker"
                    } else {
                        "Active: routing Both mode to earpiece / headset"
                    }
                } else {
                    loudspeakerDescText.text = "Applies when connected in Speaker + Mic (Both) mode"
                }
            }

            is SpeakerState.Error -> {
                headerSubtitle.text = getString(R.string.subtitle)
                styleStatusPill("Error", dangerColor, tintAlpha(dangerColor, 34), tintAlpha(dangerColor, 110))
                setupGroup.visibility = View.VISIBLE
                connectedGroup.visibility = View.GONE
                connectedInfoBlock.visibility = View.GONE
                disconnectButton.visibility = View.GONE
                settingsHeaderTitle.text = "Settings"
                errorBannerText.text = state.message
                errorBannerText.visibility = View.VISIBLE

                primaryActionButton.text = "Stop Auspix"
                primaryActionDrawable.setColor(elevatedColor)
                primaryActionDrawable.setStroke(dp(1), cardBorderColor)
                primaryActionButton.setTextColor(textColor)
            }
        }

        renderMediaState(latestMedia)
    }

    private fun styleStatusPill(label: String, fgColor: Int, bg: Int, border: Int) {
        statusPillText.text = label
        statusPillText.setTextColor(fgColor)
        statusDotDrawable.setColor(fgColor)
        statusPillDrawable.setColor(bg)
        statusPillDrawable.setStroke(dp(1), border)
    }

    private fun tintAlpha(color: Int, alpha: Int): Int {
        return Color.argb(alpha, Color.red(color), Color.green(color), Color.blue(color))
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
