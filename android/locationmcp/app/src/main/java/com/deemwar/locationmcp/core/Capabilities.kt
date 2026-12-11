package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject
import java.util.ArrayDeque

/**
 * Capability mode on the phone:
 * - OFF:  blocked immediately (kill-switch)
 * - ASK:  pops a native Approve/Deny notification on the phone (30s timeout) for each call
 * - AUTO: allowed automatically (subject to OS permission & pairing scope)
 */
enum class CapabilityMode { OFF, ASK, AUTO }

data class CapabilityDef(
    val id: String,
    val title: String,
    val description: String,
    val scope: String,
    val defaultMode: CapabilityMode,
    val sensitive: Boolean = false,
    val supportsAsk: Boolean = false,
)

/** Pure JVM seam for "Ask on phone" interactive approval (notification Approve/Deny on Android). */
interface ApprovalGate {
    fun requestApproval(tool: String, capability: String, caller: String, summary: String): Boolean
}

/** Ring buffer of the last 100 MCP tool calls on the phone (shown on the Activity Log screen). */
class AuditLog(private val maxEntries: Int = 100, private val clock: () -> Long = System::currentTimeMillis) {
    private val entries = ArrayDeque<JSONObject>(maxEntries)

    @Synchronized fun record(
        tool: String,
        capability: String,
        caller: String,
        channel: String,
        outcome: String,
        durationMs: Long,
        detail: String = "",
    ) {
        while (entries.size >= maxEntries) entries.removeLast()
        entries.addFirst(JSONObject()
            .put("ts_ms", clock())
            .put("tool", tool)
            .put("capability", capability)
            .put("caller", caller.ifBlank { "local" })
            .put("channel", channel)
            .put("outcome", outcome)
            .put("ms", durationMs)
            .put("detail", detail.take(160)))
    }

    @Synchronized fun list(limit: Int = 100): JSONArray {
        val cap = limit.coerceIn(1, maxEntries)
        val out = JSONArray()
        var i = 0
        for (e in entries) {
            if (i++ >= cap) break
            out.put(e)
        }
        return out
    }

    @Synchronized fun clear() { entries.clear() }
}

