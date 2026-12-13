package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class IntegrationScopesTest {
    private val fix = Fix(12.9716, 77.5946, 6f, 1_000_000_000L - 1000, "gps", false)
    private class FakeStream : StreamControl {
        var cfg: StreamConfig? = null; var stopped = 0
        override fun configure(cfg: StreamConfig): JSONObject { this.cfg = cfg; return JSONObject().put("state", "configured").put("delivery", "off") }
        override fun status() = JSONObject().put("state", "off")
        override fun stop(): JSONObject { stopped++; return status() }
    }
    private class FakeAos : Upstream {
        val calls = ArrayList<JSONObject>()
        override fun tools() = JSONArray().put(JSONObject().put("name", "system_info")).put(JSONObject().put("name", "file_list"))
        override fun call(params: JSONObject): JSONObject? { calls.add(params)
            return JSONObject().put("jsonrpc", "2.0").put("id", 1).put("result", JSONObject().put("content", JSONArray().put(JSONObject().put("type", "text").put("text", "aarch64")))) }
    }
    private val loc = LocationService(FakeDevice(cached = fix))
    private fun rpc(m: String, p: String = "{}", id: Int = 7) = """{"jsonrpc":"2.0","id":$id,"method":"$m","params":$p}"""
    private fun names(r: JSONObject?) = r!!.getJSONObject("result").getJSONArray("tools").let { a -> (0 until a.length()).map { a.getJSONObject(it).getString("name") } }

    @Test fun a_location_only_pairing_sees_exactly_the_original_two_tools() {
        val h = McpHandler(loc, "t", FakeStream(), FakeAos())
        assertEquals(listOf("get_location", "location_status"), names(h.handle(rpc("tools/list"), setOf(PairStore.SCOPE))))
    }

    @Test fun stream_scope_adds_the_three_stream_tools_and_aos_scope_adds_every_aos_tool_unchanged() {
        val h = McpHandler(loc, "t", FakeStream(), FakeAos())
        val n = names(h.handle(rpc("tools/list"), setOf(PairStore.SCOPE, PairStore.STREAM, PairStore.AOS)))
        assertTrue(n.containsAll(listOf("get_location", "location_status", "location_stream_configure", "location_stream_status", "location_stream_stop", "system_info", "file_list")))
    }

    @Test fun aos_tools_are_forwarded_untouched_and_the_reply_keeps_the_callers_id() {
        val aos = FakeAos(); val h = McpHandler(loc, "t", FakeStream(), aos)
        val r = h.handle(rpc("tools/call", """{"name":"system_info","arguments":{"x":1}}""", id = 42), setOf(PairStore.SCOPE, PairStore.AOS))!!
        assertEquals(42, r.getInt("id")); assertEquals("aarch64", r.getJSONObject("result").getJSONArray("content").getJSONObject(0).getString("text"))
        assertEquals("system_info", aos.calls.single().getString("name")); assertEquals(1, aos.calls.single().getJSONObject("arguments").getInt("x"))
    }

    @Test fun without_the_aos_scope_aos_tools_are_unknown_and_never_reach_aos() {
        val aos = FakeAos(); val h = McpHandler(loc, "t", FakeStream(), aos)
        val r = h.handle(rpc("tools/call", """{"name":"system_info"}"""), setOf(PairStore.SCOPE, PairStore.STREAM))!!
        assertEquals(-32602, r.getJSONObject("error").getInt("code")); assertEquals(0, aos.calls.size)
    }

    @Test fun missing_aos_binary_is_a_clear_error_not_a_crash() {
        val r = McpHandler(loc, "t", FakeStream(), null).handle(rpc("tools/call", """{"name":"system_info"}"""), setOf(PairStore.SCOPE, PairStore.AOS))!!
        assertEquals(-32002, r.getJSONObject("error").getInt("code"))
    }

    @Test fun stream_tools_need_the_stream_scope() {
        val s = FakeStream(); val h = McpHandler(loc, "t", s, null)
        val r = h.handle(rpc("tools/call", """{"name":"location_stream_configure","arguments":{"url":"https://h.example/x"}}"""), setOf(PairStore.SCOPE))!!
        assertEquals(-32001, r.getJSONObject("error").getInt("code")); assertNull(s.cfg)
    }

    @Test fun configure_validates_and_never_starts() {
        val s = FakeStream(); val h = McpHandler(loc, "t", s, null); val sc = setOf(PairStore.SCOPE, PairStore.STREAM)
        fun call(args: String) = h.handle(rpc("tools/call", """{"name":"location_stream_configure","arguments":$args}"""), sc)!!
        assertEquals(-32602, call("""{"url":"http://example.com/x"}""").getJSONObject("error").getInt("code"))
        assertEquals(-32602, call("""{"url":"https://h.example/x","interval_seconds":1}""").getJSONObject("error").getInt("code"))
        assertEquals(-32602, call("""{"url":"https://h.example/x","min_distance_m":-5}""").getJSONObject("error").getInt("code"))
        assertNull(s.cfg)
        val ok = call("""{"url":"https://h.example/x","bearer_token":"abc","interval_seconds":15,"min_distance_m":50}""")
        assertEquals("off", ok.getJSONObject("result").getJSONObject("structuredContent").getString("delivery"))
        assertEquals(StreamConfig("https://h.example/x", "abc", 15, 50f), s.cfg)
        assertFalse("no tool can start delivery", h.handle(rpc("tools/list"), sc)!!.toString().contains("location_stream_start"))
    }

    @Test fun pairing_scopes_location_is_always_included_and_extras_are_opt_in_only() {
        val p = PairStore(MemoryKV())
        val t1 = p.redeem(p.newCode(), "a"); assertEquals(setOf("location.read"), p.lookup(t1)!!.scopes)
        val t2 = p.redeem(p.newCode(setOf("aos", "location.stream", "root")), "b")
        assertEquals(setOf("location.read", "location.stream", "aos"), p.lookup(t2)!!.scopes)
    }

    @Test fun http_upstream_talks_to_a_real_aos_style_server_with_its_token() {
        val ss = java.net.ServerSocket(0, 5, java.net.InetAddress.getByName("127.0.0.1"))
        var sawAuth = ""
        val t = Thread {
            repeat(2) {
                ss.accept().use { s ->
                    val inp = s.getInputStream()
                    val head = StringBuilder(); while (!head.endsWith("\r\n\r\n")) head.append(inp.read().toChar())
                    sawAuth = Regex("(?i)authorization: (.*)\r\n").find(head)!!.groupValues[1]
                    val len = Regex("(?i)content-length: (\\d+)").find(head)!!.groupValues[1].toInt()
                    val req = JSONObject(String(inp.readNBytes(len)))
                    val res = if (req.getString("method") == "tools/list") JSONObject().put("tools", JSONArray().put(JSONObject().put("name", "system_info")))
                        else JSONObject().put("content", JSONArray().put(JSONObject().put("type", "text").put("text", "ok")))
                    val b = JSONObject().put("jsonrpc", "2.0").put("id", 1).put("result", res).toString().toByteArray()
                    s.getOutputStream().write(("HTTP/1.1 200 OK\r\nContent-Length: ${b.size}\r\nContent-Type: application/json\r\n\r\n").toByteArray() + b)
                }
            }
        }.also { it.isDaemon = true; it.start() }
        val up = HttpUpstream(ss.localPort, "secret-token-secret-token")
        assertEquals("system_info", up.tools()!!.getJSONObject(0).getString("name"))
        assertEquals("Bearer secret-token-secret-token", sawAuth)
        assertEquals("ok", up.call(JSONObject().put("name", "system_info"))!!.getJSONObject("result").getJSONArray("content").getJSONObject(0).getString("text"))
        t.join(2000); ss.close()
        assertNull("unreachable AOS is null, not an exception", HttpUpstream(1, "x").tools())
        assertNull(HttpUpstream(ss.localPort, "x", { false }).tools())
    }
}
