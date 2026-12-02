package com.deemwar.locationmcp

import android.Manifest
import android.app.Activity
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.View
import android.app.AlertDialog
import android.widget.Button
import android.widget.CheckBox
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.Switch
import android.widget.TextView
import java.net.NetworkInterface
import java.text.DateFormat
import java.util.Date

/** One screen: permission, start/stop sharing, pairing code, paired clients. No tracking, no history. */
class MainActivity : Activity() {
    private lateinit var info: TextView
    private lateinit var clientsBox: LinearLayout
    private lateinit var net: Switch
    private lateinit var allowAos: CheckBox
    private lateinit var allowStream: CheckBox
    private lateinit var allowLogic: CheckBox
    private lateinit var updInfo: TextView
    private lateinit var streamInfo: TextView
    private var code: String? = null
    private var codeUntil = 0L
    private val ui = Handler(Looper.getMainLooper())
    private val tick = object : Runnable { override fun run() { render(); ui.postDelayed(this, 2000) } }
    private var lastInfo = ""
    private var lastClients = ""

    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        val col = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; setPadding(40, 60, 40, 40) }
        setContentView(ScrollView(this).apply { addView(col) })
        fun text(s: String, size: Float = 16f) = TextView(this).apply { text = s; textSize = size; setPadding(0, 12, 0, 12); col.addView(this) }
        fun button(s: String, f: () -> Unit) = Button(this).apply { text = s; setOnClickListener { f() }; col.addView(this) }

        text("Deemwar Location", 24f)
        text("Lets an agent you paired ask this phone for one GPS fix. Nothing is tracked or stored.")
        info = text("")
        button("Allow location") { askPermissions() }
        net = Switch(this).apply { text = "Allow other devices (WireGuard / Wi-Fi), not just this phone / USB"; col.addView(this) }
        button("Share for 1 hour") { start(60) }
        button("Share for 4 hours") { start(240) }
        button("Share until I stop it") { start(0) }
        button("Stop sharing") { ShareService.stop(this) }
        text("Location updates (optional)", 20f)
        streamInfo = text("")
        button("Start location updates") { confirmStream() }
        button("Stop location updates") { Streams.get(this).stop(); render() }
        text("Pairing", 20f)
        allowAos = CheckBox(this).apply { text = "Also allow AOS tools (files, processes, run commands)"; col.addView(this) }
        allowStream = CheckBox(this).apply { text = "Also allow setting up location updates"; col.addView(this) }
        allowLogic = CheckBox(this).apply { text = "Also allow updatable logic tools"; col.addView(this) }
        button("New pairing code") { code = Store.pairs(this).newCode(setOfNotNull(
            if (allowAos.isChecked) com.deemwar.locationmcp.core.PairStore.AOS else null,
            if (allowStream.isChecked) com.deemwar.locationmcp.core.PairStore.STREAM else null,
            if (allowLogic.isChecked) com.deemwar.locationmcp.core.PairStore.LOGIC else null)); codeUntil = System.currentTimeMillis() + 15 * 60_000L; render() }
        clientsBox = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL; col.addView(this) }
        text("Updates (safe mode)", 20f)
        updInfo = text("")
        button("Check for updates") { updateAction { val c = com.deemwar.locationmcp.host.Updates.get(this).check(); "${c.status.name.lowercase()}: ${c.reason}" + c.offers.joinToString("") { "\n  ${it.kind} ${it.version}" } } }
        button("Install update") { updateAction { val r = com.deemwar.locationmcp.host.Updates.get(this).apply(); "applied ${r.applied.size}, rolled back ${r.rolledBack.size}" + r.failed.joinToString("") { "\n  $it" } } }
        button("Use built-in screens and logic") { updateAction {
            val u = com.deemwar.locationmcp.host.Updates.get(this).updater; u.resetToBaseline("ui"); u.resetToBaseline("logic")
            com.deemwar.locationmcp.host.LogicRuntime.get(this).reload(); "reset to the versions built into the app" } }
        button("Open the app screens") { startActivity(android.content.Intent(this, com.deemwar.locationmcp.host.UiActivity::class.java)) }
    }

    override fun onResume() { super.onResume(); ui.post(tick) }
    override fun onPause() { super.onPause(); ui.removeCallbacks(tick) }

    private fun askPermissions() {
        val want = mutableListOf(Manifest.permission.ACCESS_FINE_LOCATION, Manifest.permission.ACCESS_COARSE_LOCATION)
        if (Build.VERSION.SDK_INT >= 33) want += Manifest.permission.POST_NOTIFICATIONS
        requestPermissions(want.toTypedArray(), 1)
    }

    private fun start(minutes: Int) {
        if (!has(Manifest.permission.ACCESS_FINE_LOCATION) && !has(Manifest.permission.ACCESS_COARSE_LOCATION)) { askPermissions(); return }
        ShareService.start(this, minutes, net.isChecked)
    }

    private fun updateAction(f: () -> String) {
        updInfo.text = "working\u2026"
        Thread { val s = try { f() } catch (e: Exception) { "failed" }; ui.post { updInfo.text = s + "\n" + updSummary() } }.start()
    }

    private fun updSummary(): String { val s = com.deemwar.locationmcp.host.Updates.get(this).updater.summary()
        return "UI code ${s.getInt("ui_code")}, logic code ${s.getInt("logic_code")}, sequence ${s.getLong("sequence")}" }

    private fun confirmStream() {
        val s = Streams.get(this)
        val cfg = s.config() ?: return
        if (!has(Manifest.permission.ACCESS_FINE_LOCATION) && !has(Manifest.permission.ACCESS_COARSE_LOCATION)) { askPermissions(); return }
        val host = try { java.net.URI(cfg.url).host } catch (e: Exception) { "?" }
        AlertDialog.Builder(this).setTitle("Send my location?")
            .setMessage("Send my position to $host at most every ${cfg.intervalS} s" + (if (cfg.minDistanceM > 0) " and after moving ${cfg.minDistanceM.toInt()} m" else "") +
                ", until I stop it. A notification stays on while it runs.")
            .setPositiveButton("Start") { _, _ -> s.startByPerson(); render() }
            .setNegativeButton("Cancel", null).show()
    }

    private fun has(p: String) = checkSelfPermission(p) == PackageManager.PERMISSION_GRANTED

    private fun render() {
        val perm = when {
            has(Manifest.permission.ACCESS_FINE_LOCATION) -> "precise"
            has(Manifest.permission.ACCESS_COARSE_LOCATION) -> "approximate only (turn on Precise in app settings)"
            else -> "not allowed"
        }
        val share = if (ShareService.running) {
            val left = if (ShareService.endsAtMs == 0L) "until you stop it" else "${(ShareService.endsAtMs - System.currentTimeMillis()) / 60000} min left"
            "ON, ${if (ShareService.networkMode) "network" else "this phone only"}, $left"
        } else "off"
        val addr = if (ShareService.running && ShareService.networkMode) "\nAddress: ${addresses()}:${ShareService.PORT}" else
            if (ShareService.running) "\nAddress: 127.0.0.1:${ShareService.PORT} (adb forward)" else ""
        val c = code?.takeIf { System.currentTimeMillis() < codeUntil }
        val ss = Streams.get(this).status()
        val streamText = if (Streams.get(this).config() == null) "Not set up. A paired agent can set a destination; nothing is sent until you start it here."
            else "Destination: ${Streams.get(this).config()!!.url.substringAfter("://").substringBefore("/")} every ${Streams.get(this).config()!!.intervalS}s\nState: ${ss.getString("state")}, delivered ${ss.getLong("delivered")}, queued ${ss.getInt("queued")}" +
            (if (!ss.isNull("last_error")) "\nLast problem: ${ss.getString("last_error")}" else "")
        if (streamText != streamInfo.text.toString()) streamInfo.text = streamText
        if (updInfo.text.isEmpty()) updInfo.text = updSummary()
        val shown = "Location permission: $perm\nSharing: $share$addr" +
            (if (c != null) "\n\nPairing code: $c  (one use, 15 min)" else "")
        if (shown != lastInfo) { lastInfo = shown; info.text = shown }   // redraw only on change
        net.isEnabled = !ShareService.running
        val clients = Store.pairs(this).clients()
        val sig = clients.joinToString("|") { "${it.id}:${it.uses}:${it.lastUsedMs}" }
        if (sig == lastClients) return
        lastClients = sig
        clientsBox.removeAllViews()
        for (cl in clients) {
            clientsBox.addView(TextView(this).apply {
                val last = if (cl.lastUsedMs == 0L) "never used" else "last used " + DateFormat.getDateTimeInstance().format(Date(cl.lastUsedMs))
                text = "${cl.name}: ${cl.uses} requests, $last"
            })
            clientsBox.addView(Button(this).apply { text = "Revoke ${cl.name}"; setOnClickListener { Store.pairs(this@MainActivity).revoke(cl.id); render() } })
        }
    }

    private fun addresses(): String = try {
        NetworkInterface.getNetworkInterfaces().toList().filter { it.isUp && !it.isLoopback }
            .flatMap { it.inetAddresses.toList() }.filter { it.address.size == 4 }.joinToString(" / ") { it.hostAddress ?: "" }
    } catch (e: Exception) { "?" }

    override fun onRequestPermissionsResult(rc: Int, p: Array<out String>, r: IntArray) { render() }
}
