package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject
import java.io.BufferedReader
import java.io.InputStreamReader
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.net.URLDecoder
import java.time.Instant
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors
import java.util.concurrent.Future
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong

/**
 * Parses `deemwar-mcp://pair?api=https://mcpconsoleapi.deemwar.com&code=...&name=aos`
 * (or a bare pair code pasted manually, defaulting to mcpconsoleapi.deemwar.com / aos).
 */
data class RelayPairUri(val api: String, val code: String, val name: String) {
    val apiHost: String get() = try { URI(api).host ?: api } catch (_: Exception) { api }

    companion object {
        const val DEFAULT_API = "https://mcpconsoleapi.deemwar.com"
        const val DEFAULT_NAME = "aos"

        fun parse(raw: String, fallbackApi: String = DEFAULT_API, fallbackName: String = DEFAULT_NAME): RelayPairUri? {
            val s = raw.trim()
            if (s.isEmpty()) return null
            if (!s.contains("://")) {
                // Bare code pasted manually
                if (s.length < 4 || s.any { it.isWhitespace() }) return null
                return RelayPairUri(fallbackApi.trimEnd('/'), s, fallbackName)
            }
            val uri = try { URI(s) } catch (_: Exception) { return null }
            if (!uri.scheme.equals("deemwar-mcp", ignoreCase = true)) return null
            val q = parseQuery(uri.rawQuery ?: "")
            val code = q["code"]?.trim().orEmpty()
            if (code.isEmpty()) return null
            val api = (q["api"]?.trim().orEmpty().ifEmpty { fallbackApi }).trimEnd('/')
            if (UrlPolicy.check(api) != null) return null
            val name = q["name"]?.trim().orEmpty().ifEmpty { fallbackName }
            return RelayPairUri(api, code, name)
        }

        private fun parseQuery(raw: String): Map<String, String> {
            val out = LinkedHashMap<String, String>()
            if (raw.isEmpty()) return out
            for (part in raw.split('&')) {
                val idx = part.indexOf('=')
                if (idx <= 0) continue
                val k = URLDecoder.decode(part.substring(0, idx), "UTF-8")
                val v = URLDecoder.decode(part.substring(idx + 1), "UTF-8")
                out[k] = v
            }
            return out
        }
    }
}

data class RelayConfig(
    val api: String,
    val token: String,
    val refreshToken: String,
    val expiresAt: String,
    val tenant: String,
    val name: String,
    val url: String,
    val relayUrl: String,
    val refreshUrl: String,
) {
    fun toJson(): JSONObject = JSONObject()
        .put("api", api)
        .put("token", token)
        .put("refresh_token", refreshToken)
        .put("expires_at", expiresAt)
        .put("tenant", tenant)
        .put("name", name)
        .put("url", url)
        .put("relay", relayUrl)
        .put("refresh", refreshUrl)

    companion object {
        fun fromJson(o: JSONObject): RelayConfig? {
            val token = o.optString("token", "")
            val relay = o.optString("relay", "")
            if (token.isBlank() || relay.isBlank()) return null
            return RelayConfig(
                api = o.optString("api", RelayPairUri.DEFAULT_API),
                token = token,
                refreshToken = o.optString("refresh_token", ""),
                expiresAt = o.optString("expires_at", ""),
                tenant = o.optString("tenant", ""),
                name = o.optString("name", RelayPairUri.DEFAULT_NAME),
                url = o.optString("url", ""),
                relayUrl = relay.trimEnd('/'),
                refreshUrl = o.optString("refresh", "").trimEnd('/'),
            )
        }
    }
}

class RelayStore(private val kv: KV) {
    @Synchronized fun get(): RelayConfig? {
        val raw = kv.get("relay_config") ?: return null
        return try { RelayConfig.fromJson(JSONObject(raw)) } catch (_: Exception) { null }
    }

    @Synchronized fun save(cfg: RelayConfig) {
        kv.put("relay_config", cfg.toJson().toString())
    }

    @Synchronized fun clear() {
        kv.put("relay_config", "")
    }
}

/**
 * Pure outbound HTTPS client implementing 007-relayed-mcp.md:
 * - POST <api>/v1/relayed-mcp/pair/exchange
 * - POST <refreshUrl> (long-lived revocable dmrr_ -> 30-min dmrm_)
 * - POST <relayUrl>/session (hello)
 * - GET  <relayUrl>/events?session=<id>&after=<seq> (25s NDJSON long-poll)
 * - POST <relayUrl>/push?session=<id>&seq=<n> (NDJSON result push)
 */
