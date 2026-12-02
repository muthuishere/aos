package com.deemwar.locationmcp.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class FakeDevice(
    var perm: Permission = Permission.PRECISE,
    var enabled: Boolean = true,
    var online: Boolean = true,
    var cached: Fix? = null,
    var next: Fix? = null,
    var clock: Long = 1_000_000_000L,
) : Device {
    var freshCalls = 0
    override fun permission() = perm
    override fun locationEnabled() = enabled
    override fun networkOnline() = online
    override fun lastKnown() = cached
    override fun fresh(timeoutMs: Long): Fix? { freshCalls++; return next }
    override fun now() = clock
}

class LocationServiceTest {
    private fun fix(ageS: Long, acc: Float = 8f, mock: Boolean = false, now: Long = 1_000_000_000L) =
        Fix(12.9716, 77.5946, acc, now - ageS * 1000, "gps", mock)

    @Test fun denied_permission_returns_status_and_no_coordinates() {
        val d = FakeDevice(perm = Permission.DENIED, cached = fix(1))
        val r = LocationService(d).get(30_000, 5_000)
        assertEquals("permission_denied", r.getString("status"))
        assertFalse(r.has("latitude"))
        assertEquals("denied", r.getJSONObject("permission").getString("status"))
        assertEquals(0, d.freshCalls)
    }

    @Test fun location_services_off() {
        val r = LocationService(FakeDevice(enabled = false, cached = fix(1))).get(30_000, 5_000)
        assertEquals("location_disabled", r.getString("status"))
        assertFalse(r.has("latitude"))
    }

    @Test fun recent_precise_cache_is_returned_without_waking_the_gps() {
        val d = FakeDevice(cached = fix(5))
        val r = LocationService(d).get(30_000, 5_000)
        assertEquals("ok", r.getString("status"))
        assertEquals("precise", r.getString("precision"))
        assertEquals(5L, r.getLong("age_s"))
        assertEquals(8.0, r.getDouble("accuracy_m"), 0.001)
        assertEquals(0, d.freshCalls)
    }

    @Test fun old_cache_triggers_a_fresh_fix_and_the_fresh_one_wins() {
        val d = FakeDevice(cached = fix(300), next = fix(1, acc = 5f))
        val r = LocationService(d).get(30_000, 5_000)
        assertEquals("ok", r.getString("status"))
        assertEquals(1L, r.getLong("age_s"))
        assertEquals(1, d.freshCalls)
    }

    @Test fun max_age_zero_forces_a_fresh_fix() {
        val d = FakeDevice(cached = fix(0), next = fix(0, acc = 3f))
        LocationService(d).get(0, 5_000)
        assertEquals(1, d.freshCalls)
    }

    @Test fun stale_when_no_fresh_fix_arrives_but_the_old_one_is_still_shown_and_flagged() {
        val d = FakeDevice(cached = fix(300), next = null)
        val r = LocationService(d).get(30_000, 5_000)
        assertEquals("stale", r.getString("status"))
        assertEquals(300L, r.getLong("age_s"))
        assertTrue(r.has("latitude"))
    }

    @Test fun no_fix_at_all() {
        val r = LocationService(FakeDevice()).get(30_000, 5_000)
        assertEquals("no_fix", r.getString("status"))
        assertFalse(r.has("latitude"))
    }

    @Test fun approximate_permission_is_always_approximate_even_with_a_good_accuracy_number() {
        val d = FakeDevice(perm = Permission.APPROXIMATE, next = fix(1, acc = 20f))
        val r = LocationService(d).get(30_000, 5_000)
        assertEquals("approximate", r.getString("status"))
        assertEquals("approximate", r.getString("precision"))
    }

    @Test fun precise_permission_but_poor_accuracy_is_approximate() {
        val r = LocationService(FakeDevice(next = fix(1, acc = 2500f))).get(30_000, 5_000)
        assertEquals("approximate", r.getString("status"))
    }

    @Test fun mock_provider_is_flagged() {
        val r = LocationService(FakeDevice(next = fix(0, mock = true))).get(0, 5_000)
        assertTrue(r.getBoolean("mock"))
        val real = LocationService(FakeDevice(next = fix(0, mock = false))).get(0, 5_000)
        assertFalse(real.getBoolean("mock"))
    }

    @Test fun offline_phone_still_reports_and_says_so() {
        val r = LocationService(FakeDevice(online = false, cached = fix(2))).get(30_000, 5_000)
        assertEquals("ok", r.getString("status"))
        assertFalse(r.getBoolean("network_online"))
    }

    @Test fun simulated_device_is_reported() {
        val sim = object : Device by FakeDevice(next = fix(0)) { override fun simulated() = true }
        assertTrue(LocationService(sim).get(0, 5_000).getBoolean("simulated_device"))
        assertFalse(LocationService(FakeDevice(next = fix(0))).get(0, 5_000).getBoolean("simulated_device"))
    }

    @Test fun status_never_includes_coordinates() {
        val r = LocationService(FakeDevice(cached = fix(7))).status()
        assertFalse(r.has("latitude")); assertFalse(r.has("longitude"))
        assertEquals(7L, r.getLong("last_fix_age_s"))
    }

    @Test fun timestamp_is_iso_utc() {
        val r = LocationService(FakeDevice(next = fix(0))).get(0, 5_000)
        assertTrue(r.getString("timestamp").matches(Regex("\\d{4}-\\d{2}-\\d{2}T\\d{2}:\\d{2}:\\d{2}Z")))
    }
}
