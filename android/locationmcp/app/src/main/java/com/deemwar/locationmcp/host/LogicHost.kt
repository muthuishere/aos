package com.deemwar.locationmcp.host

import org.json.JSONObject
import java.io.BufferedWriter
import java.io.File
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit

/**
 * The stable Go binary (liblogichost.so, in the native library directory: the one place Android lets an app run its own
 * binary) running a logic module that is WebAssembly. Talks over stdin/stdout only: no port, no token, nothing else can reach it.
 * A module's request for the location comes back here as a "hostcall" line and is answered by [locate].
 */
class LogicHost(private val binary: File, private val locate: (maxAgeSec: Int) -> JSONObject?) {
    private var proc: Process? = null
    private var out: BufferedWriter? = null
    private val lines = LinkedBlockingQueue<String>()
    private var nextId = 1L

    fun alive() = proc?.isAlive == true

    @Synchronized fun start(wasm: File, timeoutMs: Long = 20_000): Boolean {
        stop()
        if (!binary.exists() || !wasm.exists()) return false
        val p = try { ProcessBuilder(binary.path).redirectErrorStream(false).redirectError(File("/dev/null")).start() } catch (e: Exception) { return false }
        proc = p; out = p.outputStream.bufferedWriter(); lines.clear()
        Thread({ try { p.inputStream.bufferedReader().forEachLine { lines.put(it) } } catch (_: Exception) {} }, "logichost-reader").apply { isDaemon = true }.start()
        val r = request("load", path = wasm.path, timeoutMs = timeoutMs)
        if (r?.optBoolean("ok") != true) { stop(); return false }
        return true
    }

    /** One request, one answer. Returns the response object or null when the host died or timed out (it is then stopped). */
    @Synchronized fun request(op: String, name: String? = null, args: JSONObject? = null, path: String? = null, timeoutMs: Long = 20_000): JSONObject? {
        val w = out ?: return null
        val id = nextId++
        val req = JSONObject().put("id", id).put("op", op)
        name?.let { req.put("name", it) }; args?.let { req.put("args", it) }; path?.let { req.put("path", it) }
        try { w.write(req.toString()); w.write("\n"); w.flush() } catch (e: Exception) { stop(); return null }
        val deadline = System.currentTimeMillis() + timeoutMs
        while (true) {
            val left = deadline - System.currentTimeMillis()
            val line = if (left <= 0) null else lines.poll(left, TimeUnit.MILLISECONDS)
            if (line == null) { stop(); return null }
            val o = try { JSONObject(line) } catch (e: Exception) { continue }
            when {
                o.has("hostcall") -> {
                    val reply = JSONObject()
                    val doc = if (o.optString("hostcall") == "location") locate(o.optInt("max_age", 30)) else null
                    reply.put("result", doc ?: JSONObject())
                    try { w.write(reply.toString()); w.write("\n"); w.flush() } catch (e: Exception) { stop(); return null }
                }
                o.has("log") -> {} // module log lines are dropped: they must never become a place coordinates leak
                o.optLong("id", -1) == id -> return o
            }
        }
    }

    @Synchronized fun stop() {
        try { out?.write("{\"op\":\"quit\"}\n"); out?.flush() } catch (_: Exception) {}
        proc?.destroy(); proc = null; out = null
    }
}
