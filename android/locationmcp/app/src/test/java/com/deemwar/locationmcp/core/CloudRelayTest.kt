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
                                    .put("url", "https://muthu--aos.deemwar.com/mcp")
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
            assertEquals("https://muthu--aos.deemwar.com/mcp", cfg.url)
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

    @Test fun expired_deadline_returns_notRun_without_invoking_and_cancel_interrupts_inflight() {
        val ss = ServerSocket(0, 16, InetAddress.getByName("127.0.0.1"))
        val base = "http://127.0.0.1:${ss.localPort}"
        val pushedMsgs = ArrayList<JSONObject>()
        val expiredPushed = CountDownLatch(1)
        val slowStarted = CountDownLatch(1)
        val slowCancelled = CountDownLatch(1)
        val stop = AtomicBoolean(false)
        val pollCount = java.util.concurrent.atomic.AtomicInteger(0)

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
                        val path = (head.lineSequence().firstOrNull() ?: return@use).split(' ').getOrElse(1) { "" }
                        val len = Regex("(?i)content-length:\\s*(\\d+)").find(head)?.groupValues?.get(1)?.toInt() ?: 0
                        val reqBody = if (len > 0) String(inp.readNBytes(len), Charsets.UTF_8) else ""

                        val (code, respBody) = when {
                            path.startsWith("/v1/relayed-mcp/device/session") ->
                                200 to JSONObject().put("session_id", "sess-2").put("heartbeat_seconds", 15).toString()
                            path.startsWith("/v1/relayed-mcp/device/events") -> {
                                when (pollCount.incrementAndGet()) {
                                    1 -> {
                                        val expiredEv = JSONObject()
                                            .put("seq", 1).put("type", "call").put("id", "c-expired").put("method", "mcp")
                                            .put("params", JSONObject()
                                                .put("deadline", "2020-01-01T00:00:00.123Z")
                                                .put("body", JSONObject().put("jsonrpc", "2.0").put("id", 77).put("method", "tools/call")))
                                        val slowEv = JSONObject()
                                            .put("seq", 2).put("type", "call").put("id", "c-slow").put("method", "mcp")
                                            .put("params", JSONObject()
                                                .put("deadline", "2099-01-01T00:00:00.000Z")
                                                .put("body", JSONObject().put("jsonrpc", "2.0").put("id", 88).put("method", "tools/call")))
                                        200 to (expiredEv.toString() + "\n" + slowEv.toString() + "\n")
                                    }
                                    2 -> {
                                        slowStarted.await(3, TimeUnit.SECONDS)
                                        val cancelSlow = JSONObject().put("seq", 3).put("type", "cancel").put("id", "c-slow")
                                        val cancelUnknown = JSONObject().put("seq", 4).put("type", "cancel").put("id", "c-unknown")
                                        200 to (cancelSlow.toString() + "\n" + cancelUnknown.toString() + "\n")
                                    }
                                    else -> {
                                        Thread.sleep(200)
                                        200 to "{\"type\":\"ping\"}\n"
                                    }
                                }
                            }
                            path.startsWith("/v1/relayed-mcp/device/push") -> {
                                synchronized(pushedMsgs) { pushedMsgs.add(JSONObject(reqBody.trim())) }
                                expiredPushed.countDown()
                                204 to ""
                            }
                            else -> 404 to ""
                        }
                        val bytes = respBody.toByteArray(Charsets.UTF_8)
                        s.getOutputStream().write(("HTTP/1.1 $code OK\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n").toByteArray() + bytes)
                    }
                }.apply { isDaemon = true; start() }
            }
        }.apply { isDaemon = true; start() }

        try {
            val store = RelayStore(MemoryKV())
            store.save(RelayConfig(base, "dmrm_t", "dmrr_r", "2099-01-01T00:00:00Z", "muthu", "aos", "https://muthu--aos.deemwar.com/mcp", "$base/v1/relayed-mcp/device", "$base/v1/relayed-mcp/device/token/refresh"))
            val invokedIds = ArrayList<Int>()
            val client = RelayClient(
                store = store,
                deviceName = "redmi-15",
                appVersion = "0.4.1",
                capabilitiesProvider = { JSONObject() },
                scopesProvider = { listOf(PairStore.SCOPE) },
                mcpInvoker = { body, _, _, _, _ ->
                    val id = JSONObject(body).getInt("id")
                    synchronized(invokedIds) { invokedIds.add(id) }
                    if (id == 88) {
                        slowStarted.countDown()
                        try { Thread.sleep(10_000) } catch (e: InterruptedException) {
                            slowCancelled.countDown()
                            throw e
                        }
                    }
                    JSONObject().put("jsonrpc", "2.0").put("id", id).put("result", JSONObject())
                },
            )
            client.start()
            assertTrue("expired call should push notRun error", expiredPushed.await(5, TimeUnit.SECONDS))
            assertTrue("slow call should be interrupted by cancel event", slowCancelled.await(5, TimeUnit.SECONDS))
            client.stop()

            synchronized(invokedIds) {
                assertTrue("expired call 77 must NEVER be invoked", 77 !in invokedIds)
                assertTrue("slow call 88 should have started", 88 in invokedIds)
            }
            val errPush = synchronized(pushedMsgs) { pushedMsgs.first { it.getString("id") == "c-expired" } }
            val errObj = errPush.getJSONObject("result").getJSONObject("error")
            assertTrue(errObj.getJSONObject("data").getBoolean("notRun"))
        } finally {
            stop.set(true)
            ss.close()
            srv.join(1000)
        }
    }

    @Test fun p0_2_to_5_repair_fencing_refresh_409_inflight_token_expiry_and_backoff() {
        val ss = ServerSocket(0, 32, InetAddress.getByName("127.0.0.1"))
        val base = "http://127.0.0.1:${ss.localPort}"
        val stop = AtomicBoolean(false)
        val sessionOpens = java.util.concurrent.atomic.AtomicInteger(0)
        val refreshCalls = java.util.concurrent.atomic.AtomicInteger(0)
        val pushSawFreshToken = CountDownLatch(1)
        val backoffSeen = CountDownLatch(1)
        val callDelivered = AtomicBoolean(false)
        val pollStage = java.util.concurrent.atomic.AtomicInteger(0)
        val sleeps = ArrayList<Long>()

        val srv = Thread {
            while (!stop.get()) {
                val sock = try { ss.accept() } catch (_: Exception) { break }
                Thread {
                    sock.use { s ->
                        val inp = s.getInputStream()
                        val head = StringBuilder()
                        while (!head.endsWith("\r\n\r\n")) {
                            val b = inp.read(); if (b < 0) return@use; head.append(b.toChar())
                        }
                        val path = (head.lineSequence().firstOrNull() ?: return@use).split(' ').getOrElse(1) { "" }
                        val auth = Regex("(?i)authorization:\\s*Bearer\\s+([^\r\n]+)").find(head)?.groupValues?.get(1)?.trim() ?: ""
                        val len = Regex("(?i)content-length:\\s*(\\d+)").find(head)?.groupValues?.get(1)?.toInt() ?: 0
                        val reqBody = if (len > 0) String(inp.readNBytes(len), Charsets.UTF_8) else ""

                        val (code, respBody) = when {
                            path.startsWith("/v1/relayed-mcp/pair/exchange") -> {
                                200 to JSONObject()
                                    .put("token", "dmrm_repaired").put("refresh_token", "dmrr_repaired")
                                    .put("expires_at", "2099-01-01T00:00:00Z").put("tenant", "muthu").put("name", "aos")
                                    .put("url", "https://muthu--aos.deemwar.com/mcp")
                                    .put("relay", "$base/v1/relayed-mcp/device")
                                    .put("refresh", "$base/v1/relayed-mcp/device/token/refresh").toString()
                            }
                            path.startsWith("/v1/relayed-mcp/device/session") -> {
                                sessionOpens.incrementAndGet()
                                200 to JSONObject().put("session_id", "sess-keep").put("heartbeat_seconds", 15).toString()
                            }
                            path.startsWith("/v1/relayed-mcp/device/token/refresh") -> {
                                when (refreshCalls.incrementAndGet()) {
                                    1 -> 409 to """{"error":"conflict"}""" // P0 #3: 409 must NOT wipe tokens!
                                    2 -> 401 to """{"error":"transient_upstream"}""" // P0 #3: non-revocation 401 must NOT wipe tokens!
                                    else -> 200 to JSONObject()
                                        .put("token", "dmrm_v2").put("refresh_token", "dmrr_v2")
                                        .put("expires_at", "2099-01-01T00:00:00Z").toString()
                                }
                            }
                            path.startsWith("/v1/relayed-mcp/device/events") -> {
                                val st = pollStage.incrementAndGet()
                                if (st == 1 && callDelivered.compareAndSet(false, true)) {
                                    val ev = JSONObject().put("seq", 1).put("type", "call").put("id", "c-exp").put("method", "mcp")
                                        .put("params", JSONObject().put("body", JSONObject().put("jsonrpc", "2.0").put("id", 5).put("method", "ping")))
                                    200 to (ev.toString() + "\n")
                                } else if (auth == "dmrm_v1") {
                                    401 to """{"error":"token_expired"}""" // P0 #4: 401 on poll triggers in-place refresh without reopening session!
                                } else if (st <= 6) {
                                    503 to "service unavailable" // P0 #5: triggers exponential backoff + jitter!
                                } else {
                                    Thread.sleep(150)
                                    200 to "{\"type\":\"ping\"}\n"
                                }
                            }
                            path.startsWith("/v1/relayed-mcp/device/push") -> {
                                if (auth == "dmrm_v1") {
                                    401 to """{"error":"token_expired"}""" // P0 #4: forces push retry with refreshed dmrm_v2!
                                } else {
                                    if (auth == "dmrm_v2") pushSawFreshToken.countDown()
                                    204 to ""
                                }
                            }
                            else -> 404 to ""
                        }
                        val bytes = respBody.toByteArray(Charsets.UTF_8)
                        s.getOutputStream().write(("HTTP/1.1 $code OK\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n").toByteArray() + bytes)
                    }
                }.apply { isDaemon = true; start() }
            }
        }.apply { isDaemon = true; start() }

        try {
            val store = RelayStore(MemoryKV())
            store.save(RelayConfig(base, "dmrm_v1", "dmrr_v1", "2099-01-01T00:00:00Z", "muthu", "aos", "https://muthu--aos.deemwar.com/mcp", "$base/v1/relayed-mcp/device", "$base/v1/relayed-mcp/device/token/refresh"))
            val client = RelayClient(
                store = store,
                deviceName = "redmi-15",
                appVersion = "0.4.1",
                capabilitiesProvider = { JSONObject() },
                scopesProvider = { listOf(PairStore.SCOPE) },
                mcpInvoker = { body, _, _, _, _ ->
                    Thread.sleep(60)
                    JSONObject().put("jsonrpc", "2.0").put("id", JSONObject(body).get("id")).put("result", JSONObject().put("ok", true))
                },
                sleeper = { ms ->
                    synchronized(sleeps) { sleeps.add(ms) }
                    backoffSeen.countDown()
                    try { Thread.sleep(10) } catch (_: InterruptedException) {}
                },
            )
            client.start()
            assertTrue("in-flight push must succeed after in-place refresh to dmrm_v2", pushSawFreshToken.await(5, TimeUnit.SECONDS))
            assertTrue("backoff sleeper must be invoked on 409/503 errors", backoffSeen.await(5, TimeUnit.SECONDS))

            // P0 #3: tokens must still be present and updated to dmrm_v2 / dmrr_v2 (NOT wiped by 409 or transient 401!)
            assertEquals("dmrm_v2", store.get()?.token)
            assertEquals("dmrr_v2", store.get()?.refreshToken)

            // P0 #4: in-place refresh kept the session open before 503 forced reconnect
            assertTrue("backoff delays must be >= 250ms", synchronized(sleeps) { sleeps.any { it >= 250L } })

            // P0 #2: re-pair while connected must fence the old loop and preserve the new pairing's tokens
            val pair = RelayPairUri.parse("deemwar-mcp://pair?api=$base&code=NEWPAIR&name=aos")!!
            val repaired = client.exchange(pair)
            assertEquals("dmrm_repaired", repaired.token)
            assertEquals("dmrm_repaired", store.get()?.token)
            assertEquals("dmrr_repaired", store.get()?.refreshToken)
            client.stop()
        } finally {
            stop.set(true)
            ss.close()
            srv.join(1000)
        }
    }

    @Test fun p1_145_paused_client_never_sends_sharing_true_in_hello() {
        val ss = ServerSocket(0, 8, InetAddress.getByName("127.0.0.1"))
        val base = "http://127.0.0.1:${ss.localPort}"
        val stop = AtomicBoolean(false)
        val sawHello = CountDownLatch(1)
        val helloObj = AtomicReference<JSONObject>()

        val srv = Thread {
            while (!stop.get()) {
                val sock = try { ss.accept() } catch (_: Exception) { break }
                Thread {
                    sock.use { s ->
                        val inp = s.getInputStream()
                        val head = StringBuilder()
                        while (!head.endsWith("\r\n\r\n")) { val b = inp.read(); if (b < 0) return@use; head.append(b.toChar()) }
                        val path = (head.lineSequence().firstOrNull() ?: return@use).split(' ').getOrElse(1) { "" }
                        val len = Regex("(?i)content-length:\\s*(\\d+)").find(head)?.groupValues?.get(1)?.toInt() ?: 0
                        val reqBody = if (len > 0) String(inp.readNBytes(len), Charsets.UTF_8) else ""
                        val (code, respBody) = when {
                            path.startsWith("/v1/relayed-mcp/device/session") -> {
                                helloObj.set(JSONObject(reqBody))
                                sawHello.countDown()
                                200 to JSONObject().put("session_id", "sess-paused").toString()
                            }
                            else -> { Thread.sleep(150); 200 to "{\"type\":\"ping\"}\n" }
                        }
                        val bytes = respBody.toByteArray(Charsets.UTF_8)
                        s.getOutputStream().write(("HTTP/1.1 $code OK\r\nContent-Length: ${bytes.size}\r\nConnection: close\r\n\r\n").toByteArray() + bytes)
                    }
                }.apply { isDaemon = true; start() }
            }
        }.apply { isDaemon = true; start() }

        try {
            val store = RelayStore(MemoryKV())
            store.save(RelayConfig(base, "dmrm_p", "dmrr_p", "2099-01-01T00:00:00Z", "muthu", "aos", "https://muthu--aos.deemwar.com/mcp", "$base/v1/relayed-mcp/device", "$base/v1/relayed-mcp/device/token/refresh"))
            val client = RelayClient(
                store = store,
                deviceName = "redmi-15",
                appVersion = "0.4.1",
                capabilitiesProvider = { JSONObject() },
                scopesProvider = { listOf(PairStore.SCOPE) },
                mcpInvoker = { _, _, _, _, _ -> JSONObject() },
                pausedProvider = { true },
            )
            client.start()
            assertTrue(sawHello.await(3, TimeUnit.SECONDS))
            client.stop()
            assertEquals(false, helloObj.get().getBoolean("sharing"))
        } finally {
            stop.set(true)
            ss.close()
            srv.join(1000)
        }
    }
}
