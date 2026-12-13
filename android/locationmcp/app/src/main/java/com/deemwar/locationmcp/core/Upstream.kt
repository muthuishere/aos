package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL

/** The AOS MCP server running on the phone (its own binary): every existing AOS tool, unchanged. */
interface Upstream {
    /** Null when AOS is not available on this phone. */
    fun tools(): JSONArray?
    /** Returns the JSON-RPC response object from AOS, or null when unavailable. */
    fun call(params: JSONObject): JSONObject?
}

class HttpUpstream(private val port: Int, private val token: String, private val ensure: () -> Boolean = { true }) : Upstream {
    override fun tools(): JSONArray? {
        if (!ensure()) return null
        return rpc("tools/list", JSONObject())?.optJSONObject("result")?.optJSONArray("tools")
    }

    override fun call(params: JSONObject): JSONObject? {
        if (!ensure()) return null
        return rpc("tools/call", params)
    }

    private fun rpc(method: String, params: JSONObject): JSONObject? = try {
        val c = URL("http://127.0.0.1:$port/mcp").openConnection() as HttpURLConnection
        c.requestMethod = "POST"; c.doOutput = true; c.connectTimeout = 3000; c.readTimeout = 60_000
        c.setRequestProperty("Content-Type", "application/json")
        c.setRequestProperty("Accept", "application/json, text/event-stream")
        c.setRequestProperty("Authorization", "Bearer $token")
        c.outputStream.use { it.write(JSONObject().put("jsonrpc", "2.0").put("id", 1).put("method", method).put("params", params).toString().toByteArray()) }
        if (c.responseCode != 200) null else JSONObject(c.inputStream.readBytes().toString(Charsets.UTF_8))
    } catch (e: Exception) { null }
}
