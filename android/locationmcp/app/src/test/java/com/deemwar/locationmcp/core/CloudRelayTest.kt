package com.deemwar.locationmcp.core

import org.json.JSONObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.InetAddress
import java.net.ServerSocket
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

class CloudRelayTest {

    @Test fun parses_qr_uri_and_bare_codes_and_rejects_unsafe_urls() {
        val u = RelayPairUri.parse("deemwar-mcp://pair?api=https://mcpconsoleapi.deemwar.com&code=ABCD1234&name=aos")!!
        assertEquals("https://mcpconsoleapi.deemwar.com", u.api)
        assertEquals("ABCD1234", u.code)
        assertEquals("aos", u.name)

        val bare = RelayPairUri.parse("WXYZ9876")!!
        assertEquals(RelayPairUri.DEFAULT_API, bare.api)
        assertEquals("WXYZ9876", bare.code)

        assertNull(RelayPairUri.parse("http://evil.example/pair?code=1234"))
        assertNull(RelayPairUri.parse("deemwar-mcp://pair?api=http://public.example&code=1234"))
        assertNull(RelayPairUri.parse("deemwar-mcp://pair?api=https://mcpconsoleapi.deemwar.com"))
    }

    @Test fun end_to_end_exchange_session_poll_and_push_against_loopback_relay() {
        val ss = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
        val base = "http://127.0.0.1:${ss.localPort}"
        val gotHello = AtomicReference<JSONObject>()
        val gotPush = AtomicReference<JSONObject>()
        val pushed = CountDownLatch(1)
        val stop = AtomicBoolean(false)
        val sentCall = AtomicBoolean(false)

        val srv = Thread {
            while (!stop.get()) {
                val sock = try { ss.accept() } catch (_: Exception) { break }
                Thread {
                    sock.use { s ->
                        val inp = s.getInputStream()
                        val head = StringBuilder()
                        while (!head.endsWith("\r\n\r\n")) {
                            val b = inp.read()
                            if (b < 0) return@use
                            head.append(b.toChar())
                        }
                        val first = head.lineSequence().firstOrNull() ?: return@use
                        val path = first.split(' ').getOrElse(1) { "" }
                        val len = Regex("(?i)content-length:\\s*(\\d+)").find(head)?.groupValues?.get(1)?.toInt() ?: 0
                        val reqBody = if (len > 0) String(inp.readNBytes(len), Charsets.UTF_8) else ""

                        val (code, respBody) = when {
                            path.startsWith("/v1/relayed-mcp/pair/exchange") -> {
                                val req = JSONObject(reqBody)
                                assertEquals("PAIR99", req.getString("code"))
                                200 to JSONObject()
                                    .put("token", "dmrm_test1")
                                    .put("refresh_token", "dmrr_long1")
                                    .put("expires_at", "2026-12-11T16:00:00Z")
                                    .put("tenant", "muthu")
                                    .put("name", "aos")
                                    .put("url", "https://muthu-aos.deemwar.com/mcp")
                                    .put("relay", "$base/v1/relayed-mcp/device")
                                    .put("refresh", "$base/v1/relayed-mcp/device/token/refresh")
                                    .toString()
                            }
                            path.startsWith("/v1/relayed-mcp/device/session") -> {
                                gotHello.set(JSONObject(reqBody))
                                200 to JSONObject().put("session_id", "sess-1").put("heartbeat_seconds", 15).toString()
                            }
                            path.startsWith("/v1/relayed-mcp/device/events") -> {
                                if (sentCall.compareAndSet(false, true)) {
                                    val callEv = JSONObject()
                                        .put("seq", 1)
                                        .put("type", "call")
                                        .put("id", "c-42")
                                        .put("method", "mcp")
                                        .put("params", JSONObject()
                                            .put("who", "muthu@deemwar.com")
                                            .put("client", "chatgpt")
                                            .put("voice", false)
                                            .put("body", JSONObject().put("jsonrpc", "2.0").put("id", 9).put("method", "ping")))
                                    200 to (callEv.toString() + "\n")
                                } else {
                                    Thread.sleep(200)
                                    200 to "{\"type\":\"ping\"}\n"
                                }
                            }
                            path.startsWith("/v1/relayed-mcp/device/push") -> {
                                gotPush.set(JSONObject(reqBody.trim()))
                                pushed.countDown()
                                204 to ""
                            }
                            else -> 404 to ""
                        }
                        val bytes = respBody.toByteArray(Charsets.UTF_8)
                        val hdr = "HTTP/1.1 $code OK\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n"
                        s.getOutputStream().write(hdr.toByteArray(Charsets.UTF_8) + bytes)
                    }
                }.apply { isDaemon = true; start() }
            }
        }.apply { isDaemon = true; start() }

        try {
            val store = RelayStore(MemoryKV())
            val client = RelayClient(
                store = store,
                deviceName = "redmi-15",
                appVersion = "0.4.0",
                capabilitiesProvider = { JSONObject().put("active_count", 5) },
                scopesProvider = { listOf(PairStore.SCOPE, PairStore.AOS) },
                mcpInvoker = { body, _, _, _, _ ->
                    val req = JSONObject(body)
                    JSONObject().put("jsonrpc", "2.0").put("id", req.get("id")).put("result", JSONObject().put("pong", true))
                },
            )
            val pair = RelayPairUri.parse("deemwar-mcp://pair?api=$base&code=PAIR99&name=aos")!!
            val cfg = client.exchange(pair)
            assertEquals("https://muthu-aos.deemwar.com/mcp", cfg.url)
            assertEquals("dmrr_long1", cfg.refreshToken)
            assertNotNull(store.get())

            client.start()
            assertTrue("relay should push MCP result", pushed.await(5, TimeUnit.SECONDS))
            client.stop()

            assertEquals("hello", gotHello.get().getString("type"))
            assertEquals(5, gotHello.get().getJSONObject("capabilities_summary").getInt("active_count"))
            assertEquals("c-42", gotPush.get().getString("id"))
            assertTrue(gotPush.get().getJSONObject("result").getJSONObject("result").getBoolean("pong"))
            assertEquals(1, client.callsHandled)
            assertEquals("muthu@deemwar.com", client.lastCaller)
        } finally {
            stop.set(true)
            ss.close()
            srv.join(1000)
        }
    }
}
