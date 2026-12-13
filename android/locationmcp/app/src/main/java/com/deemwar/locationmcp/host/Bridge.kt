package com.deemwar.locationmcp.host

import android.Manifest
import android.annotation.SuppressLint
import android.app.AlertDialog
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.core.content.ContextCompat
import com.deemwar.locationmcp.AndroidDevice
import com.deemwar.locationmcp.AndroidPhoneAutomation
import com.deemwar.locationmcp.BuildConfig
import com.deemwar.locationmcp.CloudRelayRuntime
import com.deemwar.locationmcp.ShareService
import com.deemwar.locationmcp.Store
import com.deemwar.locationmcp.Streams
import com.deemwar.locationmcp.core.CapabilityMode
import com.deemwar.locationmcp.core.CapabilityStore
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.core.PairStore
import com.deemwar.locationmcp.core.Permission
import com.deemwar.locationmcp.core.RelayPairUri
import org.json.JSONArray
import org.json.JSONObject
import java.net.NetworkInterface
import java.util.concurrent.Executors

/**
 * The only door between the web UI and the phone. Least privilege by construction:
 *  - read-only commands and OFF kill-switches answer immediately;
 *  - anything that grants access or turns ON a sensitive capability shows a NATIVE dialog the page cannot fake;
 *  - Android's own permission dialogs / Settings screens are the only way OS permissions are granted.
 */
class Bridge(private val a: UiActivity) {
    private val bg = Executors.newCachedThreadPool()
    private var permissionReply: ((String) -> Unit)? = null
    private var permissionId = 0L

