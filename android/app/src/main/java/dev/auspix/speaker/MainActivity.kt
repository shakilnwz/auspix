package dev.auspix.speaker

import android.Manifest
import android.app.Activity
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

    private lateinit var statusDot: View
    private lateinit var statusText: TextView
    private lateinit var addressText: TextView
    private lateinit var formatText: TextView
    private lateinit var micPermText: TextView
    private lateinit var grantMicButton: Button
    private lateinit var toggleButton: Button

    private var accentColor: Int = Color.parseColor("#FFD60A")
    private var textColor: Int = Color.WHITE
    private var dimColor: Int = Color.parseColor("#9BA3B0")
    private var cardBgColor: Int = Color.parseColor("#1D2026")
    private var cardBorderColor: Int = Color.parseColor("#2E333D")
    private var darkMode: Boolean = true

    private val stateListener: (SpeakerState) -> Unit = { st ->
        renderState(st)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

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
            setPadding(dp(24), dp(48), dp(24), dp(32))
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
        ).apply { topMargin = dp(4); bottomMargin = dp(24) })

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
            setTextSize(TypedValue.COMPLEX_UNIT_SP, 22f)
            typeface = Typeface.MONOSPACE
            setTextColor(textColor)
            setTextIsSelectable(true)
        }
        card.addView(addressText, LinearLayout.LayoutParams(
            LinearLayout.LayoutParams.WRAP_CONTENT,
            LinearLayout.LayoutParams.WRAP_CONTENT
        ).apply { topMargin = dp(4) })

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
        ).apply { topMargin = dp(12) })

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
            text = "USB: Plug in cable with USB debugging enabled and connect from Omarchy.\n\nWi-Fi: Tap Start Auspix, then pick Speaker, Mic, or Both from the Omarchy bar."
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
        refreshMicStatus()
        SpeakerService.addListener(stateListener)
    }

    override fun onStop() {
        SpeakerService.removeListener(stateListener)
        super.onStop()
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
            // Start even if optional permissions were denied; speaker still works.
            startSpeakerService()
        } else if (requestCode == REQ_MIC_ONLY && SpeakerService.currentState !is SpeakerState.Stopped && hasMicPermission()) {
            // Refresh running service foreground type to include microphone.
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
