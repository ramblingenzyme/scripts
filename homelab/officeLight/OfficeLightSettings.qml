import qs.Modules.Plugins

PluginSettings {
    pluginId: "officeLight"

    StringSetting {
        settingKey: "url"
        label: "homefs web address"
        description: "What HOMEFS_WEB serves, without a trailing slash"
        placeholder: "http://homefs.example:8080"
    }

    StringSetting {
        settingKey: "address"
        label: "homefs 9P address"
        description: "Where changes are written, as 9p dials it"
        placeholder: "tcp!homefs.example!5640"
    }
}
