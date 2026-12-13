package com.deemwar.locationmcp.core

import org.json.JSONObject
import java.io.IOException
import java.net.URI
import kotlin.math.asin
import kotlin.math.cos
import kotlin.math.pow
import kotlin.math.sin
import kotlin.math.sqrt

/** Where and how often to deliver location events. Set by an agent, started only by the person. */
data class StreamConfig(val url: String, val bearer: String?, val intervalS: Int, val minDistanceM: Float) {
    companion object { const val MIN_INTERVAL_S = 5; const val MAX_INTERVAL_S = 3600 }
}

/** The agent-facing side. There is deliberately no start(): only the person starts delivery, on the phone. */
interface StreamControl {
    /** Validates and stores the destination; delivery stays off until the person opts in. */
    fun configure(cfg: StreamConfig): JSONObject
    fun status(): JSONObject
    fun stop(): JSONObject
}

fun interface Sender {
    /** POSTs the body, returns the HTTP status. Throws IOException when the destination cannot be reached. */
    fun post(url: String, bearer: String?, body: String): Int
}

/** https anywhere; plain http only to this phone, a private network, or a VPN address (WireGuard, Tailscale). */
object UrlPolicy {
    fun check(url: String): String? {
        val u = try { URI(url) } catch (e: Exception) { return "not a valid URL" }
        val scheme = u.scheme?.lowercase() ?: return "missing scheme"
        val host = u.host ?: return "missing host"
        if (u.userInfo != null) return "credentials in the URL are not allowed"
        if (scheme == "https") return null
        if (scheme != "http") return "only https (or http on a private network) is allowed"
        return if (isPrivate(host)) null else "plain http is only allowed to localhost, a private network or a VPN address; use https"
    }

    private fun isPrivate(h: String): Boolean {
        if (h == "localhost" || h == "[::1]" || h == "::1") return true
        val p = h.split('.').mapNotNull { it.toIntOrNull() }
        if (p.size != 4 || p.any { it !in 0..255 }) return h.startsWith("[fd") || h.startsWith("[fe80")
        return p[0] == 127 || p[0] == 10 || (p[0] == 172 && p[1] in 16..31) || (p[0] == 192 && p[1] == 168) ||
            (p[0] == 100 && p[1] in 64..127) || (p[0] == 169 && p[1] == 254)
    }
}

/**
 * Turns phone fixes into webhook deliveries: a gate (interval and distance), a bounded queue, and retry with
 * exponential backoff. Pure logic: the phone feeds fixes in and calls pump(); tests drive it with a fake clock.
 * Keeps no history beyond the queue of undelivered events.
 */