class CapabilityStore(
    private val kv: KV,
    private val clock: () -> Long = System::currentTimeMillis,
) {
    @Synchronized fun mode(id: String): CapabilityMode {
        val def = BY_ID[id] ?: return CapabilityMode.OFF
        val saved = loadState().optJSONObject(id) ?: return def.defaultMode
        val modeStr = saved.optString("mode", "")
        if (modeStr.isNotEmpty()) {
            return try { CapabilityMode.valueOf(modeStr) } catch (_: Exception) { def.defaultMode }
        }
        if (saved.has("enabled")) {
            return if (saved.getBoolean("enabled")) CapabilityMode.AUTO else CapabilityMode.OFF
        }
        return def.defaultMode
    }

    @Synchronized fun setMode(id: String, mode: CapabilityMode) {
        val def = BY_ID[id] ?: return
        val normalized = if (mode == CapabilityMode.ASK && !def.supportsAsk) CapabilityMode.AUTO else mode
        val state = loadState()
        val entry = state.optJSONObject(id) ?: JSONObject()
        entry.put("mode", normalized.name)
        entry.put("enabled", normalized != CapabilityMode.OFF)
        state.put(id, entry)
        saveState(state)
    }

    @Synchronized fun isEnabled(id: String): Boolean = mode(id) != CapabilityMode.OFF

    @Synchronized fun setEnabled(id: String, enabled: Boolean) {
        setMode(id, if (enabled) CapabilityMode.AUTO else CapabilityMode.OFF)
    }

    @Synchronized fun isPausedAll(): Boolean = kv.get("paused_all") == "true"

    @Synchronized fun setPausedAll(paused: Boolean) {
        kv.put("paused_all", if (paused) "true" else "false")
    }

    @Synchronized fun recordUse(id: String) {
        if (id !in BY_ID) return
        val state = loadState()
        val entry = state.optJSONObject(id) ?: JSONObject()
        entry.put("calls", entry.optInt("calls", 0) + 1)
        entry.put("last_used_ms", clock())
        state.put(id, entry)
        saveState(state)
    }

    @Synchronized fun stats(id: String): Pair<Int, Long> {
        val entry = loadState().optJSONObject(id) ?: return 0 to 0L
        return entry.optInt("calls", 0) to entry.optLong("last_used_ms", 0L)
    }

    @Synchronized fun alwaysOn(): Boolean = kv.get("always_on") == "true"

    @Synchronized fun setAlwaysOn(on: Boolean) {
        kv.put("always_on", if (on) "true" else "false")
    }

    @Synchronized fun alwaysOnNetwork(): Boolean = kv.get("always_on_network") == "true"

    @Synchronized fun setAlwaysOnNetwork(network: Boolean) {
        kv.put("always_on_network", if (network) "true" else "false")
    }

    @Synchronized fun snapshot(osStatus: JSONObject = JSONObject()): JSONArray {
        val out = JSONArray()
        val paused = isPausedAll()
        for (def in ALL) {
            val (calls, lastMs) = stats(def.id)
            val os = osStatus.optJSONObject(def.id)
            val osGranted = os?.optBoolean("granted", true) ?: true
            val m = mode(def.id)
            val enabled = m != CapabilityMode.OFF
            out.put(JSONObject()
                .put("id", def.id)
                .put("title", def.title)
                .put("description", def.description)
                .put("scope", def.scope)
                .put("sensitive", def.sensitive)
                .put("supports_ask", def.supportsAsk)
                .put("mode", m.name.lowercase())
                .put("enabled", enabled)
                .put("os_granted", osGranted)
                .put("active", !paused && enabled && osGranted)
                .put("os_reason", os?.optString("reason", "") ?: "")
                .put("needs_settings", os?.optBoolean("needs_settings", false) ?: false)
                .put("calls", calls)
                .put("last_used_ms", lastMs))
        }
        return out
    }

    private fun loadState(): JSONObject = try { JSONObject(kv.get("capabilities") ?: "{}") } catch (_: Exception) { JSONObject() }
    private fun saveState(o: JSONObject) = kv.put("capabilities", o.toString())

    companion object {
        const val LOCATION = "location"
        const val STREAM = "stream"
        const val SCREEN = "screen"
        const val APPS = "apps"
        const val NOTIFICATIONS = "notifications"
        const val SMS = "sms"
        const val CONTACTS = "contacts"
        const val STORAGE = "storage"
        const val DEVICE = "device"
        const val SETTINGS = "settings"
        const val CALLS = "calls"
        const val AOS = "aos"
        const val LOGIC = "logic"

        val ALL = listOf(
            CapabilityDef(LOCATION, "Location (GPS)", "On-demand GPS fix and location status.", PairStore.SCOPE, CapabilityMode.AUTO),
            CapabilityDef(STREAM, "Location updates", "Opt-in outbound webhook delivery of location fixes.", PairStore.STREAM, CapabilityMode.AUTO),
            CapabilityDef(SCREEN, "Screen & UI automation", "Compact ref-based screen tree, screenshot, tap, click ref, type, swipe, Bluetooth & app close/restart via Accessibility.", PairStore.AUTOMATION, CapabilityMode.OFF, sensitive = true, supportsAsk = true),
            CapabilityDef(APPS, "Apps & browser", "List installed apps, launch any app, and open URLs in the browser.", PairStore.AUTOMATION, CapabilityMode.AUTO, supportsAsk = true),
            CapabilityDef(SETTINGS, "System settings (Brightness)", "Read and set screen brightness in the background via Modify System Settings.", PairStore.AUTOMATION, CapabilityMode.AUTO, supportsAsk = true),
            CapabilityDef(NOTIFICATIONS, "Notifications", "Read active and recent notifications and dismiss notifications.", PairStore.NOTIFICATIONS, CapabilityMode.OFF, sensitive = true),
            CapabilityDef(SMS, "SMS messages", "Read inbox SMS messages and send SMS messages.", PairStore.SMS, CapabilityMode.OFF, sensitive = true, supportsAsk = true),
            CapabilityDef(CALLS, "Call log & dialer", "Read recent call history and dial/place calls (explicit approval in Ask mode).", PairStore.CALLS, CapabilityMode.OFF, sensitive = true, supportsAsk = true),
            CapabilityDef(CONTACTS, "Contacts", "Search and list phone contacts.", PairStore.CONTACTS, CapabilityMode.OFF, sensitive = true),
            CapabilityDef(STORAGE, "Shared storage (/sdcard)", "All-files access so AOS file tools can read/write Downloads, Documents, DCIM.", PairStore.AOS, CapabilityMode.AUTO, sensitive = true),
            CapabilityDef(DEVICE, "Device status, Bluetooth & clipboard", "Battery, network, Bluetooth status, ringer, screen state, and clipboard.", PairStore.AUTOMATION, CapabilityMode.AUTO),
            CapabilityDef(AOS, "AOS CLI tools", "124 bundled AOS tools (files, exec, system, disk, network, process, code, ocr).", PairStore.AOS, CapabilityMode.AUTO, sensitive = true, supportsAsk = true),
            CapabilityDef(LOGIC, "Updatable logic (WASM)", "Signed WebAssembly logic tools that update without reinstalling the APK.", PairStore.LOGIC, CapabilityMode.AUTO),
        )

        val BY_ID = ALL.associateBy { it.id }
    }
}

/** Pure JVM seam for Android automation & phone data capabilities. */
interface PhoneAutomation {
    fun osPermissions(): JSONObject
    fun deviceStatus(): JSONObject
    fun clipboardGet(): JSONObject
    fun clipboardSet(text: String): JSONObject
    fun appsList(query: String?, includeSystem: Boolean): JSONObject
    fun appLaunch(packageName: String): JSONObject
    fun openUrl(url: String): JSONObject
    fun notificationsList(limit: Int): JSONObject
    fun notificationsRecent(limit: Int): JSONObject
    fun notificationsDismiss(key: String): JSONObject
    fun smsList(limit: Int, query: String?): JSONObject
    fun smsSend(to: String, body: String): JSONObject
    fun contactsSearch(query: String, limit: Int): JSONObject
    fun contactsList(limit: Int): JSONObject
    fun screenTree(maxDepth: Int, compact: Boolean = true): JSONObject
    fun screenCapture(): JSONObject
    fun uiTap(x: Float, y: Float): JSONObject
    fun uiClickText(text: String, exact: Boolean): JSONObject
    fun uiClickRef(ref: String): JSONObject
    fun uiType(text: String, submit: Boolean): JSONObject
    fun uiSwipe(x1: Float, y1: Float, x2: Float, y2: Float, durationMs: Long): JSONObject
    fun uiAction(action: String): JSONObject
    fun brightnessGet(): JSONObject
    fun brightnessSet(levelPct: Int, auto: Boolean?): JSONObject
    fun bluetoothStatus(): JSONObject
    fun bluetoothSet(enabled: Boolean): JSONObject
    fun appClose(packageName: String): JSONObject
    fun appRestart(packageName: String): JSONObject
    fun callsList(limit: Int, query: String?): JSONObject
    fun callDial(number: String, placeCall: Boolean): JSONObject
}
