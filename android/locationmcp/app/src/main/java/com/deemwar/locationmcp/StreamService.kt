package com.deemwar.locationmcp

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.location.LocationManager
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.location.LocationListenerCompat
import androidx.core.location.LocationManagerCompat
import androidx.core.location.LocationRequestCompat
import com.deemwar.locationmcp.core.Permission
import java.util.concurrent.Executors

/**
 * Continuous location delivery, only after the person confirmed it. A visible notification runs the whole time and
 * has a Stop button. Foreground service of type location started from the visible app: no background-location
 * permission is needed or requested. Not restarted after a kill or a reboot.
 */
class StreamService : Service() {
    private lateinit var lm: LocationManager
    private var listener: LocationListenerCompat? = null
    @Volatile private var pumping = false
    private val lock = Object()
    private val exec = Executors.newSingleThreadExecutor()

    override fun onBind(i: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) { Streams.get(this).engine.stop(); finish(); return START_NOT_STICKY }
        val streams = Streams.get(this)
        val cfg = streams.config()
        val dev = AndroidDevice(this)
        if (cfg == null || !streams.engine.running() || dev.permission() == Permission.DENIED) { finish(); return START_NOT_STICKY }
        goForeground(cfg.url, cfg.intervalS)
        lm = getSystemService(Context.LOCATION_SERVICE) as LocationManager
        val provider = if (dev.permission() == Permission.PRECISE) LocationManager.GPS_PROVIDER else LocationManager.NETWORK_PROVIDER
        val l = LocationListenerCompat { loc ->
            streams.engine.onFix(dev.toFix(loc), dev.permission().name.lowercase(), dev.simulated())
            synchronized(lock) { lock.notifyAll() }
        }
        listener = l
        try {
            @Suppress("MissingPermission")
            LocationManagerCompat.requestLocationUpdates(lm, provider,
                LocationRequestCompat.Builder(cfg.intervalS * 1000L).setMinUpdateDistanceMeters(cfg.minDistanceM).build(), exec, l)
        } catch (e: Exception) { finish(); return START_NOT_STICKY }
        pumping = true
        Thread({
            while (pumping) {
                val wait = streams.engine.pump()
                if (!streams.engine.running()) { finish(); break } // stopped by the agent, or the destination refused the token
                synchronized(lock) { if (pumping) lock.wait(if (wait < 0) 5000 else maxOf(50, minOf(wait, 5000))) }
            }
        }, "location-stream").apply { isDaemon = true }.start()
        return START_NOT_STICKY
    }

    private fun finish() {
        pumping = false
        synchronized(lock) { lock.notifyAll() }
        listener?.let { try { LocationManagerCompat.removeUpdates(lm, it) } catch (_: Exception) {} }
        listener = null
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() { Streams.get(this).engine.stopIfRunning(); pumping = false; super.onDestroy() }

    private fun goForeground(url: String, interval: Int) {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Location updates", NotificationManager.IMPORTANCE_LOW))
        val stop = PendingIntent.getService(this, 2, Intent(this, StreamService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val host = try { java.net.URI(url).host } catch (e: Exception) { "?" }
        val n = NotificationCompat.Builder(this, CHANNEL).setSmallIcon(android.R.drawable.ic_menu_mylocation)
            .setContentTitle("Sending my location to $host")
            .setContentText("At most every ${interval}s. Tap Stop to end.")
            .setContentIntent(open).setOngoing(true).addAction(0, "Stop", stop).build()
        if (Build.VERSION.SDK_INT >= 29) startForeground(2, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_LOCATION) else startForeground(2, n)
    }

    companion object {
        const val ACTION_STOP = "com.deemwar.locationmcp.STREAM_STOP"
        private const val CHANNEL = "stream"
        fun start(c: Context) { c.startForegroundService(Intent(c, StreamService::class.java)) }
        fun stop(c: Context) { c.startService(Intent(c, StreamService::class.java).setAction(ACTION_STOP)) }
    }
}