    fun handle(raw: String, send: (String) -> Unit) {
        val req = try { JSONObject(raw) } catch (e: Exception) { return }
        val id = req.optLong("id"); val cmd = req.optString("cmd"); val args = req.optJSONObject("args") ?: JSONObject()
        fun ok(r: JSONObject = JSONObject()) = send(JSONObject().put("id", id).put("ok", true).put("result", r).toString())
        fun fail(m: String) = send(JSONObject().put("id", id).put("ok", false).put("error", m).toString())
        try {
            when (cmd) {
                "hello" -> ok(JSONObject().put("bridge_api", BuildConfig.HOST_API).put("host", HostStatus(a).status()))
                "ready" -> { a.markReady(); ok() }
                "status" -> bg.execute { try { ok(status()) } catch (e: Exception) { if (BuildConfig.DEBUG) android.util.Log.e("Bridge", "status", e); fail("status failed") } }
                "capabilities" -> bg.execute { ok(capabilitiesPayload()) }
                "setCapability" -> {
                    val capId = args.optString("id", "")
                    val def = CapabilityStore.BY_ID[capId] ?: return fail("unknown capability: $capId")
                    val targetMode = when (args.optString("mode", "").lowercase()) {
                        "off" -> CapabilityMode.OFF
                        "ask" -> CapabilityMode.ASK
                        "auto" -> CapabilityMode.AUTO
                        else -> if (args.optBoolean("enabled", false)) CapabilityMode.AUTO else CapabilityMode.OFF
                    }
                    if (targetMode == CapabilityMode.OFF || !def.sensitive) {
                        Store.capabilities(a).setMode(capId, targetMode)
                        CloudRelayRuntime.pushState()
                        ok(JSONObject().put("id", capId).put("mode", targetMode.name.lowercase()))
                    } else {
                        val modeDesc = if (targetMode == CapabilityMode.ASK) "Ask on phone (Approve/Deny notification for each write)" else "Auto (allowed without prompt)"
                        confirm(
                            "Set ${def.title} to ${targetMode.name}?",
                            "${def.description}\n\nMode: $modeDesc\n\nYou can pause or turn it off anytime here.",
                            "Confirm",
                            {
                                Store.capabilities(a).setMode(capId, targetMode)
                                CloudRelayRuntime.pushState()
                                ok(JSONObject().put("id", capId).put("mode", targetMode.name.lowercase()))
                            },
                            { fail("cancelled") },
                        )
                    }
                }
                "setPausedAll" -> {
                    val paused = args.optBoolean("paused", false)
                    Store.capabilities(a).setPausedAll(paused)
                    CloudRelayRuntime.pushState()
                    ok(JSONObject().put("paused_all", paused))
                }
                "auditLog" -> ok(JSONObject().put("entries", Store.audit().list(100)))
                "clearAuditLog" -> { Store.audit().clear(); ok() }
                "requestCapabilityPermission" -> requestCapabilityPermission(args.optString("id", ""), id, send, ::ok, ::fail)
                "setAlwaysOn" -> {
                    val on = args.optBoolean("enabled", false)
                    val net = args.optBoolean("network", false)
                    if (!on) {
                        Store.capabilities(a).setAlwaysOn(false)
                        ok(JSONObject().put("always_on", false))
                    } else {
                        confirm(
                            "Enable Always-On?",
                            "Keeps the phone MCP service running until you stop it, and automatically restarts it after a reboot or if Android kills the app.",
                            "Enable",
                            {
                                val caps = Store.capabilities(a)
                                caps.setAlwaysOn(true)
                                caps.setAlwaysOnNetwork(net)
                                ShareService.start(a, minutes = 0, network = net)
                                ok(JSONObject().put("always_on", true))
                            },
                            { fail("cancelled") },
                        )
                    }
                }
                "requestLocationPermission" -> a.runOnUiThread {
                    if (perm() == Permission.PRECISE) ok(JSONObject().put("permission", perm().name.lowercase()))
                    else {
                        permissionReply = { s -> send(s) }; permissionId = id
                        val want = mutableListOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
                        if (Build.VERSION.SDK_INT >= 33) want += Manifest.permission.POST_NOTIFICATIONS
                        a.requestPermissions(want.toTypedArray(), 1)
                    }
                }
                "getLocation" -> bg.execute {
                    ok(LocationService(AndroidDevice(a)).get(args.optLong("max_age_seconds", 30).coerceIn(0, 600) * 1000, args.optLong("timeout_seconds", 15).coerceIn(1, 60) * 1000))
                }
                "startSharing" -> {
                    val min = args.optInt("minutes", 60).coerceIn(0, 24 * 60); val net = args.optBoolean("network", false)
                    confirm(
                        "Start sharing?",
                        "Paired agents will be able to use enabled capabilities on this phone" +
                            (if (net) " from other devices on your network" else " (this phone only)") +
                            (if (min == 0) ", until you stop it." else ", for $min minutes.") +
                            " A notification stays on while sharing.",
                        "Start",
                        { ShareService.start(a, min, net); ok() },
                        { fail("cancelled") },
                    )
                }
                "stopSharing" -> { ShareService.stop(a); ok() }
                "newPairingCode" -> {
                    val extra = HashSet<String>()
                    if (args.optBoolean("aos")) extra.add(PairStore.AOS)
                    if (args.optBoolean("stream")) extra.add(PairStore.STREAM)
                    if (args.optBoolean("logic")) extra.add(PairStore.LOGIC)
                    if (args.optBoolean("automation")) extra.add(PairStore.AUTOMATION)
                    if (args.optBoolean("notifications")) extra.add(PairStore.NOTIFICATIONS)
                    if (args.optBoolean("sms")) extra.add(PairStore.SMS)
                    if (args.optBoolean("contacts")) extra.add(PairStore.CONTACTS)
                    if (args.optBoolean("calls")) extra.add(PairStore.CALLS)
                    val what = listOf("Location on request") + extra.sorted().map {
                        when (it) {
                            PairStore.AOS -> "AOS tools (124 CLI tools: files, exec, system, network)"
                            PairStore.STREAM -> "Set up location updates to a web address"
                            PairStore.LOGIC -> "Updatable WASM logic tools"
                            PairStore.AUTOMATION -> "Phone automation (screen/UI, apps/browser, brightness, Bluetooth, clipboard)"
                            PairStore.NOTIFICATIONS -> "Read and dismiss notifications"
                            PairStore.SMS -> "Read and send SMS messages"
                            PairStore.CONTACTS -> "Search and list contacts"
                            PairStore.CALLS -> "Read call log & dial calls"
                            else -> it
                        }
                    }
                    confirm(
                        "Create a pairing code?",
                        "A device that pairs with this code will be allowed (when enabled on Capabilities):\n\n" + what.joinToString("\n") { "• $it" },
                        "Create",
                        {
                            ok(JSONObject().put("code", Store.pairs(a).newCode(extra)).put("scopes", JSONArray(listOf(PairStore.SCOPE) + extra.sorted())).put("valid_minutes", 15))
                        },
                        { fail("cancelled") },
                    )
                }
                "revokeClient" -> { Store.pairs(a).revoke(args.optString("id")); ok() }
                "streamStart" -> {
                    val cfg = Streams.get(a).config() ?: return fail("no destination set up yet")
                    if (perm() == Permission.DENIED) return fail("location permission is not granted")
                    val host = try { java.net.URI(cfg.url).host } catch (e: Exception) { "?" }
                    confirm("Send my location?", "Send my position to $host at most every ${cfg.intervalS} s" + (if (cfg.minDistanceM > 0) " and after moving ${cfg.minDistanceM.toInt()} m" else "") +
                        ", until I stop it. A notification stays on while it runs.", "Start", { Streams.get(a).startByPerson(); ok() }, { fail("cancelled") })
                }
                "streamStop" -> { Streams.get(a).stop(); ok() }
                "checkUpdates" -> bg.execute { ok(checkJson(Updates.get(a).check())) }
                "applyUpdates" -> bg.execute {
                    val u = Updates.get(a); val c = u.lastCheck?.takeIf { it.offers.isNotEmpty() } ?: u.check()
                    if (c.offers.isEmpty()) return@execute ok(checkJson(c))
                    a.runOnUiThread {
                        confirm("Install update?", "Signed update from the Deemwar channel:\n\n" + c.offers.joinToString("\n") { "• ${if (it.kind == "ui") "App screens" else "Logic"} ${it.version}" } +
                            "\n\nThe app itself (APK) does not change. If it fails its check it rolls back by itself.", "Install", {
                            bg.execute {
                                val r = u.apply()
                                if (r.applied.any { it.kind == "ui" } || r.rolledBack.any { it.kind == "ui" }) a.reload()
                                ok(JSONObject().put("applied", JSONArray(r.applied.map { "${it.kind} ${it.version}" })).put("rolled_back", JSONArray(r.rolledBack.map { "${it.kind} ${it.version}" })).put("failed", JSONArray(r.failed)))
                            }
                        }, { fail("cancelled") })
                    }
                }
                "resetBuiltIn" -> confirm("Use built-in screens and logic?", "Removes downloaded updates and goes back to what shipped inside the app. They will not be offered again until a newer release.", "Reset", {
                    bg.execute { val u = Updates.get(a).updater; u.resetToBaseline("ui"); u.resetToBaseline("logic"); LogicRuntime.get(a).reload(); a.reload(); ok() }
                }, { fail("cancelled") })
                "logicTools" -> bg.execute { ok(JSONObject().put("tools", LogicRuntime.get(a).tools() ?: JSONArray())) }
                "logicCall" -> bg.execute {
                    val name = args.optString("name")
                    if (!name.startsWith("logic_")) return@execute fail("not a logic tool")
                    ok(LogicRuntime.get(a).call(name, args.optJSONObject("args") ?: JSONObject()) ?: JSONObject().put("error", "logic module did not answer"))
                }
                "openSafeMode" -> { a.openSafeMode(); ok() }
                "copyText" -> {
                    val text = args.optString("text", "")
                    AndroidPhoneAutomation(a).clipboardSet(text)
                    ok()
                }
                "relayScanQr" -> a.launchQrScanner { scanned ->
                    if (scanned.isNullOrBlank()) fail("cancelled")
                    else confirmAndPairRelay(scanned, ::ok, ::fail)
                }
                "relayPair" -> {
                    val raw = args.optString("raw", "")
                    confirmAndPairRelay(raw, ::ok, ::fail)
                }
                "relayDisconnect" -> confirm(
                    "Disconnect Cloud Relay?",
                    "Stops the outbound relay and removes the saved device token. You will need to scan a new QR code to reconnect.",
                    "Disconnect",
                    { bg.execute { CloudRelayRuntime.disconnect(a); ok() } },
                    { fail("cancelled") },
                )
                else -> fail("unknown command")
            }
        } catch (e: Exception) { fail("failed") }
    }

