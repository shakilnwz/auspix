import QtQuick
import Quickshell
import Quickshell.Io
import qs.Commons
import qs.Commons as Commons
import qs.Ui
import "Model.js" as Model

BarWidget {
  id: root
  moduleName: "shakilnwz.auspix"

  // Optional overrides for `omarchy agent look plugin --set ...`
  property string previewStatus: ""
  property string previewTarget: ""
  property string previewMode: "usb"
  property string previewDirection: "speaker"

  readonly property string homeDir: Quickshell.env("HOME") || ""
  readonly property string stateDir: (Quickshell.env("XDG_STATE_HOME") || (homeDir ? homeDir + "/.local/state" : "")) + "/auspix"
  readonly property string stateFilePath: stateDir ? stateDir + "/state.json" : ""

  property var scanData: Model.parseScan("")
  property string selectedDirection: "speaker"
  property bool actionBusy: actionProc.running
  property bool scanBusy: scanProc.running
  property string localError: ""
  property string localNotice: ""

  readonly property var fileState: Model.parseState(stateFile.text)
  readonly property var auspixState: {
    if (previewStatus !== "") {
      return {
        status: previewStatus,
        mode: previewMode || "usb",
        direction: Model.normalizeDirection(previewDirection),
        target: Model.sanitizeText(previewTarget || "Pixel 8", 80),
        deviceName: Model.sanitizeText(previewTarget || "Pixel 8", 80),
        error: previewStatus === "error" ? Model.sanitizeText(previewTarget || "Connection failed", 160) : "",
        sampleRate: 48000,
        channels: 2,
        webUrl: previewMode === "web" ? "http://192.168.0.10:48211" : "",
        webPin: previewMode === "web" ? "482913" : "",
        webQr: [],
        pid: 1
      }
    }
    return fileState
  }

  readonly property bool isConnected: auspixState.status === "connected"
  readonly property bool isConnecting: auspixState.status === "connecting"
  readonly property bool isWaiting: auspixState.status === "waiting"
  readonly property bool isAwaitingApproval: auspixState.status === "awaiting_approval"
  readonly property bool isSessionActive: isConnected || isConnecting || isWaiting || isAwaitingApproval
  readonly property bool hasError: auspixState.status === "error" || localError !== ""
  readonly property bool opened: panelLoader.item ? panelLoader.item.opened === true : false
  readonly property bool popoutSwitchClosing: panelLoader.item ? panelLoader.item.popoutSwitchClosing === true : false

  Commons.Translations {
    id: strings
    directory: Qt.resolvedUrl("i18n")
  }

  WatchedFile {
    id: stateFile
    path: root.stateFilePath
  }

  Process {
    id: scanProc
    running: false
    command: ["auspix", "scan", "--json"]
    stdout: StdioCollector {
      waitForEnd: true
      onStreamFinished: {
        root.scanData = Model.parseScan(text)
        if (!root.isSessionActive) {
          root.selectedDirection = root.scanData.lastDirection
        }
        root.syncPanel()
      }
    }
  }

  property string pendingActionKind: ""

  Process {
    id: actionProc
    running: false
    property string errBuf: ""
    stdout: StdioCollector {
      waitForEnd: true
    }
    stderr: StdioCollector {
      waitForEnd: true
      onStreamFinished: actionProc.errBuf = String(text || "").trim()
    }
    onExited: function(exitCode) {
      stateFile.reread()
      if (exitCode !== 0) {
        let msg = Model.sanitizeText(actionProc.errBuf, 160)
        if (msg !== "") root.localError = msg
      } else {
        root.localError = ""
        if (root.pendingActionKind === "install-apk") {
          root.localNotice = strings.t("notice.apkInstalled")
          noticeTimer.restart()
        }
      }
      root.pendingActionKind = ""
      actionProc.errBuf = ""
      if (root.opened) root.refreshScan()
      root.syncPanel()
    }
  }

  Timer {
    id: noticeTimer
    interval: 4000
    repeat: false
    onTriggered: {
      root.localNotice = ""
      root.syncPanel()
    }
  }

  Process {
    id: copyProc
    running: false
    onExited: function(exitCode) {
      if (exitCode === 0) {
        root.localError = ""
        root.localNotice = strings.t("notice.urlCopied")
        noticeTimer.restart()
      } else {
        root.localError = "Failed to copy URL (wl-copy)"
      }
      root.syncPanel()
    }
  }

  Process {
    id: ufwProc
    running: false
  }

  function refreshScan() {
    if (!scanProc.running) scanProc.running = true
    stateFile.reread()
  }

  function runAuspix(kind, args) {
    if (actionProc.running) return
    root.localError = ""
    root.localNotice = ""
    root.pendingActionKind = kind
    actionProc.errBuf = ""
    actionProc.command = ["auspix"].concat(args)
    actionProc.running = true
    syncPanel()
  }

  function connectUsb(serial) {
    var args = ["connect", "--usb", "--direction", root.selectedDirection]
    if (serial && String(serial).trim() !== "") args.push(String(serial).trim())
    runAuspix("connect", args)
  }

  function connectWifi(rawTarget, rawPin) {
    var v = Model.validateWifiHost(rawTarget)
    if (!v.valid) {
      root.localError = strings.t("error.invalidHost")
      syncPanel()
      return false
    }
    var p = Model.validatePin(rawPin)
    if (!p.valid) {
      root.localError = strings.t("error.invalidPin")
      syncPanel()
      return false
    }
    var args = ["connect", "--wifi", v.target, "--direction", root.selectedDirection]
    if (p.pin !== "") {
      args.push("--pin")
      args.push(p.pin)
    }
    runAuspix("connect", args)
    return true
  }

  function setDirection(dir) {
    if (root.isSessionActive && root.auspixState.mode === "web") {
      syncPanel()
      return
    }
    var nextDir = Model.normalizeDirection(dir)
    if (root.selectedDirection === nextDir && !root.isConnected) return
    root.selectedDirection = nextDir
    if (root.isSessionActive) {
      if (root.auspixState.mode === "wifi" && root.auspixState.target !== "") {
        connectWifi(root.auspixState.target, "")
        return
      }
      if (root.auspixState.mode === "usb") {
        connectUsb(root.auspixState.target)
        return
      }
    }
    syncPanel()
  }

  function connectLast() {
    runAuspix("connect", ["connect", "--last"])
  }

  function disconnectAudio() {
    runAuspix("disconnect", ["disconnect"])
  }

  function startWebServer() {
    runAuspix("serve", ["serve"])
  }

  function copyWebUrl(rawUrl) {
    var clean = Model.sanitizeWebUrl(rawUrl)
    if (!clean || copyProc.running) return
    copyProc.command = ["wl-copy", "--", clean]
    copyProc.running = true
  }

  function allowUfwPort(rawUrl) {
    if (ufwProc.running) return
    var spec = Model.buildUfwAllowSpec(rawUrl)
    root.close()
    ufwProc.command = [
      "omarchy-launch-floating-terminal-with-presentation",
      "echo 'Running: " + spec.command + "' && " + spec.command
    ]
    ufwProc.running = true
  }

  function installApk(serial) {
    var args = ["install-apk"]
    if (serial && String(serial).trim() !== "") {
      args.push("--serial")
      args.push(String(serial).trim())
    }
    runAuspix("install-apk", args)
  }

  function open() {
    refreshScan()
    if (panelLoader.item) panelLoader.item.open()
  }

  function close() {
    if (panelLoader.item) panelLoader.item.close()
  }

  function toggle() {
    if (opened) close()
    else open()
  }

  function closeForPopoutSwitch() {
    if (panelLoader.item) panelLoader.item.closeForPopoutSwitch()
  }

  function syncPanel() {
    if (!panelLoader.item) return
    panelLoader.item.bar = root.bar
    panelLoader.item.anchorItem = button
    panelLoader.item.hostWidget = root
    panelLoader.item.settings = root.settings
    panelLoader.item.auspixState = root.auspixState
    panelLoader.item.scanData = root.scanData
    panelLoader.item.selectedDirection = root.selectedDirection
    panelLoader.item.actionBusy = root.actionBusy
    panelLoader.item.scanBusy = root.scanBusy
    panelLoader.item.localError = root.localError
    panelLoader.item.localNotice = root.localNotice
  }

  function routeLabel(dir) {
    if (dir === "mic") return strings.t("route.mic")
    if (dir === "both") return strings.t("route.both")
    return strings.t("route.speaker")
  }

  function barIconGlyph() {
    if (root.isConnected || root.isAwaitingApproval) {
      return root.auspixState.direction === "mic" ? "\u{F036C}" : "\u{F101E}"
    }
    if (root.isWaiting) {
      return "\u{F059F}"
    }
    return "\u{F0952}"
  }

  function buildTooltip() {
    var st = root.auspixState
    var label = Model.sanitizeText(st.deviceName || st.target || "", 60)
    var modeLabel = st.mode === "web"
      ? strings.t("mode.web")
      : (st.mode === "wifi" ? strings.t("mode.wifi") : strings.t("mode.usb"))
    if (st.status === "connected") {
      return strings.t("tooltip.connected").arg(routeLabel(st.direction)).arg(label || modeLabel).arg(modeLabel)
    }
    if (st.status === "waiting") {
      var waitUrl = st.webUrl || label || modeLabel
      var waitPin = st.webPin ? (st.webPin.slice(0, 3) + " " + st.webPin.slice(3)) : ""
      return strings.t("tooltip.waiting").arg(waitUrl).arg(waitPin)
    }
    if (st.status === "awaiting_approval") {
      return strings.t("tooltip.awaitingApproval").arg(label || modeLabel)
    }
    if (st.status === "connecting") {
      return strings.t("tooltip.connecting").arg(label || modeLabel)
    }
    if (st.status === "error") {
      return strings.t("tooltip.error").arg(Model.sanitizeText(st.error || strings.t("status.error"), 80))
    }
    return strings.t("tooltip.disconnected")
  }

  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  onBarChanged: syncPanel()
  onSettingsChanged: syncPanel()
  onAuspixStateChanged: {
    if (root.isSessionActive) {
      root.selectedDirection = root.auspixState.direction
    }
    syncPanel()
  }

  Loader {
    id: panelLoader
    active: true
    source: Qt.resolvedUrl("Panel.qml")
    visible: false
    onLoaded: {
      root.syncPanel()
      Qt.callLater(root.syncPanel)
    }
  }

  WidgetButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    text: root.barIconGlyph()
    active: root.isConnected || root.isAwaitingApproval || root.isWaiting || root.hasError
    dimmed: !root.isSessionActive && !root.hasError
    tooltipText: root.buildTooltip()
    onPressed: function(mouseButton) {
      if (mouseButton === Qt.RightButton) {
        if (root.isSessionActive) root.disconnectAudio()
        else root.connectLast()
      } else {
        root.toggle()
      }
    }
  }
}
