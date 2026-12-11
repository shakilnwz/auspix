package dev.auspix.speaker

import android.Manifest
import android.app.Activity
import android.app.NotificationManager
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.Configuration
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.os.Build
import android.os.Bundle
import android.util.TypedValue
import android.view.Gravity
import android.view.View
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView

class MainActivity : Activity() {

    private companion object {
        const val REQ_RUNTIME_PERMISSIONS = 1001
        const val REQ_MIC_ONLY = 1002
    }

    private lateinit var pairingStore: PairingStore

    private lateinit var approvalCard: LinearLayout
    private lateinit var approvalBodyText: TextView
    private lateinit var approveButton: Button
    private lateinit var denyButton: Button

    private lateinit var statusDot: View
    private lateinit var statusText: TextView
    private lateinit var addressText: TextView
    private lateinit var pinText: TextView
    private lateinit var trustedText: TextView
    private lateinit var forgetTrustedButton: Button
    private lateinit var formatText: TextView
    private lateinit var micPermText: TextView
    private lateinit var grantMicButton: Button
    private lateinit var toggleButton: Button

    private var activePendingRequestId: String? = null
    private var accentColor: Int = Color.parseColor("#FFD60A")
    private var textColor: Int = Color.WHITE
    private var dimColor: Int = Color.parseColor("#9BA3B0")
    private var cardBgColor: Int = Color.parseColor("#1D2026")
    private var cardBorderColor: Int = Color.parseColor("#2E333D")
    private var darkMode: Boolean = true

    private val stateListener: (SpeakerState) -> Unit = { st ->
        renderState(st)
    }

    private val approvalListener: (PendingApproval?) -> Unit = { pending ->
        renderPendingApproval(pending)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        pairingStore = PairingStore(this)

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

        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            gravity = Gravity.CENTER_HORIZONTAL
            setPadding(dp(24), dp(40), dp(24), dp(32))
        }

        val title = TextView(this).apply {
            text = getString(R.string.app_name)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 28f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        root.addView(title, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ))

