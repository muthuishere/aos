package com.deemwar.locationmcp.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.json.JSONObject
import org.junit.Test
import java.io.IOException

class StreamEngineTest {
    private class Net(var results: ArrayDeque<Int> = ArrayDeque(), var default: Int = 200) : Sender {
        val bodies = ArrayList<String>(); val bearers = ArrayList<String?>(); var down = false
        override fun post(url: String, bearer: String?, body: String): Int {
            if (down) throw IOException("down")
            bodies.add(body); bearers.add(bearer)
            return results.removeFirstOrNull() ?: default
        }
    }
    private var now = 1_000_000L
    private fun engine(net: Net, max: Int = 100) = StreamEngine(net, { now }, "dev1", max, { 0.0 })
    private fun fix(lat: Double, lon: Double = 77.0, t: Long = now) = Fix(lat, lon, 6f, t, "gps", false)
    private val cfg = StreamConfig("https://h.example/in", "tok", 10, 0f)

    @Test fun off_until_started_and_nothing_queues_before_the_person_starts() {
        val e = engine(Net())
        assertFalse(e.onFix(fix(12.0), "precise", false))
        assertEquals("off", e.status().getString("state"))
        assertEquals(-1L, e.pump())
    }

    @Test fun interval_gates_deliveries() {
        val net = Net(); val e = engine(net); e.start(cfg)
        assertTrue(e.onFix(fix(12.0), "precise", false))
        now += 3000; assertFalse(e.onFix(fix(12.1), "precise", false))
        now += 7000; assertTrue(e.onFix(fix(12.2), "precise", false))
        while (e.pump() == 0L) {}
        assertEquals(2, net.bodies.size)
    }

    @Test fun distance_must_also_be_met_when_set() {
        val net = Net(); val e = engine(net); e.start(cfg.copy(minDistanceM = 100f))
        assertTrue(e.onFix(fix(12.00000), "precise", false))
        now += 20_000; assertFalse("5 m is under 100 m", e.onFix(fix(12.00005), "precise", false))
        now += 20_000; assertTrue("about 220 m", e.onFix(fix(12.00200), "precise", false))
    }

    @Test fun payload_has_everything_the_backend_needs_and_the_bearer_is_sent() {
        val net = Net(); val e = engine(net); e.start(cfg)
        e.onFix(Fix(12.9716, 77.5946, 4.5f, 123456L, "gps", true), "precise", true); e.pump()
        val b = JSONObject(net.bodies.single())
        assertEquals("location", b.getString("event")); assertEquals(1, b.getInt("seq")); assertEquals("dev1", b.getString("device_id"))
        assertEquals(12.9716, b.getDouble("latitude"), 1e-9); assertEquals(77.5946, b.getDouble("longitude"), 1e-9)
        assertEquals(4.5, b.getDouble("accuracy_m"), 1e-6); assertEquals(123456L, b.getLong("timestamp_ms"))
        assertTrue(b.getBoolean("mock")); assertTrue(b.getBoolean("simulated_device")); assertEquals("precise", b.getString("permission"))
        assertEquals("tok", net.bearers.single())
    }

