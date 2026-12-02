package com.deemwar.locationmcp.core

import org.json.JSONObject
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.Socket
import java.net.URL

/** Real sockets on loopback: the same bytes a terminal agent would send. */
class HttpServerTest {
    private val pairs = PairStore(MemoryKV())
    private val fix = Fix(12.9716, 77.5946, 6f, System.currentTimeMillis() - 1000, "gps", false)
    private val dev = object : Device {
        override fun permission() = Permission.PRECISE
        override fun locationEnabled() = true
        override fun networkOnline() = true
        override fun lastKnown() = fix
        override fun fresh(timeoutMs: Long) = fix
        override fun now() = System.currentTimeMillis()
    }
    private lateinit var server: HttpServer
    private lateinit var base: String

    @Before fun up() {
        server = HttpServer(Router(McpHandler(LocationService(dev), "t"), pairs, loopbackOnly = true), InetAddress.getByName("127.0.0.1"), 0)
        server.start(); base = "http://127.0.0.1:${server.boundPort}"
    }
    @After fun down() = server.stop()

    private fun post(path: String, body: String, headers: Map<String, String> = emptyMap()): Pair<Int, String> {
        val c = URL(base + path).openConnection() as HttpURLConnection
        c.requestMethod = "POST"; c.doOutput = true
        headers.forEach { (k, v) -> c.setRequestProperty(k, v) }
        c.outputStream.use { it.write(body.toByteArray()) }
        val code = c.responseCode
        val text = (if (code < 400) c.inputStream else c.errorStream)?.readBytes()?.toString(Charsets.UTF_8) ?: ""
        return code to text
    }
    private fun call(token: String?, extra: Map<String, String> = emptyMap()) = post("/mcp",
        """{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_location","arguments":{}}}""",
        (if (token != null) mapOf("Authorization" to "Bearer $token") else emptyMap()) + extra)

    @Test fun health_leaks_nothing() {
        val c = URL("$base/health").openConnection() as HttpURLConnection
        assertEquals(200, c.responseCode)
        assertTrue(!c.inputStream.readBytes().toString(Charsets.UTF_8).contains("latitude"))
    }

    @Test fun mcp_without_a_token_is_401() = assertEquals(401, call(null).first)
    @Test fun mcp_with_a_wrong_token_is_401() = assertEquals(401, call("dloc_wrong").first)

    @Test fun pair_then_call_end_to_end() {
        val (pc, pb) = post("/pair", """{"code":"${pairs.newCode()}","client_name":"test"}""")
        assertEquals(200, pc)
        val token = JSONObject(pb).getString("token")
        val (code, body) = call(token)
        assertEquals(200, code)
        val s = JSONObject(body).getJSONObject("result").getJSONObject("structuredContent")
        assertEquals("ok", s.getString("status")); assertEquals(6.0, s.getDouble("accuracy_m"), 0.01)
    }

    @Test fun pair_with_a_bad_code_is_403_and_a_code_cannot_be_reused() {
        assertEquals(403, post("/pair", """{"code":"NOPE2345","client_name":"x"}""").first)
        val code = pairs.newCode()
        assertEquals(200, post("/pair", """{"code":"$code","client_name":"x"}""").first)
        assertEquals(403, post("/pair", """{"code":"$code","client_name":"x"}""").first)
    }

    /** HttpURLConnection silently drops Origin and Host, so send these by hand. */
    private fun raw(token: String, extra: String): Int {
        val body = """{"jsonrpc":"2.0","id":1,"method":"ping"}"""
        Socket("127.0.0.1", server.boundPort).use { s ->
            s.getOutputStream().write(("POST /mcp HTTP/1.1\r\n" + extra + "Authorization: Bearer $token\r\nContent-Length: ${body.length}\r\n\r\n" + body).toByteArray())
            return s.getInputStream().bufferedReader().readLine().split(" ")[1].toInt()
        }
    }

    @Test fun a_browser_origin_from_another_site_is_refused_even_with_a_good_token() {
        val token = pairs.redeem(pairs.newCode(), "t")
        assertEquals(403, raw(token, "Host: 127.0.0.1\r\nOrigin: https://evil.example\r\n"))
        assertEquals(200, raw(token, "Host: 127.0.0.1\r\nOrigin: http://localhost:3000\r\n"))
        assertEquals(200, raw(token, "Host: 127.0.0.1\r\n"))
    }

    @Test fun a_foreign_host_header_is_refused_on_loopback_dns_rebinding() {
        val token = pairs.redeem(pairs.newCode(), "t")
        assertEquals(403, raw(token, "Host: attacker.example:7421\r\n"))
        assertEquals(403, raw(token, ""))
        assertEquals(200, raw(token, "Host: localhost:7421\r\n"))
    }

    @Test fun get_on_mcp_is_405_and_unknown_path_404() {
        val g = URL("$base/mcp").openConnection() as HttpURLConnection
        assertEquals(405, g.responseCode)
        assertEquals(404, (URL("$base/nope").openConnection() as HttpURLConnection).responseCode)
    }

    @Test fun oversized_body_is_413() {
        Socket("127.0.0.1", server.boundPort).use { s ->
            s.getOutputStream().write("POST /mcp HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 99999999\r\n\r\n".toByteArray())
            val line = s.getInputStream().bufferedReader().readLine()
            assertTrue(line, line.contains("413"))
        }
    }

    @Test fun notifications_get_202() {
        val token = pairs.redeem(pairs.newCode(), "t")
        assertEquals(202, post("/mcp", """{"jsonrpc":"2.0","method":"notifications/initialized"}""", mapOf("Authorization" to "Bearer $token")).first)
    }
}
