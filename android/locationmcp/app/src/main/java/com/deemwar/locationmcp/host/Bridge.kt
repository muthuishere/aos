package com.deemwar.locationmcp.host

import android.Manifest
import android.app.AlertDialog
import android.content.pm.PackageManager
import com.deemwar.locationmcp.AndroidDevice
import com.deemwar.locationmcp.BuildConfig
import com.deemwar.locationmcp.ShareService
import com.deemwar.locationmcp.Store
import com.deemwar.locationmcp.Streams
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.core.PairStore
import com.deemwar.locationmcp.core.Permission
import org.json.JSONArray
import org.json.JSONObject
import java.net.NetworkInterface
import java.util.concurrent.Executors

/**
 * The only door between the web UI and the phone. Least privilege by construction:
 *  - read-only commands answer directly;
 *  - anything that grants access or changes what runs (sharing, pairing scopes, stream start, installing updates, reset) shows a
 *    NATIVE dialog the page cannot draw or click, and does nothing on Cancel;
 *  - Android's own permission dialog is the only way location access is granted.
 * Message format: {"id":n,"cmd":"...","args":{...}} -> {"id":n,"ok":true,"result":{...}} | {"id":n,"ok":false,"error":"..."}.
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
                "requestLocationPermission" -> a.runOnUiThread {
                    if (perm() != Permission.DENIED && perm() == Permission.PRECISE) ok(JSONObject().put("permission", perm().name.lowercase()))
                    else { permissionReply = { s -> send(s) }; permissionId = id
                        val want = mutableListOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
                        if (android.os.Build.VERSION.SDK_INT >= 33) want += Manifest.permission.POST_NOTIFICATIONS
                        a.requestPermissions(want.toTypedArray(), 1) }
                }
                "getLocation" -> bg.execute {
                    ok(LocationService(AndroidDevice(a)).get(args.optLong("max_age_seconds", 30).coerceIn(0, 600) * 1000, args.optLong("timeout_seconds", 15).coerceIn(1, 60) * 1000))
                }
                "startSharing" -> {
                    val min = args.optInt("minutes", 60).coerceIn(0, 24 * 60); val net = args.optBoolean("network", false)
                    if (perm() == Permission.DENIED) return fail("location permission is not granted")
                    confirm("Start sharing?", "Paired agents will be able to ask this phone for its location" + (if (net) " from other devices on your network" else " (this phone only)") +
                        (if (min == 0) ", until you stop it." else ", for $min minutes.") + " A notification stays on while sharing.", "Start", { ShareService.start(a, min, net); ok() }, { fail("cancelled") })
                }
                "stopSharing" -> { ShareService.stop(a); ok() }
                "newPairingCode" -> {
                    val extra = HashSet<String>()
                    if (args.optBoolean("aos")) extra.add(PairStore.AOS); if (args.optBoolean("stream")) extra.add(PairStore.STREAM); if (args.optBoolean("logic")) extra.add(PairStore.LOGIC)
                    val what = listOf("Location on request") + extra.map { when (it) { PairStore.AOS -> "AOS tools: files, processes, run commands"; PairStore.STREAM -> "Set up location updates to a web address"; else -> "Updatable logic tools" } }
                    confirm("Create a pairing code?", "A device that pairs with this code will be allowed:\n\n" + what.joinToString("\n") { "• $it" }, "Create", {
                        ok(JSONObject().put("code", Store.pairs(a).newCode(extra)).put("scopes", JSONArray(listOf(PairStore.SCOPE) + extra.sorted())).put("valid_minutes", 15))
                    }, { fail("cancelled") })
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
                else -> fail("unknown command")
            }
        } catch (e: Exception) { fail("failed") }
    }

    fun permissionResult() { val r = permissionReply ?: return; permissionReply = null
        r(JSONObject().put("id", permissionId).put("ok", true).put("result", JSONObject().put("permission", perm().name.lowercase())).toString()) }

    private fun perm() = AndroidDevice(a).permission()

    private fun confirm(title: String, msg: String, yes: String, onYes: () -> Unit, onNo: () -> Unit) = a.runOnUiThread {
        AlertDialog.Builder(a).setTitle(title).setMessage(msg).setCancelable(true)
            .setPositiveButton(yes) { _, _ -> onYes() }.setNegativeButton("Cancel") { _, _ -> onNo() }.setOnCancelListener { onNo() }.show()
    }

    private fun checkJson(c: com.deemwar.locationmcp.update.CheckResult) = JSONObject().put("status", c.status.name.lowercase()).put("reason", c.reason).put("sequence", c.sequence).put("notes", c.notes)
        .put("offers", JSONArray(c.offers.map { JSONObject().put("kind", it.kind).put("version", it.version).put("code", it.code) }))

    private fun status(): JSONObject {
        val s = JSONObject()
        s.put("permission", perm().name.lowercase())
        s.put("location_enabled", AndroidDevice(a).locationEnabled())
        s.put("sharing", JSONObject().put("running", ShareService.running).put("network", ShareService.networkMode).put("ends_at_ms", ShareService.endsAtMs)
            .put("address", if (!ShareService.running) "" else if (ShareService.networkMode) addresses() + ":" + ShareService.PORT else "127.0.0.1:" + ShareService.PORT + " (adb forward)"))
        s.put("stream", Streams.get(a).status())
        s.put("clients", JSONArray(Store.pairs(a).clients().map { JSONObject().put("id", it.id).put("name", it.name).put("scopes", JSONArray(it.scopes.sorted())).put("uses", it.uses).put("last_used_ms", it.lastUsedMs) }))
        s.put("host", HostStatus(a).status())
        return s
    }

    private fun addresses(): String = try {
        NetworkInterface.getNetworkInterfaces().toList().filter { it.isUp && !it.isLoopback }.flatMap { it.inetAddresses.toList() }
            .filter { it.address.size == 4 }.joinToString(" / ") { it.hostAddress ?: "" }
    } catch (e: Exception) { "?" }
}
