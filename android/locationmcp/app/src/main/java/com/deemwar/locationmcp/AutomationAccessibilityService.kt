package com.deemwar.locationmcp

import android.accessibilityservice.AccessibilityService
import android.accessibilityservice.GestureDescription
import android.graphics.Bitmap
import android.graphics.Path
import android.graphics.Rect
import android.os.Build
import android.os.Bundle
import android.util.Base64
import android.view.Display
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference

/**
 * Reboot-proof on-device UI automation via Android's official AccessibilityService.
 * Supports compact ref-based snapshots (e1, e2, e3...) + ui_click_ref for low-token LLM control.
 */
class AutomationAccessibilityService : AccessibilityService() {

    private data class RefTarget(val text: String, val desc: String, val viewId: String, val bounds: Rect)
    private val lastRefs = ConcurrentHashMap<String, RefTarget>()

    override fun onServiceConnected() {
        super.onServiceConnected()
        instance = this
    }

    override fun onAccessibilityEvent(event: AccessibilityEvent?) {
        // On-demand reads via rootInActiveWindow; no background event logging.
    }

    override fun onInterrupt() {}

    override fun onDestroy() {
        if (instance === this) instance = null
        lastRefs.clear()
        super.onDestroy()
    }

    fun dumpTree(maxDepth: Int, compact: Boolean = true): JSONObject {
        val root = rootInActiveWindow ?: return JSONObject().put("ok", false).put("error", "no active window")
        val depth = maxDepth.coerceIn(1, 20)
        val pkg = root.packageName?.toString() ?: ""
        lastRefs.clear()
        return if (compact) {
            val seq = AtomicInteger(0)
            val elements = JSONArray()
            collectCompact(root, 0, depth, seq, elements)
            JSONObject()
                .put("ok", true)
                .put("mode", "compact")
                .put("package", pkg)
                .put("count", elements.length())
                .put("elements", elements)
                .put("hint", "Call ui_click_ref({ref:'e1'}) to click an element, or ui_type({text:'...'}) to type.")
        } else {
            val tree = dumpNode(root, 0, depth)
            JSONObject().put("ok", true).put("mode", "raw").put("package", pkg).put("tree", tree)
        }
    }

    private fun collectCompact(node: AccessibilityNodeInfo, depth: Int, maxDepth: Int, seq: AtomicInteger, out: JSONArray) {
        if (out.length() >= 150) return
        val text = node.text?.toString()?.trim().orEmpty()
        val desc = node.contentDescription?.toString()?.trim().orEmpty()
        val viewId = node.viewIdResourceName?.substringAfterLast('/').orEmpty()
        val interactive = node.isClickable || node.isEditable || node.isCheckable || node.isScrollable
        val meaningful = interactive || text.isNotEmpty() || desc.isNotEmpty()

        if (meaningful) {
            val r = Rect()
            node.getBoundsInScreen(r)
            if (r.width() > 0 && r.height() > 0) {
                val ref = "e${seq.incrementAndGet()}"
                lastRefs[ref] = RefTarget(text, desc, node.viewIdResourceName.orEmpty(), r)
                val o = JSONObject().put("ref", ref)
                node.className?.toString()?.let { o.put("role", it.substringAfterLast('.')) }
                if (text.isNotEmpty()) o.put("text", text.take(200))
                if (desc.isNotEmpty() && desc != text) o.put("desc", desc.take(200))
                if (viewId.isNotEmpty()) o.put("id", viewId)
                if (node.isClickable) o.put("clickable", true)
                if (node.isEditable) o.put("editable", true)
                if (node.isScrollable) o.put("scrollable", true)
                if (node.isFocused) o.put("focused", true)
                if (node.isChecked) o.put("checked", true)
                o.put("center", JSONArray().put(r.centerX()).put(r.centerY()))
                out.put(o)
            }
        }
        if (depth < maxDepth) {
            for (i in 0 until node.childCount.coerceAtMost(80)) {
                val c = node.getChild(i) ?: continue
                collectCompact(c, depth + 1, maxDepth, seq, out)
            }
        }
    }

    fun clickRef(ref: String): JSONObject {
        val key = ref.trim().lowercase()
        val target = lastRefs[key]
            ?: return JSONObject().put("ok", false).put("error", "unknown ref '$ref' (call screen_tree first)")
        val root = rootInActiveWindow
        if (root != null) {
            val node = findMatchingNode(root, target)
            if (node != null) {
                var clickable: AccessibilityNodeInfo? = node
                while (clickable != null && !clickable.isClickable) clickable = clickable.parent
                if (clickable != null && clickable.performAction(AccessibilityNodeInfo.ACTION_CLICK)) {
                    return JSONObject().put("ok", true).put("ref", key).put("method", "action_click")
                }
            }
        }
        return tap(target.bounds.exactCenterX(), target.bounds.exactCenterY()).put("ref", key).put("method", "tap_bounds")
    }

