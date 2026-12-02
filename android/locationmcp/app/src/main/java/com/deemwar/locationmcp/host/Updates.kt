package com.deemwar.locationmcp.host

import android.content.Context
import com.deemwar.locationmcp.AndroidDevice
import com.deemwar.locationmcp.BuildConfig
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.update.ApplyResult
import com.deemwar.locationmcp.update.CheckResult
import com.deemwar.locationmcp.update.Fetcher
import com.deemwar.locationmcp.update.Health
import com.deemwar.locationmcp.update.UpdateKeys
import com.deemwar.locationmcp.update.Updater
import com.deemwar.locationmcp.update.Verifier
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

/** HTTPS only (debug builds may use the local test channel). No redirects: the channel URL is the only place bytes come from. */
class HttpFetcher(private val base: String) : Fetcher {
    override fun get(name: String, maxBytes: Long): ByteArray {
        if (!BuildConfig.DEBUG && !base.startsWith("https://")) throw IOException("update channel must be https")
        val c = URL(base + name).openConnection() as HttpURLConnection
        c.instanceFollowRedirects = false; c.connectTimeout = 10_000; c.readTimeout = 30_000
        c.setRequestProperty("Cache-Control", "no-cache")
        try {
            if (c.responseCode != 200) throw IOException("HTTP ${c.responseCode}")
            val out = java.io.ByteArrayOutputStream()
            c.inputStream.use { i -> val b = ByteArray(16 * 1024); while (true) { val r = i.read(b); if (r < 0) break; out.write(b, 0, r); if (out.size() > maxBytes) throw IOException("response larger than allowed") } }
            return out.toByteArray()
        } finally { c.disconnect() }
    }
}

/** The health checks that run before a swap is committed. A candidate module is tried in its own throwaway process. */
class AppHealth(private val ctx: Context) : Health {
    override fun logicOk(wasm: File, expectCode: Int): Boolean {
        val host = LogicHost(File(ctx.applicationInfo.nativeLibraryDir, "liblogichost.so")) { null }
        return try {
            if (!host.start(wasm)) return false
            val r = host.request("ping", timeoutMs = 10_000)?.optJSONObject("result") ?: return false
            r.optBoolean("ok") && r.optString("code") == expectCode.toString() && host.request("tools", timeoutMs = 10_000)?.optJSONArray("result") != null
        } finally { host.stop() }
    }
    override fun uiOk(dir: File): Boolean = File(dir, "index.html").isFile && File(dir, "bundle.json").isFile
}

class Updates private constructor(val app: Context) {
    val updater = Updater(
        File(app.filesDir, "updates"), HttpFetcher(BuildConfig.UPDATE_BASE_URL),
        Verifier(listOf(UpdateKeys.PRIMARY, UpdateKeys.BACKUP) + if (BuildConfig.DEBUG) listOf(UpdateKeys.TEST) else emptyList()),
        BuildConfig.HOST_API, mapOf("ui" to BuildConfig.BASELINE_UI_CODE, "logic" to BuildConfig.BASELINE_LOGIC_CODE), AppHealth(app),
    )
    @Volatile var lastCheck: CheckResult? = null
    @Volatile var lastApply: ApplyResult? = null

    fun check(): CheckResult = updater.check().also { lastCheck = it }

    fun apply(): ApplyResult {
        val c = lastCheck?.takeIf { it.offers.isNotEmpty() } ?: check()
        val r = updater.apply(c.offers)
        lastApply = r
        if (r.applied.any { it.kind == "logic" } || r.rolledBack.any { it.kind == "logic" }) LogicRuntime.get(app).reload()
        lastCheck = null
        return r
    }

    companion object {
        @Volatile private var inst: Updates? = null
        fun get(c: Context): Updates = inst ?: synchronized(this) { inst ?: Updates(c.applicationContext).also { inst = it } }
    }
}
