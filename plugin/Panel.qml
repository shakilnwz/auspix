import QtQuick
import qs.Commons
import qs.Commons as Commons
import qs.Ui
import "Model.js" as Model

Panel {
  id: root
  moduleName: "shakilnwz.auspix"
  manageIpc: false

  property var anchorItem: null
  property var hostWidget: null
  property var auspixState: Model.defaultState()
  property var scanData: Model.parseScan("")
  property string selectedDirection: "speaker"
  property bool actionBusy: false
  property bool scanBusy: false
  property string localError: ""
  property string localNotice: ""

  readonly property color foreground: Commons.Color.popups.text
  readonly property color background: Commons.Color.popups.background
  readonly property color accent: Commons.Color.accent
  readonly property color urgent: Commons.Color.urgent
  readonly property color dim: Qt.darker(foreground, 1.45)
  readonly property string fontFamily: root.bar ? root.bar.fontFamily : Style.font.family

  readonly property bool isConnected: auspixState.status === "connected"
  readonly property bool isConnecting: auspixState.status === "connecting"
  readonly property bool isWaiting: auspixState.status === "waiting"
  readonly property bool isAwaitingApproval: auspixState.status === "awaiting_approval"
  readonly property bool isSessionActive: isConnected || isConnecting || isWaiting || isAwaitingApproval
  readonly property bool hasError: auspixState.status === "error" || localError !== ""
  readonly property string activeErrorText: localError !== "" ? localError : (auspixState.error || "")
  readonly property string firstReadyUsbSerial: {
    var list = scanData.usb || []
    for (var i = 0; i < list.length; i++) {
      if (list[i].state === "device") return list[i].serial
    }
    return ""
  }

  Commons.Translations {
    id: strings
    directory: Qt.resolvedUrl("i18n")
  }

  function open() {
    root.controller.show()
    syncWifiDraft()
  }

  function close() {
    root.controller.hide()
  }

  function switchPanel(direction) {
    if (root.bar && typeof root.bar.switchPanelFrom === "function")
      return root.bar.switchPanelFrom(root.hostWidget || root, direction)
    return false
  }

  function syncWifiDraft() {
    if (!panel.loadedContent) return
    var field = panel.loadedContent.wifiInput
    if (field && field.text.trim() === "" && scanData.lastWifiHost) {
      field.text = scanData.lastWifiHost
    }
  }

  function hasSavedPinForHost(rawTarget) {
    var h = Model.extractHost(rawTarget)
    return !!(h && scanData.savedPins && scanData.savedPins[h])
  }

  onScanDataChanged: syncWifiDraft()

  function statusSummaryText() {
    if (isConnected) return strings.t("status.connected")
    if (isWaiting) return strings.t("status.waiting")
    if (isAwaitingApproval) return strings.t("status.awaitingApproval")
    if (isConnecting) return strings.t("status.connecting")
    if (hasError) return strings.t("status.error")
    return strings.t("status.disconnected")
  }

  function formatSpecText() {
    if (isWaiting) return strings.t("status.waiting")
    if (isAwaitingApproval) return strings.t("status.awaitingApproval")
    var khz = Commons.I18n.formatNumber(Math.round((auspixState.sampleRate || 48000) / 1000))
    if (auspixState.mode === "web") return strings.t("format.webSpeaker").arg(khz)
    if (auspixState.direction === "mic") return strings.t("format.mic").arg(khz)
    if (auspixState.direction === "both") return strings.t("format.both").arg(khz)
    return strings.t("format.speaker").arg(khz)
  }

  function formattedWebPin() {
    var pin = String(auspixState.webPin || "")
    if (pin.length === 6) return pin.slice(0, 3) + " " + pin.slice(3)
    return pin
  }

  function quickToggle() {
    if (!hostWidget) return
    if (isSessionActive) {
      hostWidget.disconnectAudio()
      return
    }
    if (firstReadyUsbSerial !== "") {
      hostWidget.connectUsb(firstReadyUsbSerial)
      return
    }
    var field = panel.loadedContent ? panel.loadedContent.wifiInput : null
    var pinField = panel.loadedContent ? panel.loadedContent.pinInput : null
    var draft = field ? field.text.trim() : ""
    var pinDraft = pinField ? pinField.text : ""
    if (draft !== "") {
      hostWidget.connectWifi(draft, pinDraft)
      return
    }
    if (scanData.wifi && scanData.wifi.length > 0) {
      hostWidget.connectWifi(scanData.wifi[0].host + ":" + scanData.wifi[0].port, pinDraft)
      return
    }
    if (scanData.lastWifiHost) {
      hostWidget.connectWifi(scanData.lastWifiHost, pinDraft)
      return
    }
    if (field) field.forceActiveFocus()
  }

  KeyboardPanel {
    id: panel
    anchorItem: root.anchorItem
    owner: root.hostWidget || root
    bar: root.bar
    open: root.opened
    focusTarget: panel.loadedContent ? panel.loadedContent.keyCatcherItem : null
    contentWidth: panel.fittedContentWidth(Style.space(360))
    contentHeight: panel.fittedContentHeight(panel.loadedContentHeight)

    content: Component {
      PanelKeyCatcher {
        id: keyCatcher
        implicitHeight: contentColumn.implicitHeight
        blocked: wifiField.activeFocus || pinField.activeFocus || devicePinFocused

        property bool devicePinFocused: false

        property alias keyCatcherItem: keyCatcher
        property alias wifiInput: wifiField
        property alias pinInput: pinField

        Component.onCompleted: root.syncWifiDraft()

        onCloseRequested: root.close()
        onTabRequested: function(direction) { root.switchPanel(direction) }
        onTextKey: function(t) {
          if (t === "r" && root.hostWidget) root.hostWidget.refreshScan()
        }

        Column {
          id: contentColumn
          width: parent.width
          spacing: Style.space(10)

          // Header: title + status subtitle on the left, refresh + switch on the right.
          Item {
            width: parent.width
            height: Math.max(headerTitles.implicitHeight, headerActions.implicitHeight)

            Column {
              id: headerTitles
              anchors.left: parent.left
              anchors.verticalCenter: parent.verticalCenter
              spacing: Style.space(2)

              Text {
                textFormat: Text.PlainText
                text: strings.t("app.name")
                color: root.foreground
                font.family: root.fontFamily
                font.pixelSize: Style.font.subtitle
                font.bold: true
              }

              Text {
                textFormat: Text.PlainText
                text: root.statusSummaryText()
                color: root.hasError ? root.urgent : ((root.isConnected || root.isWaiting || root.isAwaitingApproval) ? root.accent : root.dim)
                font.family: root.fontFamily
                font.pixelSize: Style.font.caption
              }
            }

            Row {
              id: headerActions
              anchors.right: parent.right
              anchors.verticalCenter: parent.verticalCenter
              spacing: Style.space(8)

              PanelActionButton {
                anchors.verticalCenter: parent.verticalCenter
                iconText: "\u{F0450}"
                tooltipText: strings.t("action.refresh")
                foreground: root.foreground
                fontFamily: root.fontFamily
                enabled: !root.scanBusy
                bordered: true
                onClicked: if (root.hostWidget) root.hostWidget.refreshScan()
              }

              ToggleSwitch {
                anchors.verticalCenter: parent.verticalCenter
                checked: root.isSessionActive
                busy: root.actionBusy || root.isConnecting || root.isAwaitingApproval
                foreground: root.foreground
                accent: root.accent
                onToggled: root.quickToggle()
              }
            }
          }

          // Active stream / approval / error / notice card.
          BorderSurface {
            id: statusCard
            width: parent.width
            visible: root.isSessionActive || root.hasError || root.localNotice !== ""
            padding: Style.space(10)
            radius: Style.cornerRadius
            color: Style.normalFillFor(root.foreground, root.accent)
            borderSpec: Border.controlSpec((root.isConnected || root.isWaiting || root.isAwaitingApproval) ? "selected" : "normal", root.foreground, root.accent)
            implicitHeight: statusCardCol.implicitHeight + contentTopInset + contentBottomInset

            Column {
              id: statusCardCol
              x: statusCard.contentLeftInset
              y: statusCard.contentTopInset
              width: statusCard.width - statusCard.contentLeftInset - statusCard.contentRightInset
              spacing: Style.space(6)

              Item {
                width: parent.width
                height: Math.max(activeMeta.implicitHeight, disconnectBtn.visible ? disconnectBtn.implicitHeight : 0)
                visible: root.isSessionActive

                Row {
                  id: activeMeta
                  anchors.left: parent.left
                  anchors.right: disconnectBtn.left
                  anchors.rightMargin: Style.space(8)
                  anchors.verticalCenter: parent.verticalCenter
                  spacing: Style.space(8)

                  Text {
                    anchors.verticalCenter: parent.verticalCenter
                    textFormat: Text.PlainText
                    text: root.auspixState.mode === "web"
                      ? "\u{F059F}"
                      : (root.auspixState.direction === "mic"
                        ? "\u{F036C}"
                        : (root.auspixState.mode === "wifi" ? "\u{F0815}" : "\u{F0553}"))
                    color: (root.isConnected || root.isWaiting || root.isAwaitingApproval) ? root.accent : root.foreground
                    font.family: root.fontFamily
                    font.pixelSize: Style.font.icon
                  }

                  Column {
                    width: parent.width - Style.space(26)
                    spacing: Style.space(1)

                    Text {
                      width: parent.width
                      textFormat: Text.PlainText
                      elide: Text.ElideRight
                      text: root.auspixState.deviceName || root.auspixState.webUrl || root.auspixState.target || strings.t("mode.usb")
                      color: root.foreground
                      font.family: root.fontFamily
                      font.pixelSize: Style.font.body
                      font.bold: true
                    }

                    Text {
                      width: parent.width
                      textFormat: Text.PlainText
                      elide: Text.ElideRight
                      text: root.formatSpecText()
                      color: (root.isWaiting || root.isAwaitingApproval) ? root.accent : root.dim
                      font.family: root.fontFamily
                      font.pixelSize: Style.font.caption
                    }
                  }
                }

                Button {
                  id: disconnectBtn
                  anchors.right: parent.right
                  anchors.verticalCenter: parent.verticalCenter
                  visible: root.isSessionActive
                  text: root.auspixState.mode === "web" ? strings.t("action.stopWeb") : strings.t("action.disconnect")
                  bordered: true
                  enabled: !root.actionBusy || root.isAwaitingApproval || root.isWaiting
                  foreground: root.foreground
                  accent: root.accent
                  fontFamily: root.fontFamily
                  fontSize: Style.font.bodySmall
                  onClicked: if (root.hostWidget) root.hostWidget.disconnectAudio()
                }
              }

              Column {
                width: parent.width
                visible: root.auspixState.mode === "web" && (root.isWaiting || root.isConnected)
                spacing: Style.space(6)

                Rectangle {
                  anchors.horizontalCenter: parent.horizontalCenter
                  visible: root.isWaiting && root.auspixState.webQr && root.auspixState.webQr.length > 0
                  width: 136
                  height: 136
                  radius: Style.cornerRadius
                  color: "#FFFFFF"

                  Canvas {
                    id: qrCanvas
                    anchors.fill: parent
                    anchors.margins: 8
                    onPaint: {
                      var ctx = getContext("2d")
                      ctx.fillStyle = "#FFFFFF"
                      ctx.fillRect(0, 0, width, height)
                      var rows = root.auspixState.webQr || []
                      var n = rows.length
                      if (n === 0) return
                      var cell = Math.floor(Math.min(width, height) / n)
                      if (cell < 1) cell = 1
                      var ox = Math.floor((width - cell * n) / 2)
                      var oy = Math.floor((height - cell * n) / 2)
                      ctx.fillStyle = "#111111"
                      for (var r = 0; r < n; r++) {
                        var row = rows[r]
                        for (var c = 0; c < n; c++) {
                          if (row.charAt(c) === "1") {
                            ctx.fillRect(ox + c * cell, oy + r * cell, cell, cell)
                          }
                        }
                      }
                    }
                    Component.onCompleted: requestPaint()
                    Connections {
                      target: root
                      function onAuspixStateChanged() { qrCanvas.requestPaint() }
                    }
                  }
                }

                Item {
                  width: parent.width
                  visible: root.auspixState.webUrl !== ""
                  height: Math.max(webUrlMeta.implicitHeight, copyUrlBtn.implicitHeight)

                  Column {
                    id: webUrlMeta
                    anchors.left: parent.left
                    anchors.right: copyUrlBtn.left
                    anchors.rightMargin: Style.space(8)
                    anchors.verticalCenter: parent.verticalCenter
                    spacing: Style.space(1)

                    Text {
                      width: parent.width
                      textFormat: Text.PlainText
                      elide: Text.ElideMiddle
                      text: root.auspixState.webUrl
                      color: root.foreground
                      font.family: root.fontFamily
                      font.pixelSize: Style.font.bodySmall
                    }

                    Text {
                      width: parent.width
                      visible: root.auspixState.webPin !== ""
                      textFormat: Text.PlainText
                      text: strings.t("web.pinLabel").arg(root.formattedWebPin())
                      color: root.accent
                      font.family: root.fontFamily
                      font.pixelSize: Style.font.bodySmall
                      font.bold: true
                    }
                  }

                  Button {
                    id: copyUrlBtn
                    anchors.right: parent.right
                    anchors.verticalCenter: parent.verticalCenter
                    text: strings.t("action.copyUrl")
                    bordered: true
                    foreground: root.foreground
                    accent: root.accent
                    fontFamily: root.fontFamily
                    fontSize: Style.font.bodySmall
                    onClicked: if (root.hostWidget) root.hostWidget.copyWebUrl(root.auspixState.webUrl)
                  }
                }

                Text {
                  width: parent.width
                  visible: root.isWaiting
                  textFormat: Text.PlainText
                  wrapMode: Text.WordWrap
                  text: strings.t("web.activeHint")
                  color: root.dim
                  font.family: root.fontFamily
                  font.pixelSize: Style.font.caption
                }

                Button {
                  width: parent.width
                  visible: root.isWaiting
                  text: strings.t("action.allowUfw").arg(Model.extractWebPort(root.auspixState.webUrl))
                  bordered: true
                  foreground: root.foreground
                  accent: root.accent
                  fontFamily: root.fontFamily
                  fontSize: Style.font.bodySmall
                  onClicked: if (root.hostWidget) root.hostWidget.allowUfwPort(root.auspixState.webUrl)
                }
              }

              Text {
                width: parent.width
                visible: root.hasError
                textFormat: Text.PlainText
                wrapMode: Text.WordWrap
                text: root.activeErrorText
                color: root.urgent
                font.family: root.fontFamily
                font.pixelSize: Style.font.bodySmall
              }

              Text {
                width: parent.width
                visible: root.localNotice !== "" && !root.hasError
                textFormat: Text.PlainText
                wrapMode: Text.WordWrap
                text: root.localNotice
                color: root.accent
                font.family: root.fontFamily
                font.pixelSize: Style.font.bodySmall
              }
            }
          }

          PanelSeparator {
            width: parent.width
            foreground: root.foreground
          }

          // Audio route selector (Speaker / Mic / Both)
          PanelSectionHeader {
            width: parent.width
            text: strings.t("section.route")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }

          ButtonGroup {
            width: parent.width
            focusable: false
            enabled: !(root.isSessionActive && root.auspixState.mode === "web")
            opacity: enabled ? 1.0 : 0.45
            foreground: root.foreground
            background: root.background
            accent: root.accent
            fontFamily: root.fontFamily
            fontSize: Style.font.bodySmall
            value: root.selectedDirection
            options: [
              { value: "speaker", label: strings.t("route.speaker"), icon: "\u{F04C3}" },
              { value: "mic", label: strings.t("route.mic"), icon: "\u{F036C}" },
              { value: "both", label: strings.t("route.both"), icon: "\u{F02CE}" }
            ]
            onChanged: function(val) {
              if (!root.actionBusy && !(root.isSessionActive && root.auspixState.mode === "web") && root.hostWidget) {
                root.hostWidget.setDirection(val)
              }
            }
          }

          PanelSeparator {
            width: parent.width
            foreground: root.foreground
          }

          // USB section
          PanelSectionHeader {
            width: parent.width
            text: strings.t("section.usb")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }

          Repeater {
            model: root.scanData.usb || []

            delegate: Item {
              required property var modelData
              width: contentColumn.width
              height: Math.max(usbLabelRow.implicitHeight, usbConnectBtn.implicitHeight)

              readonly property bool ready: modelData.state === "device"

              Row {
                id: usbLabelRow
                anchors.left: parent.left
                anchors.right: usbConnectBtn.left
                anchors.rightMargin: Style.space(8)
                anchors.verticalCenter: parent.verticalCenter
                spacing: Style.space(8)

                Text {
                  anchors.verticalCenter: parent.verticalCenter
                  textFormat: Text.PlainText
                  text: "\u{F0553}"
                  color: ready ? root.foreground : root.dim
                  font.family: root.fontFamily
                  font.pixelSize: Style.font.icon
                }

                Column {
                  width: parent.width - Style.space(26)
                  spacing: Style.space(1)

                  Text {
                    width: parent.width
                    textFormat: Text.PlainText
                    elide: Text.ElideRight
                    text: modelData.label
                    color: root.foreground
                    font.family: root.fontFamily
                    font.pixelSize: Style.font.body
                  }

                  Text {
                    width: parent.width
                    visible: !ready
                    textFormat: Text.PlainText
                    elide: Text.ElideRight
                    text: modelData.state === "unauthorized"
                      ? strings.t("usb.unauthorized")
                      : strings.t("usb.offline")
                    color: root.urgent
                    font.family: root.fontFamily
                    font.pixelSize: Style.font.caption
                  }
                }
              }

              Button {
                id: usbConnectBtn
                anchors.right: parent.right
                anchors.verticalCenter: parent.verticalCenter
                text: strings.t("action.connect")
                bordered: true
                enabled: ready && !root.actionBusy
                foreground: root.foreground
                accent: root.accent
                fontFamily: root.fontFamily
                fontSize: Style.font.bodySmall
                onClicked: if (root.hostWidget) root.hostWidget.connectUsb(modelData.serial)
              }
            }
          }

          Text {
            width: parent.width
            visible: !(root.scanData.usb && root.scanData.usb.length > 0)
            textFormat: Text.PlainText
            wrapMode: Text.WordWrap
            text: root.scanData.adbError !== "" ? root.scanData.adbError : strings.t("usb.empty")
            color: root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.bodySmall
          }

          Button {
            width: parent.width
            visible: root.scanData.apkExists && root.firstReadyUsbSerial !== ""
            text: root.actionBusy && root.hostWidget && root.hostWidget.pendingActionKind === "install-apk"
              ? strings.t("action.installingApk")
              : strings.t("action.installApk")
            iconText: "\u{F01DA}"
            bordered: true
            enabled: !root.actionBusy
            foreground: root.foreground
            accent: root.accent
            fontFamily: root.fontFamily
            fontSize: Style.font.bodySmall
            onClicked: if (root.hostWidget) root.hostWidget.installApk(root.firstReadyUsbSerial)
          }

          PanelSeparator {
            width: parent.width
            foreground: root.foreground
          }

          // Wi-Fi section
          PanelSectionHeader {
            width: parent.width
            text: strings.t("section.wifi")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }

          Repeater {
            model: root.scanData.wifi || []

            delegate: Item {
              required property var modelData
              width: contentColumn.width
              height: Math.max(wifiRowLabel.implicitHeight, wifiRowBtn.implicitHeight, devicePinField.implicitHeight)

              function connectDevice() {
                wifiField.text = modelData.host
                if (root.hostWidget) root.hostWidget.connectWifi(modelData.host + ":" + modelData.port, devicePinField.text)
              }

              Row {
                id: wifiRowLabel
                anchors.left: parent.left
                anchors.right: devicePinField.left
                anchors.rightMargin: Style.space(8)
                anchors.verticalCenter: parent.verticalCenter
                spacing: Style.space(8)

                Text {
                  anchors.verticalCenter: parent.verticalCenter
                  textFormat: Text.PlainText
                  text: "\u{F05A9}"
                  color: root.foreground
                  font.family: root.fontFamily
                  font.pixelSize: Style.font.icon
                }

                Text {
                  width: parent.width - Style.space(26)
                  anchors.verticalCenter: parent.verticalCenter
                  textFormat: Text.PlainText
                  elide: Text.ElideRight
                  text: modelData.name + " (" + modelData.host + ")"
                  color: root.foreground
                  font.family: root.fontFamily
                  font.pixelSize: Style.font.body
                }
              }

              TextField {
                id: devicePinField
                width: Math.round(contentColumn.width * 0.26)
                anchors.right: wifiRowBtn.left
                anchors.rightMargin: Style.space(6)
                anchors.verticalCenter: parent.verticalCenter
                placeholderText: root.hasSavedPinForHost(modelData.host)
                  ? strings.t("wifi.pinSaved")
                  : strings.t("wifi.pinPlaceholder")
                maximumLength: 8
                foreground: root.foreground
                accent: root.accent
                onActiveFocusChanged: keyCatcher.devicePinFocused = activeFocus
                onAccepted: parent.connectDevice()
                Keys.onEscapePressed: keyCatcher.forceActiveFocus()
              }

              Button {
                id: wifiRowBtn
                anchors.right: parent.right
                anchors.verticalCenter: parent.verticalCenter
                text: strings.t("action.connect")
                bordered: true
                enabled: !root.actionBusy
                foreground: root.foreground
                accent: root.accent
                fontFamily: root.fontFamily
                fontSize: Style.font.bodySmall
                onClicked: parent.connectDevice()
              }
            }
          }

          Row {
            width: parent.width
            spacing: Style.space(6)

            TextField {
              id: wifiField
              width: Math.round((parent.width - wifiManualBtn.width - parent.spacing * 2) * 0.56)
              placeholderText: strings.t("wifi.placeholder")
              foreground: root.foreground
              accent: root.accent
              onAccepted: {
                if (root.hostWidget) root.hostWidget.connectWifi(wifiField.text, pinField.text)
              }
              Keys.onEscapePressed: keyCatcher.forceActiveFocus()
            }

            TextField {
              id: pinField
              width: parent.width - wifiField.width - wifiManualBtn.width - parent.spacing * 2
              placeholderText: root.hasSavedPinForHost(wifiField.text)
                ? strings.t("wifi.pinSaved")
                : strings.t("wifi.pinPlaceholder")
              maximumLength: 8
              foreground: root.foreground
              accent: root.accent
              onAccepted: {
                if (root.hostWidget) root.hostWidget.connectWifi(wifiField.text, pinField.text)
              }
              Keys.onEscapePressed: keyCatcher.forceActiveFocus()
            }

            Button {
              id: wifiManualBtn
              anchors.verticalCenter: parent.verticalCenter
              text: strings.t("action.connect")
              bordered: true
              enabled: !root.actionBusy
              foreground: root.foreground
              accent: root.accent
              fontFamily: root.fontFamily
              fontSize: Style.font.bodySmall
              onClicked: if (root.hostWidget) root.hostWidget.connectWifi(wifiField.text, pinField.text)
            }
          }

          Text {
            width: parent.width
            textFormat: Text.PlainText
            wrapMode: Text.WordWrap
            text: strings.t("wifi.hint")
            color: root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.caption
          }

          PanelSeparator {
            width: parent.width
            visible: root.scanData.webSupported && !(root.isSessionActive && root.auspixState.mode === "web")
            foreground: root.foreground
          }

          // Web Speaker (Browser) section
          PanelSectionHeader {
            width: parent.width
            visible: root.scanData.webSupported && !(root.isSessionActive && root.auspixState.mode === "web")
            text: strings.t("section.web")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }

          Button {
            width: parent.width
            visible: root.scanData.webSupported && !(root.isSessionActive && root.auspixState.mode === "web")
            text: strings.t("action.startWeb")
            iconText: "\u{F059F}"
            bordered: true
            enabled: !root.actionBusy
            foreground: root.foreground
            accent: root.accent
            fontFamily: root.fontFamily
            fontSize: Style.font.bodySmall
            onClicked: if (root.hostWidget) root.hostWidget.startWebServer()
          }

          Text {
            width: parent.width
            visible: root.scanData.webSupported && !(root.isSessionActive && root.auspixState.mode === "web")
            textFormat: Text.PlainText
            wrapMode: Text.WordWrap
            text: strings.t("web.hint")
            color: root.dim
            font.family: root.fontFamily
            font.pixelSize: Style.font.caption
          }
        }
      }
    }
  }
}
