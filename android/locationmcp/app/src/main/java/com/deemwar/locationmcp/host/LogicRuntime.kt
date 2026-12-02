package com.deemwar.locationmcp.host

import android.content.Context
import com.deemwar.locationmcp.AndroidDevice
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.core.LogicBridge
import org.json.JSONArray
import org.json.JSONObject
import java.io.File

/**
 * The live logic host. Starts on first use with the active downloaded module, or the baseline built into the APK.
 * If the active module will not start, or the host keeps dying, the updater is told (it rolls back one step and
 * remembers the bad version) and the previous or baseline module takes over.
 */
class LogicRuntime private constructor(private val app: Context) : LogicBridge {
    private val binary = File(app.applicationInfo.nativeLibraryDir, "liblogichost.so")
    private val host = LogicHost(binary) { maxAge ->
        try { LogicLocation.doc(app, maxAge) } catch (e: Exception) { null }
    }
    @Volatile var version: String? = null; @Volatile var code: String? = null
    @Volatile private var failedStarts = 0

    fun available() = binary.exists()

    private fun baselineWasm(): File {
        // one copy per app version: the file is data from the APK, rewritten whenever the APK changes
        val f = File(app.filesDir, "baseline/logic-baseline-${com.deemwar.locationmcp.BuildConfig.VERSION_CODE}.wasm"); f.parentFile!!.mkdirs()
        if (!f.exists() || f.length() == 0L) {
            f.parentFile!!.listFiles()?.forEach { it.delete() }
            val tmp = File(f.path + ".part")
            app.assets.open("logic-baseline.wasm").use { i -> tmp.outputStream().use { o -> i.copyTo(o) } }
            tmp.renameTo(f)
        }
        return f
    }

    @Synchronized private fun ensure(): Boolean {
        if (host.alive()) return true
        val updater = Updates.get(app).updater
        repeat(3) { // active module, then (after a rollback) the previous one, then the baseline
            val wasm = updater.activeLogicWasm() ?: baselineWasm()
            val usingDownloaded = updater.activeLogicWasm() != null
            if (host.start(wasm)) {
                val p = host.request("ping", timeoutMs = 10_000)?.optJSONObject("result")
                if (p?.optBoolean("ok") == true) { version = p.optString("version"); code = p.optString("code"); failedStarts = 0; return true }
                host.stop()
            }
            if (!usingDownloaded || !updater.reportBad("logic")) return false
        }
        return false
    }

    @Synchronized fun reload() { host.stop(); version = null; code = null }

    override fun tools(): JSONArray? {
        if (!ensure()) return null
        return host.request("tools")?.optJSONArray("result")
    }

    override fun call(name: String, args: JSONObject): JSONObject? {
        if (!ensure()) return null
        val r = host.request("call", name = name, args = args)
        if (r?.optBoolean("fatal") == true) { // the module keeps failing (e.g. runs past its deadline every time): roll it back
            Updates.get(app).updater.reportBad("logic"); reload()
            return JSONObject().put("error", "the logic module kept failing and was rolled back; try again")
        }
        if (r == null) { // the host died or hung: one restart, then blame the module
            if (++failedStarts >= 2) { Updates.get(app).updater.reportBad("logic"); failedStarts = 0 }
            return null
        }
        return r.optJSONObject("result") ?: JSONObject().put("error", r.optString("error", "logic error"))
    }

    /** Version of the module that is (or would be) running, for status. Starts it if needed. */
    fun info(): JSONObject { ensure(); return JSONObject().put("code", code?.toIntOrNull() ?: JSONObject.NULL).put("version", version ?: JSONObject.NULL) }

    companion object {
        @Volatile private var inst: LogicRuntime? = null
        fun get(c: Context): LogicRuntime = inst ?: synchronized(this) { inst ?: LogicRuntime(c.applicationContext).also { inst = it } }
    }
}

object LogicLocation {
    /** The same document get_location returns, for a module that asked for it. Needs the location permission; says so when it is missing. */
    fun doc(ctx: Context, maxAgeSec: Int): JSONObject = LocationService(AndroidDevice(ctx)).get(maxAgeSec.coerceIn(0, 600) * 1000L, 8_000)
}
