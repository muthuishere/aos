package com.deemwar.locationmcp.core

import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone

data class Fix(
    val latitude: Double,
    val longitude: Double,
    val accuracyM: Float,
    val timeMs: Long,
    val provider: String,
    /** True when the fix came from a mock provider (emulator geo fix, developer mock app). */
    val mock: Boolean,
)

enum class Permission { PRECISE, APPROXIMATE, DENIED }

/** What the app needs from the phone. Android implements it; tests fake it. */
interface Device {
    fun permission(): Permission
    fun locationEnabled(): Boolean
    fun networkOnline(): Boolean
    /** Newest cached fix across providers, never starts the GPS. */
    fun lastKnown(): Fix?
    /** Asks the phone for one fix and waits up to timeoutMs. Null when none arrived. */
    fun fresh(timeoutMs: Long): Fix?
    fun now(): Long
    /** True on an emulator or other simulated device, so a result can never be mistaken for real GPS. */
    fun simulated(): Boolean = false
}

/**
 * One request, one answer. Decides the status words the agent sees:
 * ok | approximate | stale | permission_denied | location_disabled | no_fix.
 * Never keeps coordinates, never logs.
 */
class LocationService(private val device: Device) {

    fun status(): JSONObject {
        val o = base()
        val last = device.lastKnown()
        o.put("last_fix_age_s", if (last == null) JSONObject.NULL else ageS(last))
        return o
    }

    fun get(maxAgeMs: Long, timeoutMs: Long): JSONObject {
        val perm = device.permission()
        val o = base()
        if (perm == Permission.DENIED) {
            return o.put("status", "permission_denied")
                .put("message", "Location permission is not granted. Open the Deemwar Location app on the phone and allow location.")
        }
        if (!device.locationEnabled()) {
            return o.put("status", "location_disabled")
                .put("message", "Location services are switched off on the phone.")
        }
        val last = device.lastKnown()
        val usable = maxAgeMs > 0 && last != null && age(last) <= maxAgeMs && precise(perm, last)
        val fix = if (usable) last else (device.fresh(timeoutMs) ?: last)
        if (fix == null) {
            return o.put("status", "no_fix")
                .put("message", "No location arrived within ${timeoutMs / 1000}s. Indoors or no sky view? Try again.")
        }
        // a fix just taken is never stale, even when the caller asked for max age 0
        val limit = maxOf(maxAgeMs, FRESH_GRACE_MS)
        val stale = age(fix) > limit
        val approx = !precise(perm, fix)
        o.put("status", if (stale) "stale" else if (approx) "approximate" else "ok")
        o.put("latitude", fix.latitude)
        o.put("longitude", fix.longitude)
        o.put("accuracy_m", fix.accuracyM.toDouble())
        o.put("timestamp_ms", fix.timeMs)
        o.put("timestamp", iso(fix.timeMs))
        o.put("age_s", ageS(fix))
        o.put("provider", fix.provider)
        o.put("mock", fix.mock)
        o.put("precision", if (approx) "approximate" else "precise")
        if (stale) o.put("message", "This fix is older than ${limit / 1000}s and no fresh one arrived.")
        else if (approx) o.put("message", "Only an approximate position is available (accuracy ${fix.accuracyM.toInt()} m).")
        return o
    }

    private fun base(): JSONObject = JSONObject()
        .put("permission", JSONObject().put("status", device.permission().name.lowercase()))
        .put("location_services_enabled", device.locationEnabled())
        .put("network_online", device.networkOnline())
        .put("simulated_device", device.simulated())
        .put("server_time_ms", device.now())

    private fun age(f: Fix) = (device.now() - f.timeMs).coerceAtLeast(0)
    private fun ageS(f: Fix) = age(f) / 1000
    private fun precise(p: Permission, f: Fix) = p == Permission.PRECISE && f.accuracyM < APPROX_ACCURACY_M

    private fun iso(ms: Long): String {
        val f = SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss'Z'", Locale.US)
        f.timeZone = TimeZone.getTimeZone("UTC")
        return f.format(Date(ms))
    }

    companion object {
        /** A fix worse than this is treated as approximate even with the precise permission. */
        const val APPROX_ACCURACY_M = 500f
        const val FRESH_GRACE_MS = 10_000L
    }
}
