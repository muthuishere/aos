package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject

/** MCP over JSON-RPC 2.0, two tools. Returns null for notifications (no reply body). */
class McpHandler(
    private val loc: LocationService,
    private val version: String,
    private val stream: StreamControl? = null,
    private val upstream: Upstream? = null,
    private val logic: LogicBridge? = null,
    private val info: HostInfo? = null,
) {

    fun handle(body: String, scopes: Set<String> = setOf(PairStore.SCOPE)): JSONObject? {
        val req = try { JSONObject(body) } catch (e: Exception) {
            return error(JSONObject.NULL, -32700, "parse error")
        }
        val id = if (req.has("id")) req.get("id") else null
        val method = req.optString("method", "")
        if (id == null) return null // notification, e.g. notifications/initialized
        return when (method) {
            "initialize" -> {
                val asked = req.optJSONObject("params")?.optString("protocolVersion", "") ?: ""
                val v = if (asked in SUPPORTED) asked else SUPPORTED.first()
                ok(id, JSONObject()
                    .put("protocolVersion", v)
                    .put("capabilities", JSONObject().put("tools", JSONObject().put("listChanged", false)))
                    .put("serverInfo", JSONObject().put("name", "deemwar-location").put("version", version))
                    .put("instructions", "Phone location on demand. Call get_location for a fresh precise fix; read status, accuracy_m and age_s before trusting it."))
            }
            "ping" -> ok(id, JSONObject())
            "tools/list" -> ok(id, JSONObject().put("tools", allTools(scopes)))
            "tools/call" -> call(id, req.optJSONObject("params"), scopes)
            else -> error(id, -32601, "method not found: $method")
        }
    }

    private fun allTools(scopes: Set<String>): JSONArray {
        val out = JSONArray()
        val native = tools()
        for (i in 0 until native.length()) {
            val t = native.getJSONObject(i)
            if (scopeFor(t.getString("name")) in scopes) out.put(t)
        }
        val taken = HashSet<String>(nativeNames)
        if (PairStore.AOS in scopes) upstream?.tools()?.let { for (i in 0 until it.length()) { out.put(it.get(i)); it.optJSONObject(i)?.optString("name")?.let { n -> taken.add(n) } } }
        if (PairStore.LOGIC in scopes) {
            out.put(hostStatusTool())
            LogicTools.sanitize(logic?.tools(), taken).forEach { out.put(it) }
        }
        return out
    }

    private fun hostStatusTool() = JSONObject().put("name", "host_status")
        .put("description", "Versions of the app (APK), the UI bundle and the logic module that are running, and the update state. No coordinates.")
        .put("inputSchema", JSONObject().put("type", "object").put("properties", JSONObject()))

    private fun scopeFor(tool: String) = when (tool) {
        "host_status" -> PairStore.LOGIC
        "location_stream_configure", "location_stream_status", "location_stream_stop" -> PairStore.STREAM
        else -> PairStore.SCOPE
    }

    private val nativeNames = setOf("get_location", "location_status", "location_stream_configure", "location_stream_status", "location_stream_stop", "host_status")

    private fun call(id: Any, params: JSONObject?, scopes: Set<String>): JSONObject {
        val name = params?.optString("name", "") ?: ""
        val args = params?.optJSONObject("arguments") ?: JSONObject()
        if (name.startsWith("logic_")) { // a tool from the updatable logic module, only with the logic scope
            if (PairStore.LOGIC !in scopes) return error(id, -32602, "unknown tool: $name")
            val lg = logic ?: return error(id, -32002, "logic module is not available")
            if (name !in LogicTools.sanitize(lg.tools(), nativeNames).map { it.getString("name") }) return error(id, -32602, "unknown tool: $name")
            val r = lg.call(name, args) ?: return error(id, -32002, "logic module did not answer")
            val isErr = r.has("error")
            val text = if (isErr) r.optString("error") else r.optString("text")
            val res = JSONObject().put("content", JSONArray().put(JSONObject().put("type", "text").put("text", text))).put("isError", isErr)
            if (!isErr) r.optJSONObject("data")?.let { res.put("structuredContent", it) }
            return ok(id, res)
        }
        if (name !in nativeNames) { // an AOS tool: forwarded untouched, only with the aos scope
            if (PairStore.AOS !in scopes) return error(id, -32602, "unknown tool: $name") // do not reveal AOS tools to a pairing without the scope
            val up = upstream ?: return error(id, -32002, "AOS is not available on this phone")
            val r = up.call(params ?: JSONObject()) ?: return error(id, -32002, "AOS did not answer")
            return JSONObject(r.toString()).put("id", id)
        }
        if (scopeFor(name) !in scopes) return error(id, -32001, "this pairing does not include $name; pair again with it allowed")
        val result: JSONObject = when (name) {
            "location_stream_configure" -> {
                val s = stream ?: return error(id, -32002, "location updates are not available")
                val url = args.optString("url", "")
                UrlPolicy.check(url)?.let { return error(id, -32602, it) }
                val iv = args.optInt("interval_seconds", 30)
                if (iv !in StreamConfig.MIN_INTERVAL_S..StreamConfig.MAX_INTERVAL_S) return error(id, -32602, "interval_seconds must be ${StreamConfig.MIN_INTERVAL_S}..${StreamConfig.MAX_INTERVAL_S}")
                val dist = args.optDouble("min_distance_m", 0.0).toFloat()
                if (dist < 0f || dist > 100_000f) return error(id, -32602, "min_distance_m must be 0..100000")
                s.configure(StreamConfig(url, args.optString("bearer_token", "").ifBlank { null }, iv, dist))
            }
            "host_status" -> (info ?: return error(id, -32002, "host status is not available")).status()
            "location_stream_status" -> (stream ?: return error(id, -32002, "location updates are not available")).status()
            "location_stream_stop" -> (stream ?: return error(id, -32002, "location updates are not available")).stop()
            "get_location" -> {
                val maxAge = args.optLong("max_age_seconds", 30).coerceIn(0, 600) * 1000
                val timeout = args.optLong("timeout_seconds", 15).coerceIn(1, 60) * 1000
                loc.get(maxAge, timeout)
            }
            "location_status" -> loc.status()
            else -> return error(id, -32602, "unknown tool: $name")
        }
        return ok(id, JSONObject()
            .put("content", JSONArray().put(JSONObject().put("type", "text").put("text", result.toString())))
            .put("structuredContent", result)
            .put("isError", false))
    }

    private fun tools() = JSONArray()
        .put(JSONObject().put("name", "get_location")
            .put("description", "Get the phone's current precise GPS position (latitude, longitude, accuracy in metres, timestamp, permission status). " +
                "Asks the phone for one fix now; the phone does not track continuously. status is ok, approximate, stale, permission_denied, location_disabled or no_fix.")
            .put("inputSchema", JSONObject().put("type", "object").put("properties", JSONObject()
                .put("max_age_seconds", JSONObject().put("type", "integer").put("description", "Accept a cached fix this fresh. Default 30, 0 forces a new fix.").put("minimum", 0).put("maximum", 600))
                .put("timeout_seconds", JSONObject().put("type", "integer").put("description", "How long to wait for a new fix. Default 15.").put("minimum", 1).put("maximum", 60)))))
        .put(JSONObject().put("name", "location_stream_configure")
            .put("description", "Set where the phone should deliver location events (webhook) and how often. This does NOT start anything: delivery starts only when the person taps Start on the phone and confirms. url must be https, or http on a private/VPN address. bearer_token is sent as Authorization: Bearer.")
            .put("inputSchema", JSONObject().put("type", "object").put("required", JSONArray().put("url")).put("properties", JSONObject()
                .put("url", JSONObject().put("type", "string"))
                .put("bearer_token", JSONObject().put("type", "string"))
                .put("interval_seconds", JSONObject().put("type", "integer").put("minimum", 5).put("maximum", 3600).put("description", "Minimum seconds between events. Default 30."))
                .put("min_distance_m", JSONObject().put("type", "number").put("minimum", 0).put("description", "Minimum metres moved between events. Default 0 (time only).")))))
        .put(JSONObject().put("name", "location_stream_status")
            .put("description", "State of location delivery: off, running or auth_failed, destination host, interval, counts delivered, failed and dropped, queue length, last error. Never returns the token or coordinates.")
            .put("inputSchema", JSONObject().put("type", "object").put("properties", JSONObject())))
        .put(JSONObject().put("name", "location_stream_stop")
            .put("description", "Stop location delivery now and clear anything queued.")
            .put("inputSchema", JSONObject().put("type", "object").put("properties", JSONObject())))
        .put(JSONObject().put("name", "location_status")
            .put("description", "Permission and location-services state, network state and age of the last cached fix. Does not return coordinates and does not wake the GPS.")
            .put("inputSchema", JSONObject().put("type", "object").put("properties", JSONObject())))

    private fun ok(id: Any, r: JSONObject) = JSONObject().put("jsonrpc", "2.0").put("id", id).put("result", r)
    private fun error(id: Any?, code: Int, msg: String) = JSONObject().put("jsonrpc", "2.0")
        .put("id", id ?: JSONObject.NULL).put("error", JSONObject().put("code", code).put("message", msg))

    companion object {
        val SUPPORTED = listOf("2025-06-18", "2025-03-26", "2024-11-05")
    }
}