    private fun findMatchingNode(node: AccessibilityNodeInfo, target: RefTarget): AccessibilityNodeInfo? {
        val r = Rect()
        node.getBoundsInScreen(r)
        if (r == target.bounds) {
            val t = node.text?.toString()?.trim().orEmpty()
            val d = node.contentDescription?.toString()?.trim().orEmpty()
            if (t == target.text && d == target.desc) return node
        }
        for (i in 0 until node.childCount) {
            val c = node.getChild(i) ?: continue
            findMatchingNode(c, target)?.let { return it }
        }
        return null
    }

    private fun dumpNode(node: AccessibilityNodeInfo, depth: Int, maxDepth: Int): JSONObject {
        val o = JSONObject()
        node.className?.toString()?.let { o.put("class", it.substringAfterLast('.')) }
        node.viewIdResourceName?.let { o.put("id", it) }
        node.text?.toString()?.takeIf { it.isNotEmpty() }?.let { o.put("text", it.take(300)) }
        node.contentDescription?.toString()?.takeIf { it.isNotEmpty() }?.let { o.put("desc", it.take(300)) }
        if (node.isClickable) o.put("clickable", true)
        if (node.isEditable) o.put("editable", true)
        if (node.isScrollable) o.put("scrollable", true)
        if (node.isFocused) o.put("focused", true)
        if (node.isChecked) o.put("checked", true)
        val r = Rect()
        node.getBoundsInScreen(r)
        o.put("bounds", JSONArray().put(r.left).put(r.top).put(r.right).put(r.bottom))
        if (depth < maxDepth && node.childCount > 0) {
            val kids = JSONArray()
            for (i in 0 until node.childCount.coerceAtMost(80)) {
                val c = node.getChild(i) ?: continue
                kids.put(dumpNode(c, depth + 1, maxDepth))
            }
            if (kids.length() > 0) o.put("children", kids)
        }
        return o
    }

