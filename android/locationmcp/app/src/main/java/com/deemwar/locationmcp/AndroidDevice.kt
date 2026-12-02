package com.deemwar.locationmcp

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.location.Location
import android.location.LocationManager
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import android.os.SystemClock
import androidx.core.content.ContextCompat
import androidx.core.location.LocationManagerCompat
import androidx.core.os.CancellationSignal
import com.deemwar.locationmcp.core.Device
import com.deemwar.locationmcp.core.Fix
import com.deemwar.locationmcp.core.Permission
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

/** Platform LocationManager only: no Google Play Services, so it installs and works from F-Droid. */
class AndroidDevice(private val ctx: Context) : Device {
    private val lm = ctx.getSystemService(Context.LOCATION_SERVICE) as LocationManager
    private val cm = ctx.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    private val exec = Executors.newSingleThreadExecutor()

    override fun now() = System.currentTimeMillis()

    override fun simulated() = Build.FINGERPRINT.startsWith("generic") || Build.FINGERPRINT.contains("emulator") ||
        Build.HARDWARE.contains("ranchu") || Build.HARDWARE.contains("goldfish") || Build.PRODUCT.startsWith("sdk_gphone")

    override fun permission(): Permission = when {
        granted(Manifest.permission.ACCESS_FINE_LOCATION) -> Permission.PRECISE
        granted(Manifest.permission.ACCESS_COARSE_LOCATION) -> Permission.APPROXIMATE
        else -> Permission.DENIED
    }

    override fun locationEnabled() = LocationManagerCompat.isLocationEnabled(lm)

    override fun networkOnline(): Boolean {
        val n = cm.activeNetwork ?: return false
        return cm.getNetworkCapabilities(n)?.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) == true
    }

    @Suppress("MissingPermission")
    override fun lastKnown(): Fix? {
        if (permission() == Permission.DENIED) return null
        return providers().mapNotNull { p -> try { lm.getLastKnownLocation(p) } catch (e: Exception) { null } }
            .maxByOrNull { it.elapsedRealtimeNanos }?.let(::fix)
    }

    @Suppress("MissingPermission")
    override fun fresh(timeoutMs: Long): Fix? {
        val perm = permission()
        if (perm == Permission.DENIED) return null
        // Precise: GPS gets two thirds of the wait, then the network provider tries. Approximate: network only.
        val plan = if (perm == Permission.PRECISE) {
            listOf(LocationManager.GPS_PROVIDER to timeoutMs * 2 / 3, LocationManager.NETWORK_PROVIDER to timeoutMs / 3)
        } else listOf(LocationManager.NETWORK_PROVIDER to timeoutMs)
        for ((provider, wait) in plan) {
            if (!lm.allProviders.contains(provider) || !lm.isProviderEnabled(provider)) continue
            val got = AtomicReference<Location?>()
            val done = CountDownLatch(1)
            val cancel = CancellationSignal()
            LocationManagerCompat.getCurrentLocation(lm, provider, cancel, exec) { l -> got.set(l); done.countDown() }
            if (!done.await(wait, TimeUnit.MILLISECONDS)) cancel.cancel()
            got.get()?.let { return fix(it) }
        }
        return null
    }

    private fun providers(): List<String> {
        val all = lm.allProviders
        return listOf(LocationManager.GPS_PROVIDER, LocationManager.NETWORK_PROVIDER, LocationManager.PASSIVE_PROVIDER).filter { it in all }
    }

    fun toFix(l: Location): Fix = fix(l)

    private fun fix(l: Location): Fix {
        val ageMs = (SystemClock.elapsedRealtimeNanos() - l.elapsedRealtimeNanos) / 1_000_000
        val mock = if (Build.VERSION.SDK_INT >= 31) l.isMock else @Suppress("DEPRECATION") l.isFromMockProvider
        return Fix(l.latitude, l.longitude, if (l.hasAccuracy()) l.accuracy else Float.MAX_VALUE,
            System.currentTimeMillis() - ageMs.coerceAtLeast(0), l.provider ?: "unknown", mock)
    }

    private fun granted(p: String) = ContextCompat.checkSelfPermission(ctx, p) == PackageManager.PERMISSION_GRANTED
}
