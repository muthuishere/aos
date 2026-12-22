package com.deemwar.locationmcp.core

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class McpHandlerTest {
    private val fix = Fix(12.9716, 77.5946, 6f, 1_000_000_000L - 2000, "gps", false)
    private fun h(d: FakeDevice = FakeDevice(cached = fix)) = McpHandler(LocationService(d), "t")
    private fun rpc(m: String, params: String = "{}", id: Int = 1) = """{"jsonrpc":"2.0","id":$id,"method":"$m","params":$params}"""

    @Test fun initialize_negotiates_the_version_and_advertises_tools() {
        val r = h().handle(rpc("initialize", """{"protocolVersion":"2025-03-26"}"""))!!.getJSONObject("result")
        assertEquals("2025-03-26", r.getString("protocolVersion"))
        assertNotNull(r.getJSONObject("capabilities").getJSONObject("tools"))
        val unknown = h().handle(rpc("initialize", """{"protocolVersion":"1999-01-01"}"""))!!.getJSONObject("result")
        assertEquals("2025-06-18", unknown.getString("protocolVersion"))
    }

    @Test fun notifications_get_no_reply() {
        assertNull(h().handle("""{"jsonrpc":"2.0","method":"notifications/initialized"}"""))
    }

    @Test fun tools_list_has_both_tools_with_schemas() {
        val t = h().handle(rpc("tools/list"))!!.getJSONObject("result").getJSONArray("tools")
        val names = (0 until t.length()).map { t.getJSONObject(it).getString("name") }
        assertEquals(listOf("get_location", "location_status"), names)
        assertTrue(t.getJSONObject(0).getJSONObject("inputSchema").has("properties"))
    }

    @Test fun get_location_returns_structured_content_and_matching_text() {
        val r = h().handle(rpc("tools/call", """{"name":"get_location","arguments":{}}"""))!!.getJSONObject("result")
        val s = r.getJSONObject("structuredContent")
        assertEquals("ok", s.getString("status"))
        assertEquals(12.9716, s.getDouble("latitude"), 1e-9)
        val text = JSONObject(r.getJSONArray("content").getJSONObject(0).getString("text"))
        assertEquals(s.getDouble("latitude"), text.getDouble("latitude"), 1e-9)
    }

    @Test fun arguments_are_clamped() {
        val d = FakeDevice(cached = fix, next = fix)
        h(d).handle(rpc("tools/call", """{"name":"get_location","arguments":{"max_age_seconds":-5,"timeout_seconds":9999}}"""))
        assertEquals(1, d.freshCalls) // max age clamped to 0: a fresh fix was asked for
    }

    @Test fun denied_permission_is_a_normal_result_not_a_protocol_error() {
        val r = h(FakeDevice(perm = Permission.DENIED)).handle(rpc("tools/call", """{"name":"get_location"}"""))!!
        assertEquals("permission_denied", r.getJSONObject("result").getJSONObject("structuredContent").getString("status"))
    }

    @Test fun unknown_tool_and_method_and_garbage() {
        assertEquals(-32602, h().handle(rpc("tools/call", """{"name":"delete_everything"}"""))!!.getJSONObject("error").getInt("code"))
        assertEquals(-32601, h().handle(rpc("resources/list"))!!.getJSONObject("error").getInt("code"))
        assertEquals(-32700, h().handle("not json")!!.getJSONObject("error").getInt("code"))
    }
}
