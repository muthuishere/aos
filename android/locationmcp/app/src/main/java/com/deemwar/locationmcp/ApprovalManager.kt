package com.deemwar.locationmcp

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import androidx.core.app.NotificationCompat
import com.deemwar.locationmcp.core.ApprovalGate
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

/**
 * Interactive "Ask on phone" gate for sensitive write tools when a capability is in ASK mode.
 * Posts a high-priority notification with Approve / Deny buttons and waits up to 30 seconds.
 */
class AndroidApprovalGate(private val ctx: Context) : ApprovalGate {
    private val app = ctx.applicationContext

    override fun requestApproval(tool: String, capability: String, caller: String, summary: String): Boolean {
        val id = seq.incrementAndGet()
        val pending = Pending(CountDownLatch(1), AtomicBoolean(false))
        inflight[id] = pending

        val nm = app.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        nm.createNotificationChannel(
            NotificationChannel(CHANNEL, "Action approvals", NotificationManager.IMPORTANCE_HIGH).apply {
                description = "Approve or deny sensitive phone actions requested by AI agents."
            },
        )

        val approveIntent = PendingIntent.getBroadcast(
            app, id * 2,
            Intent(app, ApprovalReceiver::class.java).setAction(ACTION_APPROVE).putExtra(EXTRA_ID, id),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val denyIntent = PendingIntent.getBroadcast(
            app, id * 2 + 1,
            Intent(app, ApprovalReceiver::class.java).setAction(ACTION_DENY).putExtra(EXTRA_ID, id),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )

        val who = caller.ifBlank { "Paired client" }
        val body = if (summary.isNotBlank()) "$who wants to run $tool ($summary)" else "$who wants to run $tool"
        val n = NotificationCompat.Builder(app, CHANNEL)
            .setSmallIcon(android.R.drawable.ic_dialog_alert)
            .setContentTitle("Allow $tool?")
            .setContentText(body)
            .setStyle(NotificationCompat.BigTextStyle().bigText(body))
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setAutoCancel(true)
            .setTimeoutAfter(TIMEOUT_MS)
            .addAction(0, "Approve", approveIntent)
            .addAction(0, "Deny", denyIntent)
            .build()

        nm.notify(NOTIF_BASE + (id % 500), n)
        val answered = try { pending.latch.await(TIMEOUT_MS, TimeUnit.MILLISECONDS) } catch (_: InterruptedException) { false }
        inflight.remove(id)
        nm.cancel(NOTIF_BASE + (id % 500))
        return answered && pending.approved.get()
    }

    private data class Pending(val latch: CountDownLatch, val approved: AtomicBoolean)

    companion object {
        const val CHANNEL = "approvals"
        const val ACTION_APPROVE = "com.deemwar.locationmcp.APPROVE"
        const val ACTION_DENY = "com.deemwar.locationmcp.DENY"
        const val EXTRA_ID = "approval_id"
        private const val NOTIF_BASE = 4000
        private const val TIMEOUT_MS = 30_000L
        private val seq = AtomicInteger(1)
        private val inflight = ConcurrentHashMap<Int, Pending>()

        fun resolve(id: Int, approve: Boolean) {
            val p = inflight.remove(id) ?: return
            p.approved.set(approve)
            p.latch.countDown()
        }
    }
}

class ApprovalReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent?) {
        val id = intent?.getIntExtra(AndroidApprovalGate.EXTRA_ID, -1) ?: -1
        if (id < 0) return
        when (intent?.action) {
            AndroidApprovalGate.ACTION_APPROVE -> AndroidApprovalGate.resolve(id, true)
            AndroidApprovalGate.ACTION_DENY -> AndroidApprovalGate.resolve(id, false)
        }
    }
}