        val subtitle = TextView(this).apply {
            text = getString(R.string.subtitle)
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            setTextColor(dimColor)
        }
        root.addView(subtitle, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(4); bottomMargin = dp(20) })

        // Pending PC connection approval card (hidden until a new PC requests access).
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
        approvalCard.addView(approvalBodyText, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(6); bottomMargin = dp(14) })

        val approvalActions = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
        }

        denyButton = Button(this).apply {
            text = "Deny"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(textColor)
            setOnClickListener { respondApproval(false) }
        }
        approvalActions.addView(denyButton, LinearLayout.LayoutParams(
            0,
            LinearLayout.LayoutParams.WRAP_CONTENT,
            1f
        ).apply { marginEnd = dp(8) })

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
        approvalActions.addView(approveButton, LinearLayout.LayoutParams(
            0,
            LinearLayout.LayoutParams.WRAP_CONTENT,
            1f
        ))

        approvalCard.addView(approvalActions)
        root.addView(approvalCard, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { bottomMargin = dp(16) })

        val card = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(12).toFloat()
            }
            setPadding(dp(20), dp(20), dp(20), dp(20))
        }

        val statusRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        statusDot = View(this)
        statusRow.addView(statusDot, LinearLayout.LayoutParams(dp(10), dp(10)).apply {
            marginEnd = dp(10)
        })

        statusText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setTextColor(textColor)
        }
        statusRow.addView(statusText, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ))
        card.addView(statusRow)

        val wifiLabel = TextView(this).apply {
            text = "Wi-Fi Address"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(wifiLabel, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(18) })

        addressText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 21f)
            typeface = Typeface.MONOSPACE
            setTextColor(textColor)
            setTextIsSelectable(true)
        }
        card.addView(addressText, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(4) })

        val pinLabel = TextView(this).apply {
            text = "Wi-Fi PIN"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(pinLabel, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(16) })

        val pinRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        pinText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 24f)
            typeface = Typeface.create(Typeface.MONOSPACE, Typeface.BOLD)
            setTextColor(accentColor)
            setTextIsSelectable(true)
        }
        pinRow.addView(pinText, LinearLayout.LayoutParams(
            0,
            LinearLayout.LayoutParams.WRAP_CONTENT,
            1f
        ))

        val rotatePinButton = Button(this).apply {
            text = "New PIN"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setPadding(dp(12), dp(6), dp(12), dp(6))
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(textColor)
            setOnClickListener {
                pairingStore.rotatePin()
                refreshSecurityInfo()
            }
        }
        pinRow.addView(rotatePinButton, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ))
        card.addView(pinRow, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(4) })

        val trustedRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        trustedText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        trustedRow.addView(trustedText, LinearLayout.LayoutParams(
            0,
            LinearLayout.LayoutParams.WRAP_CONTENT,
            1f
        ))

        forgetTrustedButton = Button(this).apply {
            text = "Forget"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setPadding(dp(12), dp(6), dp(12), dp(6))
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(textColor)
            setOnClickListener {
                pairingStore.clearTrustedClients()
                refreshSecurityInfo()
            }
        }
        trustedRow.addView(forgetTrustedButton, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ))
        card.addView(trustedRow, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(12) })

        formatText = TextView(this).apply {
            text = "48 kHz · Speaker / Mic · 16-bit PCM"
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        card.addView(formatText, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(14) })

        val micRow = LinearLayout(this).apply {
            orientation = LinearLayout.HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
        }

        micPermText = TextView(this).apply {
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setTextColor(dimColor)
        }
        micRow.addView(micPermText, LinearLayout.LayoutParams(
            0,
            LinearLayout.LayoutParams.WRAP_CONTENT,
            1f
        ))

        grantMicButton = Button(this).apply {
            text = "Allow Mic"
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f)
            setPadding(dp(12), dp(6), dp(12), dp(6))
            background = GradientDrawable().apply {
                setColor(cardBgColor)
                setStroke(dp(1), cardBorderColor)
                cornerRadius = dp(8).toFloat()
            }
            setTextColor(textColor)
            setOnClickListener {
                requestPermissions(arrayOf(Manifest.permission.RECORD_AUDIO), REQ_MIC_ONLY)
            }
        }
        micRow.addView(grantMicButton, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ))

        card.addView(micRow, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(10) })

        root.addView(card, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { bottomMargin = dp(20) })

        toggleButton = Button(this).apply {
            isAllCaps = false
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f)
            typeface = Typeface.create(Typeface.DEFAULT, Typeface.BOLD)
            setPadding(dp(20), dp(14), dp(20), dp(14))
            setOnClickListener { onToggleClicked() }
        }
        root.addView(toggleButton, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { bottomMargin = dp(20) })

        val hint = TextView(this).apply {
            text = "USB: Plug in cable with USB debugging enabled and connect from Omarchy.\n\nWi-Fi: Enter the 6-digit PIN on your PC and tap Allow for new PCs."
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f)
            setTextColor(dimColor)
        }
        root.addView(hint, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.MATCH_PARENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ))

        scroll.addView(root)
        setContentView(scroll)

        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        handleAutoStart(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleAutoStart(intent)
    }

    override fun onStart() {
        super.onStart()
        refreshAddress()
        refreshSecurityInfo()
        refreshMicStatus()
        SpeakerService.addListener(stateListener)
        SpeakerService.addApprovalListener(approvalListener)
    }

    override fun onStop() {
        SpeakerService.removeListener(stateListener)
        SpeakerService.removeApprovalListener(approvalListener)
        super.onStop()
    }

    private fun respondApproval(allow: Boolean) {
        val reqId = activePendingRequestId ?: return
        SpeakerService.resolveApproval(reqId, allow)
        try {
            val manager = getSystemService(NotificationManager::class.java)
            manager.cancel(102)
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
            val stopIntent = Intent(this, SpeakerService::class.java).apply {
                action = SpeakerService.ACTION_STOP
            }
            startService(stopIntent)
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
            }
            is SpeakerState.Waiting -> {
                statusText.text = "Waiting for PC…"
                formatText.text = "Listening on port ${SpeakerService.DEFAULT_PORT}"
                dotColor = Color.parseColor("#E5A93B")
                toggleButton.text = "Stop Auspix"
                btnBg = cardBgColor
                btnFg = textColor
            }
            is SpeakerState.Connected -> {
                val modeDesc = when {
                    state.speakerEnabled && state.micEnabled -> "Speaker + Mic"
                    state.micEnabled -> "Mic"
                    else -> "Speaker"
                }
                statusText.text = "$modeDesc · ${state.clientLabel}"
                val specDesc = when {
                    state.speakerEnabled && state.micEnabled -> "Stereo out + Mono in"
                    state.micEnabled -> "Mono mic in"
                    else -> "Stereo speaker out"
                }
                formatText.text = "${state.sampleRate / 1000} kHz · $specDesc · 16-bit PCM"
                dotColor = Color.parseColor("#34C759")
                toggleButton.text = "Stop Auspix"
                btnBg = Color.parseColor("#D94A4A")
                btnFg = Color.WHITE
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

        statusDot.background = GradientDrawable().apply {
            shape = GradientDrawable.OVAL
            setColor(dotColor)
        }
        toggleButton.background = GradientDrawable().apply {
            setColor(btnBg)
            setStroke(dp(1), if (state is SpeakerState.Stopped) accentColor else cardBorderColor)
            cornerRadius = dp(10).toFloat()
        }
        toggleButton.setTextColor(btnFg)
    }

    private fun dp(value: Int): Int {
        return TypedValue.applyDimension(
            TypedValue.COMPLEX_UNIT_DIP,
            value.toFloat(),
            resources.displayMetrics
        ).toInt()
    }
}
