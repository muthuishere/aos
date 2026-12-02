package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject

/** MCP over JSON-RPC 2.0, two tools. Returns null for notifications (no reply body). */
class McpHandler(private val loc: LocationService, private val version: String) {

    fun handle(body: String): JSONObject? {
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
            "tools/list" -> ok(id, JSONObject().put("tools", tools()))
            "tools/call" -> call(id, req.optJSONObject("params"))
            else -> error(id, -32601, "method not found: $method")
        }
    }

    private fun call(id: Any, params: JSONObject?): JSONObject {
        val name = params?.optString("name", "") ?: ""
        val args = params?.optJSONObject("arguments") ?: JSONObject()
        val result: JSONObject = when (name) {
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
