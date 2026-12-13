package com.deemwar.locationmcp

import android.content.Context
import com.deemwar.locationmcp.core.KV
import com.deemwar.locationmcp.core.Sender
import com.deemwar.locationmcp.core.StreamConfig
import com.deemwar.locationmcp.core.StreamControl
import com.deemwar.locationmcp.core.StreamEngine
import com.deemwar.locationmcp.core.UrlPolicy
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL
import java.security.SecureRandom

/**
 * Location delivery state. The destination is set by a paired agent (location.stream scope); delivery is started
 * only by startByPerson(), called from the confirm dialog on the phone. Nothing here runs until then.
 */
class Streams private constructor(private val app: Context) : StreamControl {
    private val kv = object : KV {
        private val sp = app.getSharedPreferences("stream", Context.MODE_PRIVATE)
        override fun get(key: String) = sp.getString(key, null)
        override fun put(key: String, value: String) { sp.edit().putString(key, value).apply() }
    }
    private val deviceId: String = kv.get("device_id") ?: ByteArray(8).also { SecureRandom().nextBytes(it) }
        .joinToString("") { "%02x".format(it) }.also { kv.put("device_id", it) }

    val engine = StreamEngine(Sender { url, bearer, body ->
        val c = URL(url).openConnection() as HttpURLConnection
        c.requestMethod = "POST"; c.doOutput = true; c.connectTimeout = 10_000; c.readTimeout = 10_000
        c.setRequestProperty("Content-Type", "application/json")
        if (bearer != null) c.setRequestProperty("Authorization", "Bearer $bearer")
        c.outputStream.use { it.write(body.toByteArray()) }
        try { c.responseCode } finally { c.disconnect() }
    }, deviceId = deviceId)

    fun config(): StreamConfig? = kv.get("cfg")?.let {
        val o = JSONObject(it)
        StreamConfig(o.getString("url"), o.optString("bearer").ifBlank { null }, o.getInt("interval"), o.getDouble("dist").toFloat())
    }

    override fun configure(cfg: StreamConfig): JSONObject {
        if (engine.running()) stop() // a changed destination needs the person's yes again
        kv.put("cfg", JSONObject().put("url", cfg.url).put("bearer", cfg.bearer ?: "").put("interval", cfg.intervalS).put("dist", cfg.minDistanceM.toDouble()).toString())
        return JSONObject().put("state", "configured").put("delivery", "off")
            .put("message", "Saved. Nothing is sent until the person opens the app, taps Start location updates and confirms.")
    }

    override fun status(): JSONObject = engine.status().put("configured", config() != null)
        .put("waiting_for_person", config() != null && !engine.running() && engine.status().getString("state") == "off")

    override fun stop(): JSONObject {
        engine.stop(); StreamService.stop(app)
        return status()
    }

    /** Only the confirm dialog calls this. */
    fun startByPerson(): Boolean {
        val cfg = config() ?: return false
        if (UrlPolicy.check(cfg.url) != null) return false
        engine.start(cfg)
        StreamService.start(app)
        return true
    }

    companion object {
        @Volatile private var inst: Streams? = null
        fun get(c: Context): Streams = inst ?: synchronized(this) { inst ?: Streams(c.applicationContext).also { inst = it } }
    }
}