class StreamEngine(
    private val sender: Sender,
    private val clock: () -> Long = System::currentTimeMillis,
    private val deviceId: String,
    private val maxQueue: Int = 100,
    private val jitter: () -> Double = { Math.random() * 0.2 },
) {
    enum class State { OFF, RUNNING, AUTH_FAILED }

    private var cfg: StreamConfig? = null
    private var state = State.OFF
    private val queue = ArrayDeque<String>()
    private var seq = 0L
    private var lastSentFix: Fix? = null
    private var lastEnqueueMs = Long.MIN_VALUE
    private var attempts = 0
    private var nextAttemptMs = 0L
    private var delivered = 0L; private var failedAttempts = 0L; private var dropped = 0L
    private var lastError: String? = null; private var lastDeliveryMs = 0L; private var lastHttp = 0

    @Synchronized fun start(c: StreamConfig) {
        cfg = c; state = State.RUNNING; queue.clear(); lastSentFix = null; lastEnqueueMs = Long.MIN_VALUE
        attempts = 0; nextAttemptMs = 0; delivered = 0; failedAttempts = 0; dropped = 0; lastError = null; lastHttp = 0
    }

    @Synchronized fun stop() { state = State.OFF; queue.clear(); attempts = 0 }

    /** For the service's own teardown: keeps AUTH_FAILED visible instead of overwriting it with OFF. */
    @Synchronized fun stopIfRunning() { if (state == State.RUNNING) stop() }

    @Synchronized fun running() = state == State.RUNNING

    /** Returns true when the fix passed the gate and was queued. */
    @Synchronized fun onFix(f: Fix, permission: String, simulated: Boolean): Boolean {
        val c = cfg ?: return false
        if (state != State.RUNNING) return false
        val now = clock()
        if (lastEnqueueMs != Long.MIN_VALUE && now - lastEnqueueMs < c.intervalS * 1000L) return false
        val prev = lastSentFix
        if (prev != null && c.minDistanceM > 0 && distanceM(prev, f) < c.minDistanceM) return false
        lastEnqueueMs = now; lastSentFix = f
        val body = JSONObject().put("event", "location").put("seq", ++seq).put("device_id", deviceId)
            .put("latitude", f.latitude).put("longitude", f.longitude).put("accuracy_m", f.accuracyM.toDouble())
            .put("timestamp_ms", f.timeMs).put("provider", f.provider).put("mock", f.mock)
            .put("simulated_device", simulated).put("permission", permission).put("queued_ms", now).toString()
        if (queue.size >= maxQueue) { queue.removeFirst(); dropped++ }
        queue.addLast(body)
        return true
    }

    /** Tries to deliver the oldest event when due. Returns ms until the next attempt is useful, or -1 when idle. */
    fun pump(): Long {
        val c: StreamConfig; val body: String
        synchronized(this) {
            c = cfg ?: return -1
            if (state != State.RUNNING || queue.isEmpty()) return -1
            val wait = nextAttemptMs - clock()
            if (wait > 0) return wait
            body = queue.first()
        }
        val status = try { sender.post(c.url, c.bearer, body) } catch (e: IOException) { -1 } catch (e: Exception) { -1 }
        synchronized(this) {
            if (state != State.RUNNING || queue.isEmpty() || queue.first() != body) return -1
            lastHttp = status
            when {
                status in 200..299 -> {
                    queue.removeFirst(); delivered++; attempts = 0; nextAttemptMs = 0; lastError = null; lastDeliveryMs = clock()
                }
                status == 401 || status == 403 -> {
                    state = State.AUTH_FAILED; lastError = "destination refused the token (HTTP $status); updates stopped"; queue.clear()
                    return -1
                }
                status in 400..499 && status != 408 && status != 429 -> {
                    queue.removeFirst(); dropped++; lastError = "destination rejected an event (HTTP $status)"
                }
                else -> { // unreachable, 5xx, 408, 429: back off and try the same event again
                    failedAttempts++; attempts++
                    lastError = if (status < 0) "destination unreachable" else "destination answered HTTP $status"
                    val base = minOf(MAX_BACKOFF_MS, 1000L * 2.0.pow(attempts - 1).toLong())
                    nextAttemptMs = clock() + base + (base * jitter()).toLong()
                    return nextAttemptMs - clock()
                }
            }
            return if (queue.isEmpty()) -1 else 0
        }
    }

    @Synchronized fun status(): JSONObject {
        val c = cfg
        return JSONObject().put("state", state.name.lowercase())
            .put("destination", c?.let { host(it.url) } ?: JSONObject.NULL)
            .put("interval_seconds", c?.intervalS ?: JSONObject.NULL)
            .put("min_distance_m", c?.minDistanceM?.toDouble() ?: JSONObject.NULL)
            .put("delivered", delivered).put("failed_attempts", failedAttempts).put("dropped", dropped)
            .put("queued", queue.size).put("last_http_status", lastHttp)
            .put("last_error", lastError ?: JSONObject.NULL)
            .put("last_delivery_ms", if (lastDeliveryMs == 0L) JSONObject.NULL else lastDeliveryMs)
            .put("retry_in_ms", if (queue.isEmpty() || state != State.RUNNING) JSONObject.NULL else maxOf(0, nextAttemptMs - clock()))
    }

    private fun host(url: String) = try { URI(url).let { "${it.scheme}://${it.host}${if (it.port > 0) ":" + it.port else ""}" } } catch (e: Exception) { "?" }

    companion object {
        const val MAX_BACKOFF_MS = 60_000L
        fun distanceM(a: Fix, b: Fix): Double {
            val r = 6371000.0
            val p1 = Math.toRadians(a.latitude); val p2 = Math.toRadians(b.latitude)
            val dp = p2 - p1; val dl = Math.toRadians(b.longitude - a.longitude)
            val h = sin(dp / 2).pow(2) + cos(p1) * cos(p2) * sin(dl / 2).pow(2)
            return 2 * r * asin(sqrt(h))
        }
    }
}
