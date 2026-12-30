import QtQuick
import Quickshell.Io
import qs.Common
import qs.Services
import qs.Widgets
import qs.Modules.Plugins

PluginComponent {
    id: root

    readonly property string lightPath: "lights/office"
    readonly property string url: pluginData.url ?? ""
    readonly property string address: pluginData.address ?? ""

    property var light: null // as homefs last sent it, null while homefs is out of reach
    property var asks: ({}) // the latest unanswered write by file

    readonly property bool reachable: address !== "" && (light?.available ?? false)
    readonly property bool on: reachable && shown("on") === "true"
    readonly property string icon: reachable ? "lightbulb" : "light_off"
    readonly property string status: {
        if (!url || !address)
            return "Set both homefs addresses in the plugin's settings";
        if (!light)
            return "Can't reach homefs";
        if (!reachable)
            return "Light is out of reach";
        return on ? "On" : "Off";
    }

    // An unanswered ask comes first: a snapshot can be from before it, and would move the control back.
    function shown(file) {
        return asks[file]?.value ?? light?.target[file] ?? light?.state[file] ?? "";
    }

    function ask(file, value) {
        const write = writer.createObject(root, {
            file: file,
            value: value,
            // Not the web page's PUT, which would be by=web: -A makes these by=dms.
            command: ["timeout", "60", "9p", "-a", address, "-A", "dms", "write", `${lightPath}/target/${file}`],
            running: true
        });
        asks = Object.assign({}, asks, { [file]: write });
    }

    function toggle() {
        if (reachable)
            ask("on", String(!on));
    }

    function hear(event) {
        const home = JSON.parse(event.slice("data: ".length));
        light = home.connected ? home.lights.find(l => l.path === lightPath) ?? null : null;
    }

    onUrlChanged: {
        if (stream.running)
            stream.running = false; // its exit reconnects, to the new address
        else
            Qt.callLater(connect); // once the command has the new address too
    }

    function connect() {
        stream.running = url !== "";
    }

    // homefs's web stream, not its 9P mount: a read of `event` through 9pfuse can't be killed
    // until the light next changes.
    Process {
        id: stream
        // homefs sends every 5 s even when nothing changes, so 12 s of silence is a dead connection.
        command: ["curl", "-sN", "--fail", "--connect-timeout", "3",
                  "--speed-limit", "1", "--speed-time", "12", `${root.url}/lights`]
        stdout: SplitParser {
            splitMarker: "\n\n" // on "\n", the empty line after each event stops the parser for good
            onRead: event => root.hear(event)
        }
        onExited: {
            root.light = null;
            reconnect.restart();
        }
    }

    Timer {
        id: reconnect
        interval: 3000
        onTriggered: root.connect()
    }

    Component {
        id: writer

        Process {
            id: write
            required property string file
            required property string value
            readonly property bool latest: root.asks[file] === write

            // Not at once: the latest snapshot can be from before the light changed.
            readonly property Timer settle: Timer {
                interval: 500
                onTriggered: {
                    if (write.latest)
                        root.asks = Object.assign({}, root.asks, { [write.file]: undefined });
                    write.destroy();
                }
            }

            stdinEnabled: true
            onStarted: {
                write.write(value);
                stdinEnabled = false; // 9p writes until end of file
            }
            stderr: StdioCollector { id: failure }
            onExited: exitCode => {
                // A newer write makes this one fail, which is not worth a toast.
                if (exitCode !== 0 && latest)
                    ToastService.showError(`Office light: ${file}`, failure.text.trim().replace(/^\S*9p: /, "") || "homefs did not answer");
                settle.start();
            }
        }
    }

    component Setting: Column {
        id: setting

        required property string file
        required property string label
        property alias minimum: slider.minimum
        property alias maximum: slider.maximum
        property alias step: slider.step
        property alias unit: slider.unit
        property alias leftIcon: slider.leftIcon

        readonly property int reported: Number(root.shown(file)) || minimum

        // Not a binding on the slider, which assigns its own value when dragged.
        function follow() {
            if (!slider.isDragging)
                slider.value = reported;
        }
        onReportedChanged: follow()
        Component.onCompleted: follow()

        width: parent.width

        StyledText {
            text: `${setting.label}: ${slider.value}${slider.unit}`
            font.pixelSize: Theme.fontSizeMedium
            color: Theme.surfaceText
        }

        DankSlider {
            id: slider
            width: parent.width
            enabled: root.reachable
            showValue: false
            wheelEnabled: false // a wheel step never says it is finished, so it would never be sent
            onSliderDragFinished: value => root.ask(setting.file, String(value))
        }
    }

    pillRightClickAction: () => root.toggle()

    horizontalBarPill: Component {
        DankIcon {
            name: root.icon
            color: Theme.widgetIconColor
            opacity: root.on ? 1 : 0.4 // the theme's accent can be too close to its grey to tell on from off
            size: root.iconSize
        }
    }

    verticalBarPill: horizontalBarPill

    popoutWidth: 320
    popoutContent: Component {
        PopoutComponent {
            headerText: "Office light"
            detailsText: root.status
            headerActions: Component {
                DankToggle {
                    checked: root.on
                    enabled: root.reachable
                    onToggled: root.toggle()
                }
            }

            Column {
                width: parent.width - Theme.spacingS * 2
                x: Theme.spacingS
                spacing: Theme.spacingS

                Setting {
                    file: "level"
                    label: "Brightness"
                    leftIcon: "brightness_6"
                }

                // The range and step of homefs's own page.
                Setting {
                    file: "kelvin"
                    label: "Warmth"
                    leftIcon: "thermostat"
                    minimum: 2100
                    maximum: 6500
                    step: 50
                    unit: "K"
                }
            }
        }
    }
}
