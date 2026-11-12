import QtQuick
import Quickshell
import Quickshell.Io
import qs.Common
import qs.Services
import qs.Widgets
import qs.Modules.Plugins

PluginComponent {
    id: root

    property bool inTabletMode: false
    property bool rotationLocked: false

    ccWidgetIcon: rotationLocked ? "screen_lock_rotation" : "screen_rotation"
    ccWidgetPrimaryText: "Rotation"
    ccWidgetSecondaryText: inTabletMode
        ? (rotationLocked ? "Locked" : "Auto-rotating")
        : "Laptop mode"
    ccWidgetIsActive: rotationLocked

    onCcWidgetToggled: {
        if (inTabletMode)
            // --logpidfile: only if the daemon still holds its PID file's lock, so a stale PID is never hit
            Quickshell.execDetached(["pkill", "-USR1", "--logpidfile", "--pidfile",
                                     Quickshell.env("XDG_RUNTIME_DIR") + "/tablet-mode.pid"])
    }

    function parseState() {
        try {
	    stateFile.reload()
            const state = JSON.parse(stateFile.text())
            root.inTabletMode = state.tablet ?? false
            root.rotationLocked = state.locked ?? false
        } catch (e) {}
    }

    FileView {
        id: stateFile
        path: "/tmp/tablet-mode-state.json"
        watchChanges: true
        preload: true
        printErrors: false
	onFileChanged: root.parseState()
        onLoaded: root.parseState()
    }

    horizontalBarPill: Component {
        DankIcon {
            name: root.rotationLocked ? "screen_lock_rotation" : "screen_rotation"
            color: root.rotationLocked ? Theme.primary : Theme.surfaceVariantText
            size: iconSize
        }
    }

    verticalBarPill: Component {
        DankIcon {
            name: root.rotationLocked ? "screen_lock_rotation" : "screen_rotation"
            color: root.rotationLocked ? Theme.primary : Theme.surfaceVariantText
            size: iconSize
        }
    }
}
