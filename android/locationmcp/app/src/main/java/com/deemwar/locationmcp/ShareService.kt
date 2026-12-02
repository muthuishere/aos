package com.deemwar.locationmcp

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import androidx.core.app.NotificationCompat
import com.deemwar.locationmcp.core.HttpServer
import com.deemwar.locationmcp.core.HttpUpstream
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.core.McpHandler
import com.deemwar.locationmcp.core.Router
import java.net.InetAddress

/**
 * A sharing session the person starts and can stop: a foreground service (visible notification) that
 * hosts the MCP server for a chosen time. Between requests it does nothing, the GPS is only asked
 * when get_location is called. This is what lets a fix be taken while the app is in the background.
 */
class ShareService : Service() {
    private var server: HttpServer? = null
    private var aos: AosProcess? = null
    private val handler = Handler(Looper.getMainLooper())
    private val stopper = Runnable { stopSession() }

    override fun onBind(i: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) { stopSession(); return START_NOT_STICKY }
        if (server != null) return START_NOT_STICKY
        val minutes = intent?.getIntExtra(EXTRA_MINUTES, 60) ?: 60
        val network = intent?.getBooleanExtra(EXTRA_NETWORK, false) ?: false
        val device = AndroidDevice(this)
        if (device.permission() == com.deemwar.locationmcp.core.Permission.DENIED) { stopSelf(); return START_NOT_STICKY }

        goForeground()
        val aosProc = AosProcess(this).also { aos = it }
        val upstream = if (aosProc.available()) HttpUpstream(aosProc.port, aosProc.token) { aosProc.ensure() } else null
        val router = Router(McpHandler(LocationService(device), BuildConfigVersion.NAME, Streams.get(this), upstream, com.deemwar.locationmcp.host.LogicRuntime.get(this), com.deemwar.locationmcp.host.HostStatus(this)), Store.pairs(this), loopbackOnly = !network)
        val bind = if (network) InetAddress.getByName("0.0.0.0") else InetAddress.getByName("127.0.0.1")
        val s = HttpServer(router, bind, PORT)
        try { s.start() } catch (e: Exception) { stopSession(); return START_NOT_STICKY }
        server = s
        running = true
        networkMode = network
        endsAtMs = if (minutes <= 0) 0L else System.currentTimeMillis() + minutes * 60_000L
        if (minutes > 0) handler.postDelayed(stopper, minutes * 60_000L)
        return START_NOT_STICKY // a killed session is not silently revived: the person starts sharing again
    }

    private fun stopSession() {
        handler.removeCallbacks(stopper)
        server?.stop(); server = null
        aos?.stop(); aos = null
        running = false; endsAtMs = 0L
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() { server?.stop(); aos?.stop(); running = false; super.onDestroy() }

    private fun goForeground() {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Location sharing", NotificationManager.IMPORTANCE_LOW))
        val stop = PendingIntent.getService(this, 1, Intent(this, ShareService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val n: Notification = NotificationCompat.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_menu_mylocation)
            .setContentTitle("Location sharing is on")
            .setContentText("Paired agents can ask for one fix. Tap Stop to end.")
            .setContentIntent(open).setOngoing(true)
            .addAction(0, "Stop", stop).build()
        if (Build.VERSION.SDK_INT >= 29) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_LOCATION)
        else startForeground(1, n)
    }

    companion object {
        const val PORT = 7421
        const val ACTION_STOP = "com.deemwar.locationmcp.STOP"
        const val EXTRA_MINUTES = "minutes"
        const val EXTRA_NETWORK = "network"
        private const val CHANNEL = "sharing"
        @Volatile var running = false
        @Volatile var networkMode = false
        @Volatile var endsAtMs = 0L

        fun start(c: Context, minutes: Int, network: Boolean) {
            c.startForegroundService(Intent(c, ShareService::class.java).putExtra(EXTRA_MINUTES, minutes).putExtra(EXTRA_NETWORK, network))
        }
        fun stop(c: Context) { c.startService(Intent(c, ShareService::class.java).setAction(ACTION_STOP)) }
    }
}

object BuildConfigVersion { const val NAME = BuildConfig.VERSION_NAME }