    @Test fun retry_backs_off_exponentially_to_a_cap_then_recovers_without_losing_the_event() {
        val net = Net(); net.down = true
        val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false)
        val waits = ArrayList<Long>()
        repeat(9) { val w = e.pump(); waits.add(w); now += w }
        assertEquals(listOf(1000L, 2000L, 4000L, 8000L, 16000L, 32000L, 60000L, 60000L, 60000L), waits)
        assertEquals("destination unreachable", e.status().getString("last_error"))
        assertEquals(1, e.status().getInt("queued"))
        net.down = false
        assertEquals(0L, e.pump().coerceAtLeast(0).let { if (e.status().getInt("queued") == 0) 0L else it })
        assertEquals(1L, e.status().getLong("delivered")); assertEquals(0, e.status().getInt("queued"))
        assertTrue(e.status().isNull("last_error"))
    }

    @Test fun pump_does_not_retry_before_the_backoff_has_passed() {
        val net = Net(); net.down = true
        val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false)
        e.pump(); val sent = net.bodies.size
        now += 500; assertEquals(500L, e.pump()); net.down = false
        assertEquals(sent, net.bodies.size)
    }

    @Test fun server_errors_and_429_are_retried() {
        val net = Net(ArrayDeque(listOf(503, 429, 200))); val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false)
        repeat(3) { val w = e.pump(); if (w > 0) now += w }
        assertEquals(1L, e.status().getLong("delivered")); assertEquals(2L, e.status().getLong("failed_attempts"))
    }

    @Test fun a_rejected_event_is_dropped_not_retried_forever() {
        val net = Net(ArrayDeque(listOf(422))); val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false)
        e.pump()
        assertEquals(0, e.status().getInt("queued")); assertEquals(1L, e.status().getLong("dropped")); assertTrue(e.running())
    }

    @Test fun refused_token_stops_the_stream_and_says_so() {
        val net = Net(ArrayDeque(listOf(401))); val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false)
        e.pump()
        assertEquals("auth_failed", e.status().getString("state")); assertFalse(e.running())
        assertFalse(e.onFix(fix(13.0), "precise", false))
        assertTrue(e.status().getString("last_error").contains("401"))
    }

    @Test fun service_teardown_does_not_hide_an_auth_failure() {
        val net = Net(ArrayDeque(listOf(401))); val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false); e.pump()
        e.stopIfRunning()
        assertEquals("auth_failed", e.status().getString("state"))
        e.stop() // the person or agent stopping on purpose does reset it
        assertEquals("off", e.status().getString("state"))
    }

    @Test fun queue_is_bounded_and_drops_the_oldest() {
        val net = Net(); net.down = true
        val e = engine(net, max = 3); e.start(cfg.copy(intervalS = 5))
        repeat(5) { e.onFix(fix(12.0 + it), "precise", false); now += 6000 }
        assertEquals(3, e.status().getInt("queued")); assertEquals(2L, e.status().getLong("dropped"))
        net.down = false
        while (true) { val w = e.pump(); if (w < 0) break; now += maxOf(w, 0) }
        assertEquals(listOf(3, 4, 5), net.bodies.map { JSONObject(it).getInt("seq") })
    }

    @Test fun stop_clears_the_queue_and_stops_delivery() {
        val net = Net(); val e = engine(net); e.start(cfg); e.onFix(fix(12.0), "precise", false)
        e.stop()
        assertEquals(-1L, e.pump()); assertEquals(0, net.bodies.size); assertFalse(e.onFix(fix(13.0), "precise", false))
    }

    @Test fun status_never_exposes_the_token_or_coordinates() {
        val net = Net(); val e = engine(net); e.start(cfg); e.onFix(fix(12.34567), "precise", false); e.pump()
        val s = e.status().toString()
        assertFalse(s.contains("tok")); assertFalse(s.contains("12.34567")); assertEquals("https://h.example", e.status().getString("destination"))
    }

    @Test fun distance_helper_is_right() {
        val d = StreamEngine.distanceM(fix(12.0, 77.0), fix(12.0, 77.001))
        assertEquals(108.9, d, 1.0)
    }
}

class UrlPolicyTest {
    @Test fun https_anywhere() = assertNull(UrlPolicy.check("https://hooks.example.com/x"))
    @Test fun http_on_private_and_vpn_ranges_and_localhost() {
        for (u in listOf("http://127.0.0.1:8080/a", "http://localhost:1/a", "http://10.0.0.5/a", "http://192.168.1.9/a",
            "http://172.20.1.1/a", "http://100.101.102.103/a", "http://169.254.1.1/a")) assertNull(u, UrlPolicy.check(u))
    }
    @Test fun http_on_the_public_internet_is_refused() {
        for (u in listOf("http://example.com/a", "http://8.8.8.8/a", "http://172.32.0.1/a", "http://100.128.0.1/a", "http://11.0.0.1/a"))
            assertTrue(u, UrlPolicy.check(u) != null)
    }
    @Test fun odd_schemes_and_credentials_are_refused() {
        for (u in listOf("ftp://x.example/a", "file:///etc/passwd", "javascript:alert(1)", "https://user:pw@x.example/a", "https:///nohost", "nonsense"))
            assertTrue(u, UrlPolicy.check(u) != null)
    }
}
