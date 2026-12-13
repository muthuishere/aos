package com.deemwar.locationmcp

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import com.deemwar.locationmcp.core.HttpServer
import com.deemwar.locationmcp.core.HttpUpstream
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.core.McpHandler
import com.deemwar.locationmcp.core.Permission
import com.deemwar.locationmcp.core.Router
import java.net.InetAddress

/**
 * A sharing session the person starts and can stop: a foreground service (visible notification) that
 * hosts the MCP server. Supports timed sessions or Always-On (START_STICKY + BootReceiver).
 */
class ShareService : Service() {
    private var server: HttpServer? = null
    private var aos: AosProcess? = null
    private val handler = Handler(Looper.getMainLooper())
    private val stopper = Runnable { stopSession() }

    override fun onBind(i: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) { stopSession(); return START_NOT_STICKY }
        val caps = Store.capabilities(this)
        val sticky = caps.alwaysOn()
        if (intent?.action == ACTION_TOGGLE_PAUSE) {
            caps.setPausedAll(!caps.isPausedAll())
            CloudRelayRuntime.pushState()
            if (server != null) updateNotification(caps.isPausedAll())
            return if (sticky) START_STICKY else START_NOT_STICKY
        }
        if (server != null) return if (sticky) START_STICKY else START_NOT_STICKY

        val fromBoot = intent?.getBooleanExtra(EXTRA_FROM_BOOT, false) ?: false
        val minutes = intent?.getIntExtra(EXTRA_MINUTES, if (sticky) 0 else 60) ?: if (sticky) 0 else 60
        val network = intent?.getBooleanExtra(EXTRA_NETWORK, caps.alwaysOnNetwork()) ?: caps.alwaysOnNetwork()
        val device = AndroidDevice(this)

        goForeground(device, fromBoot)
        val aosProc = AosProcess(this).also { aos = it }
        val upstream = if (aosProc.available()) HttpUpstream(aosProc.port, aosProc.token) { aosProc.ensure() } else null
        val phone = AndroidPhoneAutomation(this)
        val mcp = McpHandler(
            loc = LocationService(device),
            version = BuildConfigVersion.NAME,
            stream = Streams.get(this),
            upstream = upstream,
            logic = com.deemwar.locationmcp.host.LogicRuntime.get(this),
            info = com.deemwar.locationmcp.host.HostStatus(this),
            phone = phone,
            caps = caps,
            audit = Store.audit(),
            approval = AndroidApprovalGate(this),
        )
        val router = Router(mcp, Store.pairs(this), loopbackOnly = !network)
        val bind = if (network) InetAddress.getByName("0.0.0.0") else InetAddress.getByName("127.0.0.1")
        val s = HttpServer(router, bind, PORT)
        try { s.start() } catch (e: Exception) { stopSession(); return START_NOT_STICKY }
        server = s
        running = true
        networkMode = network
        endsAtMs = if (minutes <= 0) 0L else System.currentTimeMillis() + minutes * 60_000L
        if (minutes > 0) handler.postDelayed(stopper, minutes * 60_000L)
        CloudRelayRuntime.attachHandler(mcp)
        CloudRelayRuntime.startIfPaired(this)
        return if (sticky && minutes <= 0) START_STICKY else START_NOT_STICKY
    }

    private fun stopSession() {
        handler.removeCallbacks(stopper)
        CloudRelayRuntime.stop()
        CloudRelayRuntime.attachHandler(null)
        server?.stop(); server = null
        aos?.stop(); aos = null
        running = false; endsAtMs = 0L
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() { CloudRelayRuntime.stop(); CloudRelayRuntime.attachHandler(null); server?.stop(); aos?.stop(); running = false; super.onDestroy() }

    /** Android 15+ FGS timeout callback: stop cleanly instead of throwing RemoteServiceException. */
    override fun onTimeout(startId: Int, fgsType: Int) {
        stopSession()
    }

    private fun buildNotification(paused: Boolean): Notification {
        val stop = PendingIntent.getService(this, 1, Intent(this, ShareService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val pause = PendingIntent.getService(this, 2, Intent(this, ShareService::class.java).setAction(ACTION_TOGGLE_PAUSE),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val open = PendingIntent.getActivity(this, 0, Intent(this, com.deemwar.locationmcp.host.UiActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        return NotificationCompat.Builder(this, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_menu_mylocation)
            .setContentTitle(if (paused) "Agentic Mobile OS is PAUSED" else "Agentic Mobile OS is active")
            .setContentText(if (paused) "All capabilities are paused. Tap Resume to allow calls." else "Paired agents can use enabled capabilities.")
            .setContentIntent(open).setOngoing(true)
            .addAction(0, if (paused) "Resume" else "Pause All", pause)
            .addAction(0, "Stop", stop).build()
    }

    private fun updateNotification(paused: Boolean) {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.notify(1, buildNotification(paused))
    }

    private fun goForeground(device: AndroidDevice, fromBoot: Boolean) {
        val nm = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.createNotificationChannel(NotificationChannel(CHANNEL, "Phone MCP sharing", NotificationManager.IMPORTANCE_LOW))
        val n = buildNotification(Store.capabilities(this).isPausedAll())

        if (Build.VERSION.SDK_INT >= 34) {
            val hasLoc = device.permission() != Permission.DENIED
            val hasBgLoc = ContextCompat.checkSelfPermission(this, Manifest.permission.ACCESS_BACKGROUND_LOCATION) == PackageManager.PERMISSION_GRANTED
            val canUseLocType = hasLoc && (!fromBoot || hasBgLoc)
            // Android 15 enforces a 6-hour/24h cap on dataSync; use specialUse for Always-On user-initiated MCP host.
            val fgsType = if (canUseLocType) {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_LOCATION or ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
            } else {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE
            }
            startForeground(1, n, fgsType)
        } else if (Build.VERSION.SDK_INT >= 29) {
            val hasLoc = device.permission() != Permission.DENIED
            val hasBgLoc = ContextCompat.checkSelfPermission(this, Manifest.permission.ACCESS_BACKGROUND_LOCATION) == PackageManager.PERMISSION_GRANTED
            val canUseLocType = hasLoc && (!fromBoot || hasBgLoc)
            val fgsType = if (canUseLocType) {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_LOCATION or ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
            } else {
                ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
            }
            startForeground(1, n, fgsType)
        } else {
            startForeground(1, n)
        }
    }

    companion object {
        const val PORT = 7421
        const val ACTION_STOP = "com.deemwar.locationmcp.STOP"
        const val ACTION_TOGGLE_PAUSE = "com.deemwar.locationmcp.TOGGLE_PAUSE"
        const val EXTRA_MINUTES = "minutes"
        const val EXTRA_NETWORK = "network"
        const val EXTRA_FROM_BOOT = "from_boot"
        private const val CHANNEL = "sharing"
        @Volatile var running = false
        @Volatile var networkMode = false
        @Volatile var endsAtMs = 0L

        fun start(c: Context, minutes: Int, network: Boolean, fromBoot: Boolean = false) {
            val i = Intent(c, ShareService::class.java)
                .putExtra(EXTRA_MINUTES, minutes)
                .putExtra(EXTRA_NETWORK, network)
                .putExtra(EXTRA_FROM_BOOT, fromBoot)
            c.startForegroundService(i)
        }
        fun stop(c: Context) { c.startService(Intent(c, ShareService::class.java).setAction(ACTION_STOP)) }
    }
}

object BuildConfigVersion { const val NAME = BuildConfig.VERSION_NAME }
