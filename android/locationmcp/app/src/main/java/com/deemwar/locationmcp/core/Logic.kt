package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject

/** The updatable logic module (WebAssembly, run by the stable host). Null results mean "not available right now". */
interface LogicBridge {
    fun tools(): JSONArray?
    /** Returns the module's result object ({text, data} or {error}) or null. */
    fun call(name: String, args: JSONObject): JSONObject?
}

/** Versions and updater state, for the host_status tool and the UI. */
interface HostInfo { fun status(): JSONObject }

object LogicTools {
    private val NAME = Regex("^logic_[a-z0-9_]{1,50}$")

    /** A module may only add tools named logic_*, never shadow a native or AOS tool, and only plain schema fields pass through. */
    fun sanitize(raw: JSONArray?, taken: Set<String>): List<JSONObject> {
        if (raw == null) return emptyList()
        val out = ArrayList<JSONObject>(); val seen = HashSet<String>()
        for (i in 0 until minOf(raw.length(), 20)) {
            val t = raw.optJSONObject(i) ?: continue
            val name = t.optString("name")
            if (!NAME.matches(name) || name in taken || !seen.add(name)) continue
            val schema = t.optJSONObject("inputSchema")?.takeIf { it.optString("type") == "object" } ?: JSONObject().put("type", "object")
            out.add(JSONObject().put("name", name).put("description", t.optString("description").take(600)).put("inputSchema", schema))
        }
        return out
    }
}