class RelayClient(
    private val store: RelayStore,
    private val deviceName: String,
    private val appVersion: String,
    private val capabilitiesProvider: () -> JSONObject,
    private val scopesProvider: () -> List<String>,
    private val mcpInvoker: (body: String, scopes: Set<String>, caller: String, channel: String, voice: Boolean) -> JSONObject?,
    private val pausedProvider: () -> Boolean = { false },
) {
    private val running = AtomicBoolean(false)
    private val pushSeq = AtomicLong(0)
    private val workers = Executors.newCachedThreadPool()
    private val inflight = ConcurrentHashMap<String, Future<*>>()
    @Volatile private var loopThread: Thread? = null
    @Volatile private var activeConn: HttpURLConnection? = null
    @Volatile private var activeSessionId: String? = null

    @Volatile var state: String = "disconnected"
        private set
    @Volatile var lastError: String = ""
        private set
    @Volatile var lastSeenMs: Long = 0L
        private set
    @Volatile var callsHandled: Int = 0
        private set
    @Volatile var lastCaller: String = ""
        private set

    fun exchange(pair: RelayPairUri): RelayConfig {
        val req = JSONObject()
            .put("code", pair.code)
            .put("device", deviceName)
            .put("kind", "mobile")
            .put("app_version", appVersion)
        val (code, body) = httpPost("${pair.api}/v1/relayed-mcp/pair/exchange", null, req.toString(), timeoutMs = 15_000)
        if (code !in 200..299) {
            val msg = try { JSONObject(body).optString("error", body) } catch (_: Exception) { body }
            throw RuntimeException("Pairing failed ($code): ${msg.take(160)}")
        }
        val j = JSONObject(body).put("api", pair.api)
        val cfg = RelayConfig.fromJson(j) ?: throw RuntimeException("Invalid pairing response from server")
        store.save(cfg)
        lastError = ""
        return cfg
    }

    fun start() {
        val cfg = store.get() ?: return
        if (!running.compareAndSet(false, true)) return
        state = "connecting"
        lastError = ""
        val t = Thread({ runLoop(cfg) }, "cloud-relay")
        t.isDaemon = true
        loopThread = t
        t.start()
    }

    fun stop() {
        running.set(false)
        activeSessionId = null
        for ((_, f) in inflight) f.cancel(true)
        inflight.clear()
        try { activeConn?.disconnect() } catch (_: Exception) {}
        loopThread?.interrupt()
        loopThread = null
        if (state != "revoked") state = "disconnected"
    }

    /** Push updated capabilities/scopes/pause state immediately to the relay so Console/CLI update live. */
    fun pushState() {
        val cfg = store.get() ?: return
        val sid = activeSessionId ?: return
        if (!running.get()) return
        workers.execute {
            val paused = pausedProvider()
            val msg = JSONObject()
                .put("type", "state")
                .put("sharing", !paused)
                .put("paused", paused)
                .put("scopes", JSONArray(scopesProvider()))
                .put("capabilities_summary", capabilitiesProvider())
                .put("app_version", appVersion)
            val seq = pushSeq.incrementAndGet()
            try {
                httpPost("${cfg.relayUrl}/push?session=$sid&seq=$seq", cfg.token, msg.toString() + "\n", timeoutMs = 10_000, contentType = "application/x-ndjson")
            } catch (_: Exception) {}
        }
    }

    fun disconnectAndForget() {
        stop()
        store.clear()
        state = "disconnected"
        lastError = ""
        callsHandled = 0
        lastCaller = ""
    }

    fun statusJson(): JSONObject {
        val cfg = store.get()
        return JSONObject()
            .put("paired", cfg != null)
            .put("state", if (cfg == null && state != "revoked") "disconnected" else state)
            .put("url", cfg?.url ?: "")
            .put("tenant", cfg?.tenant ?: "")
            .put("name", cfg?.name ?: "")
            .put("api", cfg?.api ?: "")
            .put("last_seen_ms", lastSeenMs)
            .put("calls_handled", callsHandled)
            .put("last_caller", lastCaller)
            .put("last_error", lastError)
    }

    private fun runLoop(initialCfg: RelayConfig) {
        var cfg = initialCfg
        var backoffMs = 1000L
        while (running.get()) {
            try {
                state = if (lastSeenMs == 0L) "connecting" else "reconnecting"
                val sessionId = openSession(cfg)
                if (sessionId == null) {
                    // Try token refresh on 401
                    val refreshed = tryRefresh(cfg)
                    if (refreshed == null) {
                        if (!running.get() || state == "revoked") return
                        sleep(backoffMs)
                        backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
                        continue
                    }
                    cfg = refreshed
                    continue
                }

                state = "online"
                activeSessionId = sessionId
                lastError = ""
                lastSeenMs = System.currentTimeMillis()
                backoffMs = 1000L
                var afterSeq = 0L

                while (running.get()) {
                    val (code, lines) = pollEvents(cfg, sessionId, afterSeq)
                    if (!running.get()) break
                    when (code) {
                        200 -> {
                            lastSeenMs = System.currentTimeMillis()
                            for (line in lines) {
                                if (line.isBlank()) continue
                                val ev = try { JSONObject(line) } catch (_: Exception) { continue }
                                val seq = ev.optLong("seq", 0L)
                                if (seq > afterSeq) afterSeq = seq
                                when (ev.optString("type")) {
                                    "call" -> if (ev.optString("method") == "mcp") handleCallAsync(cfg, sessionId, ev)
                                    "cancel" -> cancelCall(ev.optString("id", ""))
                                }
                            }
                        }
                        401 -> {
                            val refreshed = tryRefresh(cfg)
                            if (refreshed != null) cfg = refreshed
                            break
                        }
                        404 -> {
                            // Session expired or replaced -> re-open
                            break
                        }
                        else -> {
                            lastError = "poll error ($code)"
                            break
                        }
                    }
                }
            } catch (e: Exception) {
                if (!running.get()) break
                lastError = e.message ?: "connection lost"
                state = "reconnecting"
                sleep(backoffMs)
                backoffMs = (backoffMs * 2).coerceAtMost(30_000L)
            }
        }
        if (state != "revoked") state = "disconnected"
    }

    private fun openSession(cfg: RelayConfig): String? {
        val scopes = scopesProvider()
        val hello = JSONObject()
            .put("type", "hello")
            .put("protocol", 1)
            .put("name", cfg.name)
            .put("device", deviceName)
            .put("kind", "mobile")
            .put("app_version", appVersion)
            .put("scopes", JSONArray(scopes))
            .put("capabilities_summary", capabilitiesProvider())
            .put("sharing", true)
            .put("publish", true)
        val (code, body) = httpPost("${cfg.relayUrl}/session", cfg.token, hello.toString(), timeoutMs = 15_000)
        if (code == 401) return null
        if (code !in 200..299) throw RuntimeException("session failed ($code): ${body.take(120)}")
        return JSONObject(body).optString("session_id", "").ifBlank { throw RuntimeException("missing session_id") }
    }

    private fun tryRefresh(cfg: RelayConfig): RelayConfig? {
        val refreshUrl = cfg.refreshUrl.ifBlank { "${cfg.api}/v1/relayed-mcp/device/token/refresh" }
        val bearer = cfg.refreshToken.ifBlank { cfg.token }
        val (code, body) = httpPost(refreshUrl, bearer, "", timeoutMs = 15_000)
        if (code == 401 || code == 403) {
            store.clear()
            state = "revoked"
            lastError = "Device revoked in MCP Store. Scan a new QR code to reconnect."
            running.set(false)
            return null
        }
        if (code !in 200..299) {
            lastError = "refresh failed ($code)"
            return null
        }
        val j = JSONObject(body)
        val next = cfg.copy(
            token = j.optString("token", cfg.token),
            refreshToken = j.optString("refresh_token", cfg.refreshToken).ifBlank { cfg.refreshToken },
            expiresAt = j.optString("expires_at", cfg.expiresAt),
            url = j.optString("url", cfg.url).ifBlank { cfg.url },
        )
        store.save(next)
        return next
    }

    private fun pollEvents(cfg: RelayConfig, sessionId: String, afterSeq: Long): Pair<Int, List<String>> {
        val u = URL("${cfg.relayUrl}/events?session=$sessionId&after=$afterSeq")
        val c = (u.openConnection() as HttpURLConnection).apply {
            requestMethod = "GET"
            connectTimeout = 10_000
            readTimeout = 35_000
            setRequestProperty("Authorization", "Bearer ${cfg.token}")
            setRequestProperty("Accept", "application/x-ndjson")
        }
        activeConn = c
        return try {
            val code = c.responseCode
            val stream = if (code in 200..299) c.inputStream else (c.errorStream ?: return code to emptyList())
            val lines = BufferedReader(InputStreamReader(stream, Charsets.UTF_8)).readLines()
            code to lines
        } finally {
            if (activeConn === c) activeConn = null
            c.disconnect()
        }
    }

    private fun cancelCall(callId: String) {
        if (callId.isBlank()) return
        inflight.remove(callId)?.cancel(true)
    }

    private fun isPastDeadline(deadlineStr: String): Boolean {
        if (deadlineStr.isBlank()) return false
        return try {
            Instant.now().isAfter(Instant.parse(deadlineStr))
        } catch (_: Exception) {
            false
        }
    }

    private fun handleCallAsync(cfg: RelayConfig, sessionId: String, ev: JSONObject) {
        val callId = ev.optString("id", "")
        val task = workers.submit {
            try {
                val params = ev.optJSONObject("params") ?: JSONObject()
                val who = params.optString("who", "")
                val voice = params.optBoolean("voice", false)
                val channel = if (voice) "voice" else "relay"
                if (who.isNotBlank()) lastCaller = who
                val bodyObj = params.opt("body")
                val bodyStr = when (bodyObj) {
                    is JSONObject -> bodyObj.toString()
                    is String -> bodyObj
                    else -> "{}"
                }

                val deadline = params.optString("deadline", "")
                val reply = if (isPastDeadline(deadline)) {
                    val reqId = try {
                        val parsed = JSONObject(bodyStr)
                        if (parsed.has("id")) parsed.get("id") else JSONObject.NULL
                    } catch (_: Exception) { JSONObject.NULL }
                    val rpcErr = JSONObject()
                        .put("jsonrpc", "2.0")
                        .put("id", reqId)
                        .put("error", JSONObject()
                            .put("code", -32005)
                            .put("message", "call deadline expired")
                            .put("data", JSONObject().put("notRun", true)))
                    JSONObject().put("type", "result").put("id", callId).put("result", rpcErr)
                } else {
                    try {
                        val res = mcpInvoker(bodyStr, scopesProvider().toSet(), who, channel, voice)
                        callsHandled++
                        JSONObject().put("type", "result").put("id", callId).put("result", res ?: JSONObject())
                    } catch (e: InterruptedException) {
                        return@submit
                    } catch (e: Exception) {
                        JSONObject().put("type", "result").put("id", callId).put("error", e.message ?: "call failed")
                    }
                }
                if (Thread.currentThread().isInterrupted) return@submit
                val seq = pushSeq.incrementAndGet()
                try {
                    httpPost("${cfg.relayUrl}/push?session=$sessionId&seq=$seq", cfg.token, reply.toString() + "\n", timeoutMs = 15_000, contentType = "application/x-ndjson")
                } catch (_: Exception) {}
            } finally {
                if (callId.isNotBlank()) inflight.remove(callId)
            }
        }
        if (callId.isNotBlank()) inflight[callId] = task
    }

    private fun httpPost(url: String, bearer: String?, body: String, timeoutMs: Int, contentType: String = "application/json"): Pair<Int, String> {
        val c = (URL(url).openConnection() as HttpURLConnection).apply {
            requestMethod = "POST"
            connectTimeout = 10_000
            readTimeout = timeoutMs
            doOutput = true
            setRequestProperty("Content-Type", contentType)
            if (!bearer.isNullOrBlank()) setRequestProperty("Authorization", "Bearer $bearer")
        }
        return try {
            c.outputStream.use { it.write(body.toByteArray(Charsets.UTF_8)) }
            val code = c.responseCode
            val stream = if (code in 200..299) c.inputStream else c.errorStream
            val text = stream?.bufferedReader(Charsets.UTF_8)?.use { it.readText() } ?: ""
            code to text
        } finally {
            c.disconnect()
        }
    }

    private fun sleep(ms: Long) {
        try { Thread.sleep(ms) } catch (_: InterruptedException) {}
    }
}
