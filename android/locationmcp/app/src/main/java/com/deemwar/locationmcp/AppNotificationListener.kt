package com.deemwar.locationmcp

import android.app.Notification
import android.service.notification.NotificationListenerService
import android.service.notification.StatusBarNotification
import org.json.JSONArray
import org.json.JSONObject
import java.util.ArrayDeque

/**
 * Reads active status-bar notifications and keeps an in-memory ring buffer of recent
 * notifications (even after dismissed) so agents can read OTPs, alerts, and messages
 * when the Notifications capability is enabled.
 */
class AppNotificationListener : NotificationListenerService() {

    override fun onListenerConnected() {
        super.onListenerConnected()
        instance = this
        try {
            activeNotifications?.forEach { record(it) }
        } catch (_: Exception) {}
    }

    override fun onListenerDisconnected() {
        if (instance === this) instance = null
        super.onListenerDisconnected()
    }

    override fun onNotificationPosted(sbn: StatusBarNotification?) {
        if (sbn != null) record(sbn)
    }

    fun activeList(limit: Int): JSONObject {
        val cap = limit.coerceIn(1, 100)
        val arr = JSONArray()
        val active = try { activeNotifications ?: emptyArray() } catch (e: Exception) {
            return JSONObject().put("ok", false).put("error", e.message ?: "cannot read notifications")
        }
        active.sortedByDescending { it.postTime }.take(cap).forEach { arr.put(toJson(it)) }
        return JSONObject().put("ok", true).put("count", arr.length()).put("notifications", arr)
    }

    fun dismiss(key: String): JSONObject {
        if (key.isBlank()) return JSONObject().put("ok", false).put("error", "key is required")
        cancelNotification(key)
        return JSONObject().put("ok", true).put("dismissed", key)
    }

    companion object {
        private const val MAX_RECENT = 100
        @Volatile var instance: AppNotificationListener? = null
        private val recent = ArrayDeque<JSONObject>(MAX_RECENT)

        fun isConnected(): Boolean = instance != null

        @Synchronized private fun record(sbn: StatusBarNotification) {
            val j = toJson(sbn)
            while (recent.size >= MAX_RECENT) recent.removeLast()
            recent.addFirst(j)
        }

        @Synchronized fun recentList(limit: Int): JSONObject {
            val cap = limit.coerceIn(1, MAX_RECENT)
            val arr = JSONArray()
            var i = 0
            for (item in recent) {
                if (i++ >= cap) break
                arr.put(item)
            }
            return JSONObject().put("ok", true).put("count", arr.length()).put("notifications", arr)
        }

        private fun toJson(sbn: StatusBarNotification): JSONObject {
            val extras = sbn.notification?.extras
            val title = extras?.getCharSequence(Notification.EXTRA_TITLE)?.toString() ?: ""
            val text = extras?.getCharSequence(Notification.EXTRA_BIG_TEXT)?.toString()
                ?: extras?.getCharSequence(Notification.EXTRA_TEXT)?.toString()
                ?: ""
            val sub = extras?.getCharSequence(Notification.EXTRA_SUB_TEXT)?.toString() ?: ""
            return JSONObject()
                .put("key", sbn.key)
                .put("package", sbn.packageName)
                .put("title", title.take(300))
                .put("text", text.take(1000))
                .put("sub_text", sub.take(200))
                .put("posted_ms", sbn.postTime)
                .put("ongoing", sbn.isOngoing)
        }
    }
}