    fun captureScreen(): JSONObject {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) {
            return JSONObject().put("ok", false).put("error", "screen_capture requires Android 11+")
        }
        val latch = CountDownLatch(1)
        val out = AtomicReference<JSONObject>()
        takeScreenshot(Display.DEFAULT_DISPLAY, mainExecutor, object : TakeScreenshotCallback {
            override fun onSuccess(screenshot: ScreenshotResult) {
                try {
                    val bmp = Bitmap.wrapHardwareBuffer(screenshot.hardwareBuffer, screenshot.colorSpace)
                    screenshot.hardwareBuffer.close()
                    if (bmp == null) {
                        out.set(JSONObject().put("ok", false).put("error", "failed to decode screenshot"))
                    } else {
                        val soft = bmp.copy(Bitmap.Config.ARGB_8888, false)
                        bmp.recycle()
                        val scaled = if (soft.width > 720) {
                            val h = (soft.height * 720L / soft.width).toInt().coerceAtLeast(1)
                            Bitmap.createScaledBitmap(soft, 720, h, true).also { soft.recycle() }
                        } else soft
                        val baos = ByteArrayOutputStream()
                        scaled.compress(Bitmap.CompressFormat.JPEG, 75, baos)
                        val bytes = baos.toByteArray()
                        val w = scaled.width; val h = scaled.height
                        scaled.recycle()
                        out.set(JSONObject()
                            .put("ok", true)
                            .put("mime_type", "image/jpeg")
                            .put("width", w)
                            .put("height", h)
                            .put("bytes", bytes.size)
                            .put("base64", Base64.encodeToString(bytes, Base64.NO_WRAP)))
                    }
                } catch (e: Exception) {
                    out.set(JSONObject().put("ok", false).put("error", e.message ?: "screenshot failed"))
                } finally {
                    latch.countDown()
                }
            }

            override fun onFailure(errorCode: Int) {
                out.set(JSONObject().put("ok", false).put("error", "takeScreenshot failed (code $errorCode)"))
                latch.countDown()
            }
        })
        latch.await(10, TimeUnit.SECONDS)
        return out.get() ?: JSONObject().put("ok", false).put("error", "screenshot timed out")
    }

    fun tap(x: Float, y: Float): JSONObject {
        val path = Path().apply { moveTo(x, y) }
        val stroke = GestureDescription.StrokeDescription(path, 0, 50)
        return runGesture(GestureDescription.Builder().addStroke(stroke).build(), "tap ($x, $y)")
    }

    fun swipe(x1: Float, y1: Float, x2: Float, y2: Float, durationMs: Long): JSONObject {
        val path = Path().apply { moveTo(x1, y1); lineTo(x2, y2) }
        val stroke = GestureDescription.StrokeDescription(path, 0, durationMs.coerceIn(50, 3000))
        return runGesture(GestureDescription.Builder().addStroke(stroke).build(), "swipe")
    }

    private fun runGesture(g: GestureDescription, label: String): JSONObject {
        val latch = CountDownLatch(1)
        val ok = AtomicReference(false)
        val dispatched = dispatchGesture(g, object : GestureResultCallback() {
            override fun onCompleted(gestureDescription: GestureDescription?) { ok.set(true); latch.countDown() }
            override fun onCancelled(gestureDescription: GestureDescription?) { ok.set(false); latch.countDown() }
        }, null)
        if (!dispatched) return JSONObject().put("ok", false).put("error", "$label could not be dispatched")
        latch.await(5, TimeUnit.SECONDS)
        return JSONObject().put("ok", ok.get()).put("action", label)
    }

    fun clickText(query: String, exact: Boolean): JSONObject {
        val root = rootInActiveWindow ?: return JSONObject().put("ok", false).put("error", "no active window")
        val target = findTextNode(root, query, exact)
            ?: return JSONObject().put("ok", false).put("error", "no node matching '$query'")
        var clickable: AccessibilityNodeInfo? = target
        while (clickable != null && !clickable.isClickable) clickable = clickable.parent
        if (clickable != null && clickable.performAction(AccessibilityNodeInfo.ACTION_CLICK)) {
            return JSONObject().put("ok", true).put("matched", target.text?.toString() ?: target.contentDescription?.toString() ?: query).put("method", "action_click")
        }
        val r = Rect()
        target.getBoundsInScreen(r)
        val tapped = tap(r.exactCenterX(), r.exactCenterY())
        return tapped.put("matched", target.text?.toString() ?: query).put("method", "tap_bounds")
    }

    private fun findTextNode(node: AccessibilityNodeInfo, query: String, exact: Boolean): AccessibilityNodeInfo? {
        val t = node.text?.toString() ?: ""
        val d = node.contentDescription?.toString() ?: ""
        val hit = if (exact) t.equals(query, ignoreCase = true) || d.equals(query, ignoreCase = true)
        else t.contains(query, ignoreCase = true) || d.contains(query, ignoreCase = true)
        if (hit) return node
        for (i in 0 until node.childCount) {
            val c = node.getChild(i) ?: continue
            findTextNode(c, query, exact)?.let { return it }
        }
        return null
    }

    fun typeText(text: String, submit: Boolean): JSONObject {
        val root = rootInActiveWindow ?: return JSONObject().put("ok", false).put("error", "no active window")
        val target = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT) ?: findEditable(root)
            ?: return JSONObject().put("ok", false).put("error", "no focused or editable text field")
        val args = Bundle().apply { putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text) }
        val set = target.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)
        var submitted = false
        if (set && submit && Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            submitted = target.performAction(AccessibilityNodeInfo.AccessibilityAction.ACTION_IME_ENTER.id)
        }
        return JSONObject().put("ok", set).put("length", text.length).put("submitted", submitted)
    }

    private fun findEditable(node: AccessibilityNodeInfo): AccessibilityNodeInfo? {
        if (node.isEditable) return node
        for (i in 0 until node.childCount) {
            val c = node.getChild(i) ?: continue
            findEditable(c)?.let { return it }
        }
        return null
    }

    fun globalAction(action: String): JSONObject {
        val code = when (action.lowercase()) {
            "back" -> GLOBAL_ACTION_BACK
            "home" -> GLOBAL_ACTION_HOME
            "recents" -> GLOBAL_ACTION_RECENTS
            "notifications" -> GLOBAL_ACTION_NOTIFICATIONS
            "quick_settings" -> GLOBAL_ACTION_QUICK_SETTINGS
            "lock_screen" -> if (Build.VERSION.SDK_INT >= 28) GLOBAL_ACTION_LOCK_SCREEN else return JSONObject().put("ok", false).put("error", "requires Android 9+")
            "take_screenshot" -> if (Build.VERSION.SDK_INT >= 28) GLOBAL_ACTION_TAKE_SCREENSHOT else return JSONObject().put("ok", false).put("error", "requires Android 9+")
            else -> return JSONObject().put("ok", false).put("error", "unknown action: $action (use back, home, recents, notifications, quick_settings, lock_screen, take_screenshot)")
        }
        return JSONObject().put("ok", performGlobalAction(code)).put("action", action.lowercase())
    }

    companion object {
        @Volatile var instance: AutomationAccessibilityService? = null
        fun isConnected(): Boolean = instance != null
    }
}