    @SuppressLint("BatteryLife")
    private fun requestCapabilityPermission(capId: String, id: Long, send: (String) -> Unit, ok: (JSONObject) -> Unit, fail: (String) -> Unit) = a.runOnUiThread {
        try {
            when (capId) {
                CapabilityStore.LOCATION, CapabilityStore.STREAM -> {
                    permissionReply = { s -> send(s) }; permissionId = id
                    val want = mutableListOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
                    if (Build.VERSION.SDK_INT >= 33) want += Manifest.permission.POST_NOTIFICATIONS
                    a.requestPermissions(want.toTypedArray(), 1)
                }
                "background_location" -> {
                    if (Build.VERSION.SDK_INT >= 29) {
                        permissionReply = { s -> send(s) }; permissionId = id
                        a.requestPermissions(arrayOf(Manifest.permission.ACCESS_BACKGROUND_LOCATION), 2)
                    } else ok(JSONObject().put("opened", false))
                }
                CapabilityStore.SCREEN -> {
                    a.startActivity(Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))
                    ok(JSONObject().put("opened", "accessibility_settings"))
                }
                CapabilityStore.NOTIFICATIONS -> {
                    a.startActivity(Intent(Settings.ACTION_NOTIFICATION_LISTENER_SETTINGS))
                    ok(JSONObject().put("opened", "notification_listener_settings"))
                }
                CapabilityStore.SMS -> {
                    permissionReply = { s -> send(s) }; permissionId = id
                    a.requestPermissions(arrayOf(Manifest.permission.SEND_SMS, Manifest.permission.READ_SMS), 3)
                }
                CapabilityStore.CONTACTS -> {
                    permissionReply = { s -> send(s) }; permissionId = id
                    a.requestPermissions(arrayOf(Manifest.permission.READ_CONTACTS), 4)
                }
                CapabilityStore.CALLS -> {
                    permissionReply = { s -> send(s) }; permissionId = id
                    a.requestPermissions(arrayOf(Manifest.permission.READ_CALL_LOG, Manifest.permission.CALL_PHONE), 6)
                }
                CapabilityStore.SETTINGS -> {
                    val i = Intent(Settings.ACTION_MANAGE_WRITE_SETTINGS, Uri.parse("package:${a.packageName}"))
                    a.startActivity(i)
                    ok(JSONObject().put("opened", "write_settings"))
                }
                CapabilityStore.STORAGE -> {
                    if (Build.VERSION.SDK_INT >= 30) {
                        val i = Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION, Uri.parse("package:${a.packageName}"))
                        try { a.startActivity(i) } catch (_: Exception) { a.startActivity(Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION)) }
                        ok(JSONObject().put("opened", "all_files_settings"))
                    } else {
                        permissionReply = { s -> send(s) }; permissionId = id
                        a.requestPermissions(arrayOf(Manifest.permission.READ_EXTERNAL_STORAGE, Manifest.permission.WRITE_EXTERNAL_STORAGE), 5)
                    }
                }
                "battery" -> {
                    val i = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:${a.packageName}"))
                    try { a.startActivity(i) } catch (_: Exception) { a.startActivity(Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS)) }
                    ok(JSONObject().put("opened", "battery_settings"))
                }
                else -> fail("no OS permission needed for $capId")
            }
        } catch (e: Exception) {
            fail(e.message ?: "could not open permission screen")
        }
    }

    fun handleDeepLink(rawUri: String) {
        confirmAndPairRelay(rawUri, {}, {})
    }

    private fun confirmAndPairRelay(raw: String, ok: (JSONObject) -> Unit, fail: (String) -> Unit) {
        val pair = RelayPairUri.parse(raw)
        if (pair == null) {
            fail("invalid QR or pairing code (expected deemwar-mcp://pair?api=...&code=...&name=...)")
            return
        }
        confirm(
            "Connect to Cloud Relay?",
            "Connect this phone to:\n\n• Server: ${pair.apiHost}\n• Endpoint name: ${pair.name}\n\nYour phone will stay the consent gate — only capabilities turned ON in Capabilities will be callable.",
            "Connect",
            {
                bg.execute {
                    try {
                        val cfg = CloudRelayRuntime.pairAndConnect(a, pair)
                        ok(JSONObject().put("url", cfg.url).put("tenant", cfg.tenant).put("name", cfg.name))
                    } catch (e: Exception) {
                        fail(e.message ?: "pairing failed")
                    }
                }
            },
            { fail("cancelled") },
        )
    }

    fun permissionResult() {
        val r = permissionReply ?: return
        permissionReply = null
        r(JSONObject().put("id", permissionId).put("ok", true).put("result", JSONObject().put("permission", perm().name.lowercase())).toString())
    }

    private fun perm() = AndroidDevice(a).permission()

    private fun confirm(title: String, msg: String, yes: String, onYes: () -> Unit, onNo: () -> Unit) = a.runOnUiThread {
        AlertDialog.Builder(a).setTitle(title).setMessage(msg).setCancelable(true)
            .setPositiveButton(yes) { _, _ -> onYes() }.setNegativeButton("Cancel") { _, _ -> onNo() }.setOnCancelListener { onNo() }.show()
    }

    private fun checkJson(c: com.deemwar.locationmcp.update.CheckResult) = JSONObject().put("status", c.status.name.lowercase()).put("reason", c.reason).put("sequence", c.sequence).put("notes", c.notes)
        .put("offers", JSONArray(c.offers.map { JSONObject().put("kind", it.kind).put("version", it.version).put("code", it.code) }))

    private fun capabilitiesPayload(): JSONObject {
        val caps = Store.capabilities(a)
        val os = AndroidPhoneAutomation(a).osPermissions()
        val pm = a.getSystemService(Context.POWER_SERVICE) as? PowerManager
        val bgLoc = if (Build.VERSION.SDK_INT >= 29) ContextCompat.checkSelfPermission(a, Manifest.permission.ACCESS_BACKGROUND_LOCATION) == PackageManager.PERMISSION_GRANTED else (perm() != Permission.DENIED)
        return JSONObject()
            .put("items", caps.snapshot(os))
            .put("paused_all", caps.isPausedAll())
            .put("always_on", caps.alwaysOn())
            .put("always_on_network", caps.alwaysOnNetwork())
            .put("battery_unrestricted", pm?.isIgnoringBatteryOptimizations(a.packageName) ?: false)
            .put("background_location", bgLoc)
    }

    private fun status(): JSONObject {
        val s = JSONObject()
        s.put("permission", perm().name.lowercase())
        s.put("location_enabled", AndroidDevice(a).locationEnabled())
        s.put("sharing", JSONObject().put("running", ShareService.running).put("network", ShareService.networkMode).put("ends_at_ms", ShareService.endsAtMs)
            .put("address", if (!ShareService.running) "" else if (ShareService.networkMode) addresses() + ":" + ShareService.PORT else "127.0.0.1:" + ShareService.PORT + " (adb forward)"))
        s.put("stream", Streams.get(a).status())
        s.put("clients", JSONArray(Store.pairs(a).clients().map { JSONObject().put("id", it.id).put("name", it.name).put("scopes", JSONArray(it.scopes.sorted())).put("uses", it.uses).put("last_used_ms", it.lastUsedMs) }))
        s.put("host", HostStatus(a).status())
        s.put("capabilities", capabilitiesPayload())
        s.put("relay", CloudRelayRuntime.statusJson(a))
        s.put("audit_count", Store.audit().list(100).length())
        return s
    }

    private fun addresses(): String = try {
        NetworkInterface.getNetworkInterfaces().toList().filter { it.isUp && !it.isLoopback }.flatMap { it.inetAddresses.toList() }
            .filter { it.address.size == 4 }.joinToString(" / ") { it.hostAddress ?: "" }
    } catch (e: Exception) { "?" }
}
