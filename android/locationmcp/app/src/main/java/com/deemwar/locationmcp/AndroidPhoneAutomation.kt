package com.deemwar.locationmcp

import android.Manifest
import android.app.KeyguardManager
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
import android.provider.CallLog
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

        val canWriteSettings = Settings.System.canWrite(app)
        out.put(CapabilityStore.SETTINGS, permObj(canWriteSettings, if (canWriteSettings) "Modify system settings granted" else "Enable Modify system settings", true))

        val callLog = has(Manifest.permission.READ_CALL_LOG)
        val callPhone = has(Manifest.permission.CALL_PHONE)
        out.put(CapabilityStore.CALLS, permObj(callLog || callPhone,
            when {
                callLog && callPhone -> "call log & dial granted"
                callLog -> "call log only"
                callPhone -> "dial only"
                else -> "Call log / phone permissions not granted"
            }, false))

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

    override fun brightnessGet(): JSONObject {
        val raw = try { Settings.System.getInt(app.contentResolver, Settings.System.SCREEN_BRIGHTNESS) } catch (_: Exception) { -1 }
        val mode = try { Settings.System.getInt(app.contentResolver, Settings.System.SCREEN_BRIGHTNESS_MODE) } catch (_: Exception) { 0 }
        val maxVal = if (raw > 255) 4095 else 255
        val pct = if (raw >= 0) ((raw * 100.0) / maxVal).toInt().coerceIn(0, 100) else -1
        return JSONObject()
            .put("ok", raw >= 0)
            .put("level_pct", pct)
            .put("raw", raw)
            .put("auto", mode == Settings.System.SCREEN_BRIGHTNESS_MODE_AUTOMATIC)
            .put("can_write", Settings.System.canWrite(app))
    }

    override fun brightnessSet(levelPct: Int, auto: Boolean?): JSONObject {
        if (!Settings.System.canWrite(app)) {
            return JSONObject().put("ok", false).put("needs_permission", "WRITE_SETTINGS")
                .put("error", "Modify system settings is not granted (grant System settings in Capabilities)")
        }
        val pct = levelPct.coerceIn(0, 100)
        return try {
            val wantAuto = auto ?: false
            Settings.System.putInt(
                app.contentResolver,
                Settings.System.SCREEN_BRIGHTNESS_MODE,
                if (wantAuto) Settings.System.SCREEN_BRIGHTNESS_MODE_AUTOMATIC else Settings.System.SCREEN_BRIGHTNESS_MODE_MANUAL,
            )
            val curRaw = try { Settings.System.getInt(app.contentResolver, Settings.System.SCREEN_BRIGHTNESS) } catch (_: Exception) { 128 }
            val maxVal = if (curRaw > 255) 4095 else 255
            val raw = ((pct / 100.0) * maxVal).toInt().coerceIn(1, maxVal)
            if (!wantAuto) {
                Settings.System.putInt(app.contentResolver, Settings.System.SCREEN_BRIGHTNESS, raw)
            }
            JSONObject().put("ok", true).put("level_pct", pct).put("raw", raw).put("auto", wantAuto)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "failed to set brightness")
        }
    }

    override fun bluetoothStatus(): JSONObject {
        val on = try { Settings.Global.getInt(app.contentResolver, Settings.Global.BLUETOOTH_ON, 0) != 0 } catch (_: Exception) { false }
        return JSONObject().put("ok", true).put("enabled", on)
    }

    override fun bluetoothSet(enabled: Boolean): JSONObject {
        val before = try { Settings.Global.getInt(app.contentResolver, Settings.Global.BLUETOOTH_ON, 0) != 0 } catch (_: Exception) { false }
        if (before == enabled) return JSONObject().put("ok", true).put("enabled", enabled).put("changed", false)
        if (isKeyguardLocked()) {
            return JSONObject().put("ok", false).put("reason", "device_locked")
                .put("error", "Bluetooth toggle on Android 13+ requires an unlocked screen (Android blocks silent toggling by normal apps)")
        }
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("reason", "accessibility_off")
                .put("error", "Accessibility service is not enabled (required to toggle Bluetooth without ADB)")
        return try {
            app.startActivity(Intent(Settings.ACTION_BLUETOOTH_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            Thread.sleep(900)
            // Try clicking Bluetooth switch text in Settings
            val clicked = svc.clickText("Bluetooth", exact = false)
            Thread.sleep(700)
            val after = try { Settings.Global.getInt(app.contentResolver, Settings.Global.BLUETOOTH_ON, 0) != 0 } catch (_: Exception) { before }
            svc.globalAction("back")
            JSONObject().put("ok", after == enabled).put("enabled", after).put("changed", after != before)
                .put("ui_click", clicked.optBoolean("ok", false))
                .apply { if (after != enabled) put("error", "Bluetooth UI toggle did not change state (OEM Settings layout may differ)") }
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "bluetooth toggle failed")
        }
    }

    override fun appClose(packageName: String): JSONObject {
        val pkg = packageName.trim()
        if (pkg.isEmpty()) return JSONObject().put("ok", false).put("error", "package is required")
        if (pkg == app.packageName) return JSONObject().put("ok", false).put("error", "refusing to force-stop Agentic Mobile OS itself")
        if (isKeyguardLocked()) {
            return JSONObject().put("ok", false).put("reason", "device_locked")
                .put("error", "Force-stopping another app without ADB requires an unlocked screen")
        }
        val svc = AutomationAccessibilityService.instance
            ?: return JSONObject().put("ok", false).put("reason", "accessibility_off")
                .put("error", "Accessibility service is not enabled (required to force-stop apps without ADB)")
        return try {
            val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.parse("package:$pkg"))
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            app.startActivity(intent)
            Thread.sleep(900)
            var hit = svc.clickText("Force stop", exact = false)
            if (!hit.optBoolean("ok", false)) hit = svc.clickText("Force close", exact = false)
            if (!hit.optBoolean("ok", false)) {
                svc.globalAction("back")
                return JSONObject().put("ok", false).put("package", pkg).put("error", "Force stop button not found or app already stopped")
            }
            Thread.sleep(500)
            var confirm = svc.clickText("OK", exact = true)
            if (!confirm.optBoolean("ok", false)) confirm = svc.clickText("Force stop", exact = false)
            Thread.sleep(400)
            svc.globalAction("back")
            JSONObject().put("ok", confirm.optBoolean("ok", false)).put("package", pkg).put("method", "accessibility_app_info")
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "app_close failed")
        }
    }

    override fun appRestart(packageName: String): JSONObject {
        val closed = appClose(packageName)
        if (!closed.optBoolean("ok", false) && closed.optString("reason") in setOf("device_locked", "accessibility_off")) {
            return closed
        }
        Thread.sleep(400)
        val launched = appLaunch(packageName)
        return JSONObject()
            .put("ok", launched.optBoolean("ok", false))
            .put("package", packageName)
            .put("closed", closed.optBoolean("ok", false))
            .put("launched", launched.optBoolean("ok", false))
            .apply { if (!launched.optBoolean("ok", false)) put("error", launched.optString("error", "relaunch failed")) }
    }

    override fun callsList(limit: Int, query: String?): JSONObject {
        if (!has(Manifest.permission.READ_CALL_LOG)) {
            return JSONObject().put("ok", false).put("error", "READ_CALL_LOG permission not granted")
        }
        val cap = limit.coerceIn(1, 100)
        val q = query?.trim()?.lowercase() ?: ""
        val arr = JSONArray()
        return try {
            app.contentResolver.query(
                CallLog.Calls.CONTENT_URI,
                arrayOf(CallLog.Calls.NUMBER, CallLog.Calls.CACHED_NAME, CallLog.Calls.TYPE, CallLog.Calls.DATE, CallLog.Calls.DURATION),
                null, null, CallLog.Calls.DATE + " DESC",
            )?.use { c ->
                val iNum = c.getColumnIndex(CallLog.Calls.NUMBER)
                val iName = c.getColumnIndex(CallLog.Calls.CACHED_NAME)
                val iType = c.getColumnIndex(CallLog.Calls.TYPE)
                val iDate = c.getColumnIndex(CallLog.Calls.DATE)
                val iDur = c.getColumnIndex(CallLog.Calls.DURATION)
                while (c.moveToNext() && arr.length() < cap) {
                    val num = if (iNum >= 0) c.getString(iNum) ?: "" else ""
                    val name = if (iName >= 0) c.getString(iName) ?: "" else ""
                    if (q.isNotEmpty() && !num.lowercase().contains(q) && !name.lowercase().contains(q)) continue
                    val type = when (if (iType >= 0) c.getInt(iType) else 0) {
                        CallLog.Calls.INCOMING_TYPE -> "incoming"
                        CallLog.Calls.OUTGOING_TYPE -> "outgoing"
                        CallLog.Calls.MISSED_TYPE -> "missed"
                        CallLog.Calls.REJECTED_TYPE -> "rejected"
                        else -> "other"
                    }
                    arr.put(JSONObject()
                        .put("number", num)
                        .put("name", name)
                        .put("type", type)
                        .put("date_ms", if (iDate >= 0) c.getLong(iDate) else 0L)
                        .put("duration_s", if (iDur >= 0) c.getLong(iDur) else 0L))
                }
            }
            JSONObject().put("ok", true).put("count", arr.length()).put("calls", arr)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "failed to read call log")
        }
    }

    override fun callDial(number: String, placeCall: Boolean): JSONObject {
        val num = number.trim()
        if (num.isEmpty()) return JSONObject().put("ok", false).put("error", "number is required")
        if (placeCall && !has(Manifest.permission.CALL_PHONE)) {
            return JSONObject().put("ok", false).put("error", "CALL_PHONE permission not granted")
        }
        return try {
            val action = if (placeCall) Intent.ACTION_CALL else Intent.ACTION_DIAL
            val intent = Intent(action, Uri.parse("tel:${Uri.encode(num)}")).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            app.startActivity(intent)
            JSONObject().put("ok", true).put("number", num).put("placed", placeCall)
        } catch (e: Exception) {
            JSONObject().put("ok", false).put("error", e.message ?: "dial failed")
        }
    }

    private fun isKeyguardLocked(): Boolean {
        val km = app.getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
        return km?.isKeyguardLocked ?: false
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
