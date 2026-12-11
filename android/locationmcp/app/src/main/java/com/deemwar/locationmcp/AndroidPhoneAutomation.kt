package com.deemwar.locationmcp

import android.Manifest
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ApplicationInfo
import android.content.pm.PackageManager
import android.media.AudioManager
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.net.Uri
import android.os.BatteryManager
import android.os.Build
import android.os.Environment
import android.os.Handler
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import android.provider.ContactsContract
import android.provider.Settings
import android.telephony.SmsManager
import androidx.core.content.ContextCompat
import com.deemwar.locationmcp.core.CapabilityStore
import com.deemwar.locationmcp.core.Permission
import com.deemwar.locationmcp.core.PhoneAutomation
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicReference

/**
 * Android implementation of all phone automation & data capabilities.
 * Every method checks the required Android permission and returns structured JSON (never throws).
 */
class AndroidPhoneAutomation(private val ctx: Context) : PhoneAutomation {
    private val app = ctx.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())

    override fun osPermissions(): JSONObject {
        val out = JSONObject()
        val locPerm = AndroidDevice(app).permission()
        val bgLoc = if (Build.VERSION.SDK_INT >= 29) has(Manifest.permission.ACCESS_BACKGROUND_LOCATION) else (locPerm != Permission.DENIED)
        out.put(CapabilityStore.LOCATION, permObj(locPerm != Permission.DENIED,
            if (locPerm == Permission.PRECISE) (if (bgLoc) "precise (all the time)" else "precise (while in use)")
            else if (locPerm == Permission.APPROXIMATE) "approximate" else "location permission denied", false))
        out.put(CapabilityStore.STREAM, permObj(locPerm != Permission.DENIED, if (locPerm != Permission.DENIED) "ready" else "needs location permission", false))

        val accOn = AutomationAccessibilityService.isConnected()
        out.put(CapabilityStore.SCREEN, permObj(accOn, if (accOn) "Accessibility service active" else "Enable Deemwar Automation in Accessibility settings", true))

        out.put(CapabilityStore.APPS, permObj(true, "ready", false))

        val notifOn = AppNotificationListener.isConnected() || isNotificationListenerEnabled()
        out.put(CapabilityStore.NOTIFICATIONS, permObj(notifOn, if (notifOn) "Notification access active" else "Enable Deemwar Notifications in Notification access", true))

        val smsSend = has(Manifest.permission.SEND_SMS)
        val smsRead = has(Manifest.permission.READ_SMS)
        out.put(CapabilityStore.SMS, permObj(smsSend || smsRead,
            when {
                smsSend && smsRead -> "read & send granted"
                smsSend -> "send only"
                smsRead -> "read only"
                else -> "SMS permission not granted"
            }, false))

        val contacts = has(Manifest.permission.READ_CONTACTS)
        out.put(CapabilityStore.CONTACTS, permObj(contacts, if (contacts) "granted" else "Contacts permission not granted", false))

        val storage = if (Build.VERSION.SDK_INT >= 30) Environment.isExternalStorageManager() else has(Manifest.permission.READ_EXTERNAL_STORAGE)
        out.put(CapabilityStore.STORAGE, permObj(storage, if (storage) "All files access granted" else "Enable All files access in Settings", Build.VERSION.SDK_INT >= 30))

        out.put(CapabilityStore.DEVICE, permObj(true, "ready", false))
        out.put(CapabilityStore.AOS, permObj(true, "124 bundled tools", false))
        out.put(CapabilityStore.LOGIC, permObj(true, "WASM runtime ready", false))
        return out
    }

    override fun deviceStatus(): JSONObject {
        val bm = app.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
        val level = bm?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1
        val scale = bm?.getIntExtra(BatteryManager.EXTRA_SCALE, 100) ?: 100
        val pct = if (level >= 0 && scale > 0) (level * 100) / scale else -1
        val status = bm?.getIntExtra(BatteryManager.EXTRA_STATUS, -1) ?: -1
        val charging = status == BatteryManager.BATTERY_STATUS_CHARGING || status == BatteryManager.BATTERY_STATUS_FULL

        val cm = app.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
        val nc = cm?.getNetworkCapabilities(cm.activeNetwork)
        val netType = when {
            nc == null -> "offline"
            nc.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "wifi"
            nc.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "cellular"
            nc.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "ethernet"
            nc.hasTransport(NetworkCapabilities.TRANSPORT_VPN) -> "vpn"
            else -> "other"
        }

        val pm = app.getSystemService(Context.POWER_SERVICE) as? PowerManager
        val am = app.getSystemService(Context.AUDIO_SERVICE) as? AudioManager
        val ringer = when (am?.ringerMode) {
            AudioManager.RINGER_MODE_SILENT -> "silent"
            AudioManager.RINGER_MODE_VIBRATE -> "vibrate"
            AudioManager.RINGER_MODE_NORMAL -> "normal"
            else -> "unknown"
        }

        val batteryUnrestricted = pm?.isIgnoringBatteryOptimizations(app.packageName) ?: false
        return JSONObject()
            .put("model", "${Build.MANUFACTURER} ${Build.MODEL}")
            .put("android_version", Build.VERSION.RELEASE)
            .put("sdk_int", Build.VERSION.SDK_INT)
            .put("battery_pct", pct)
            .put("charging", charging)
            .put("battery_unrestricted", batteryUnrestricted)
            .put("network", netType)
            .put("screen_on", pm?.isInteractive ?: false)
            .put("ringer_mode", ringer)
            .put("uptime_s", SystemClock.elapsedRealtime() / 1000)
            .put("sharing_running", ShareService.running)
            .put("always_on", Store.capabilities(app).alwaysOn())
            .put("accessibility_connected", AutomationAccessibilityService.isConnected())
            .put("notification_listener_connected", AppNotificationListener.isConnected())
    }

    override fun clipboardGet(): JSONObject = onMain {
        val cm = app.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        val text = cm.primaryClip?.takeIf { it.itemCount > 0 }?.getItemAt(0)?.coerceToText(app)?.toString() ?: ""
        JSONObject().put("ok", true).put("text", text)
    }

    override fun clipboardSet(text: String): JSONObject = onMain {
        val cm = app.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        cm.setPrimaryClip(ClipData.newPlainText("deemwar", text))
        JSONObject().put("ok", true).put("length", text.length)
    }

    override fun appsList(query: String?, includeSystem: Boolean): JSONObject {
        val pm = app.packageManager
        val q = query?.trim()?.lowercase() ?: ""
        val pkgs = pm.getInstalledApplications(PackageManager.GET_META_DATA)
        val arr = JSONArray()
        for (ai in pkgs) {
            val isSys = (ai.flags and ApplicationInfo.FLAG_SYSTEM) != 0
            if (isSys && !includeSystem) continue
            val launchable = pm.getLaunchIntentForPackage(ai.packageName) != null
            if (!includeSystem && !launchable) continue
            val label = try { pm.getApplicationLabel(ai).toString() } catch (_: Exception) { ai.packageName }
            if (q.isNotEmpty() && !label.lowercase().contains(q) && !ai.packageName.lowercase().contains(q)) continue
            arr.put(JSONObject().put("package", ai.packageName).put("label", label).put("system", isSys).put("launchable", launchable))
            if (arr.length() >= 200) break
        }
        return JSONObject().put("ok", true).put("count", arr.length()).put("apps", arr)
    }

    override fun appLaunch(packageName: String): JSONObject {
        if (packageName.isBlank()) return JSONObject().put("ok", false).put("error", "package is required")
        val intent = app.packageManager.getLaunchIntentForPackage(packageName)
            ?: return JSONObject().put("ok", false).put("error", "no launchable app for package '$packageName'")
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        return try {
            app.startActivity(intent)
            JSONObject().put("ok", true).put("launched", packageName)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "launch failed")
        }
    }

    override fun openUrl(url: String): JSONObject {
        val u = url.trim()
        if (!u.startsWith("http://") && !u.startsWith("https://") && !u.startsWith("tel:") && !u.startsWith("mailto:")) {
            return JSONObject().put("ok", false).put("error", "url must start with http://, https://, tel:, or mailto:")
        }
        return try {
            val intent = Intent(Intent.ACTION_VIEW, Uri.parse(u)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            app.startActivity(intent)
            JSONObject().put("ok", true).put("opened", u)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "could not open url")
        }
    }

    override fun notificationsList(limit: Int): JSONObject {
        val svc = AppNotificationListener.instance
            ?: return JSONObject().put("ok", false).put("error", "Notification access is not enabled (enable Deemwar Notifications in Settings)")
        return svc.activeList(limit)
    }

    override fun notificationsRecent(limit: Int): JSONObject {
        if (!AppNotificationListener.isConnected() && !isNotificationListenerEnabled()) {
            return JSONObject().put("ok", false).put("error", "Notification access is not enabled")
        }
        return AppNotificationListener.recentList(limit)
    }

    override fun notificationsDismiss(key: String): JSONObject {
        val svc = AppNotificationListener.instance
            ?: return JSONObject().put("ok", false).put("error", "Notification access is not enabled")
        return svc.dismiss(key)
    }

    override fun smsList(limit: Int, query: String?): JSONObject {
        if (!has(Manifest.permission.READ_SMS)) return JSONObject().put("ok", false).put("error", "READ_SMS permission not granted")
        val cap = limit.coerceIn(1, 100)
        val q = query?.trim()?.lowercase() ?: ""
        val arr = JSONArray()
        return try {
            app.contentResolver.query(
                Uri.parse("content://sms/inbox"),
                arrayOf("_id", "address", "body", "date", "read"),
                null, null, "date DESC"
            )?.use { c ->
                val iId = c.getColumnIndex("_id")
                val iAddr = c.getColumnIndex("address")
                val iBody = c.getColumnIndex("body")
                val iDate = c.getColumnIndex("date")
                val iRead = c.getColumnIndex("read")
                while (c.moveToNext() && arr.length() < cap) {
                    val addr = if (iAddr >= 0) c.getString(iAddr) ?: "" else ""
                    val body = if (iBody >= 0) c.getString(iBody) ?: "" else ""
                    if (q.isNotEmpty() && !addr.lowercase().contains(q) && !body.lowercase().contains(q)) continue
                    arr.put(JSONObject()
                        .put("id", if (iId >= 0) c.getString(iId) else "")
                        .put("from", addr)
                        .put("body", body.take(1000))
                        .put("date_ms", if (iDate >= 0) c.getLong(iDate) else 0L)
                        .put("read", if (iRead >= 0) c.getInt(iRead) == 1 else false))
                }
            }
            JSONObject().put("ok", true).put("count", arr.length()).put("messages", arr)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "failed to read SMS")
        }
    }

    override fun smsSend(to: String, body: String): JSONObject {
        if (!has(Manifest.permission.SEND_SMS)) return JSONObject().put("ok", false).put("error", "SEND_SMS permission not granted")
        val dest = to.trim()
        val text = body.trim()
        if (dest.isEmpty() || text.isEmpty()) return JSONObject().put("ok", false).put("error", "to and body are required")
        // Simple safety rate limit: max 10 SMS per 5 minutes
        synchronized(smsTimestamps) {
            val now = System.currentTimeMillis()
            smsTimestamps.removeAll { now - it > 5 * 60_000L }
            if (smsTimestamps.size >= 10) return JSONObject().put("ok", false).put("error", "SMS rate limit reached (10 per 5 minutes)")
            smsTimestamps.add(now)
        }
        return try {
            val mgr = if (Build.VERSION.SDK_INT >= 31) app.getSystemService(SmsManager::class.java) else @Suppress("DEPRECATION") SmsManager.getDefault()
            val parts = mgr.divideMessage(text)
            if (parts.size > 1) mgr.sendMultipartTextMessage(dest, null, parts, null, null)
            else mgr.sendTextMessage(dest, null, text, null, null)
            JSONObject().put("ok", true).put("to", dest).put("parts", parts.size)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "SMS send failed")
        }
    }

    override fun contactsSearch(query: String, limit: Int): JSONObject {
        return queryContacts(query.trim(), limit)
    }

    override fun contactsList(limit: Int): JSONObject {
        return queryContacts("", limit)
    }

    private fun queryContacts(query: String, limit: Int): JSONObject {
        if (!has(Manifest.permission.READ_CONTACTS)) return JSONObject().put("ok", false).put("error", "READ_CONTACTS permission not granted")
        val cap = limit.coerceIn(1, 200)
        val q = query.lowercase()
        val arr = JSONArray()
        val seen = HashSet<String>()
        return try {
            app.contentResolver.query(
                ContactsContract.CommonDataKinds.Phone.CONTENT_URI,
                arrayOf(ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME, ContactsContract.CommonDataKinds.Phone.NUMBER),
                null, null, ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME + " ASC"
            )?.use { c ->
                val iName = c.getColumnIndex(ContactsContract.CommonDataKinds.Phone.DISPLAY_NAME)
                val iNum = c.getColumnIndex(ContactsContract.CommonDataKinds.Phone.NUMBER)
                while (c.moveToNext() && arr.length() < cap) {
                    val name = if (iName >= 0) c.getString(iName) ?: "" else ""
                    val num = if (iNum >= 0) c.getString(iNum) ?: "" else ""
                    if (q.isNotEmpty() && !name.lowercase().contains(q) && !num.lowercase().contains(q)) continue
                    val key = "$name|$num"
                    if (!seen.add(key)) continue
                    arr.put(JSONObject().put("name", name).put("number", num))
                }
            }
            JSONObject().put("ok", true).put("count", arr.length()).put("contacts", arr)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "failed to read contacts")
        }
    }

    override fun screenTree(maxDepth: Int, compact: Boolean): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled (enable Agentic Mobile OS Automation in Accessibility settings)")
        return svc.dumpTree(maxDepth, compact)
    }

    override fun screenCapture(): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.captureScreen()
    }

    override fun uiTap(x: Float, y: Float): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.tap(x, y)
    }

    override fun uiClickText(text: String, exact: Boolean): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.clickText(text, exact)
    }

    override fun uiClickRef(ref: String): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.clickRef(ref)
    }

    override fun uiType(text: String, submit: Boolean): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.typeText(text, submit)
    }

    override fun uiSwipe(x1: Float, y1: Float, x2: Float, y2: Float, durationMs: Long): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.swipe(x1, y1, x2, y2, durationMs)
    }

    override fun uiAction(action: String): JSONObject {
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("error", "Accessibility service is not enabled")
        return svc.globalAction(action)
    }

    private fun has(perm: String) = ContextCompat.checkSelfPermission(app, perm) == PackageManager.PERMISSION_GRANTED

    private fun isNotificationListenerEnabled(): Boolean {
        val flat = Settings.Secure.getString(app.contentResolver, "enabled_notification_listeners") ?: return false
        return flat.contains(app.packageName)
    }

    private fun permObj(granted: Boolean, reason: String, needsSettings: Boolean) =
        JSONObject().put("granted", granted).put("reason", reason).put("needs_settings", needsSettings)

    private fun onMain(block: () -> JSONObject): JSONObject {
        if (Looper.myLooper() == Looper.getMainLooper()) return block()
        val latch = CountDownLatch(1)
        val ref = AtomicReference<JSONObject>()
        mainHandler.post {
            try { ref.set(block()) } catch (e: Exception) { ref.set(JSONObject().put("ok", false).put("error", e.message ?: "failed")) }
            finally { latch.countDown() }
        }
        latch.await(3, TimeUnit.SECONDS)
        return ref.get() ?: JSONObject().put("ok", false).put("error", "timed out")
    }

    companion object {
        private val smsTimestamps = ArrayList<Long>()
    }
}
