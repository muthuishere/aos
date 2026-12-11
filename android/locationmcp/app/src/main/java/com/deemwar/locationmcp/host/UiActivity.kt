package com.deemwar.locationmcp.host

import android.app.Activity
import android.content.Intent
import android.graphics.Color
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.util.Log
import android.webkit.ConsoleMessage
import android.webkit.WebChromeClient
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.view.ViewGroup
import android.widget.FrameLayout
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.webkit.WebMessageCompat
import androidx.webkit.WebViewAssetLoader
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import com.deemwar.locationmcp.MainActivity
import com.google.zxing.integration.android.IntentIntegrator
import java.io.ByteArrayInputStream
import java.io.File

/**
 * Hosts the React UI. The page is served from a virtual https origin out of the active signed bundle (or the copy built into
 * the APK), with a CSP that forbids the page from reaching any network: it can only talk to this app through the bridge, and
 * the bridge asks the person natively before anything that grants access. A bundle that never says "ready" is rolled back.
 */
class UiActivity : Activity() {
    private lateinit var web: WebView
    private lateinit var bridge: Bridge
    private val ui = Handler(Looper.getMainLooper())
    @Volatile private var ready = false
    private var readyCheck: Runnable? = null
    private var qrCallback: ((String?) -> Unit)? = null

    override fun onCreate(b: Bundle?) {
        super.onCreate(b)
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)) { openSafeMode(); return }
        WindowCompat.getInsetsController(window, window.decorView).isAppearanceLightStatusBars = false
        val root = FrameLayout(this).apply { setBackgroundColor(Color.parseColor("#0F172A")) }
        web = WebView(this).apply { setBackgroundColor(Color.parseColor("#F1F5F9")) }
        root.addView(web, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
        ViewCompat.setOnApplyWindowInsetsListener(root) { v, insets ->
            val bars = insets.getInsets(WindowInsetsCompat.Type.systemBars())
            v.setPadding(bars.left, bars.top, bars.right, bars.bottom)
            insets
        }
        setContentView(root)
        web.settings.apply {
            javaScriptEnabled = true; domStorageEnabled = false; allowFileAccess = false; allowContentAccess = false
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW; cacheMode = WebSettings.LOAD_NO_CACHE
            setSupportMultipleWindows(false); javaScriptCanOpenWindowsAutomatically = false
        }
        val loader = WebViewAssetLoader.Builder().setDomain(HOST).addPathHandler("/ui/", UiPathHandler()).build()
        web.webViewClient = object : WebViewClient() {
            override fun shouldInterceptRequest(v: WebView, r: WebResourceRequest): WebResourceResponse? = loader.shouldInterceptRequest(r.url)
                ?: WebResourceResponse("text/plain", "utf-8", 403, "Blocked", emptyMap(), ByteArrayInputStream(ByteArray(0)))
            override fun shouldOverrideUrlLoading(v: WebView, r: WebResourceRequest) = r.url.host != HOST // never navigate away
        }
        if (com.deemwar.locationmcp.BuildConfig.DEBUG) { // debug builds only: page errors to logcat, never in a release build
            WebView.setWebContentsDebuggingEnabled(true)
            web.webChromeClient = object : WebChromeClient() {
                override fun onConsoleMessage(m: ConsoleMessage): Boolean { Log.d("UiConsole", "${m.messageLevel()} ${m.message()} (${m.sourceId()}:${m.lineNumber()})"); return true }
            }
        }
        bridge = Bridge(this)
        WebViewCompat.addWebMessageListener(web, "deemwarHost", setOf("https://$HOST")) { _, msg: WebMessageCompat, origin, isMain, reply ->
            if (isMain && origin.toString() == "https://$HOST") msg.data?.let { bridge.handle(it) { out -> reply.postMessage(out) } }
        }
        load()
        handleIntent(intent)
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIntent(intent)
    }

    private fun handleIntent(i: Intent?) {
        val data = i?.dataString ?: return
        if (data.startsWith("deemwar-mcp://", ignoreCase = true) && ::bridge.isInitialized) {
            bridge.handleDeepLink(data)
        }
    }

    fun launchQrScanner(onResult: (String?) -> Unit) = runOnUiThread {
        qrCallback = onResult
        IntentIntegrator(this).apply {
            setDesiredBarcodeFormats(IntentIntegrator.QR_CODE)
            setPrompt("Scan QR from MCP Store Console or 'dmcp aos connect'")
            setBeepEnabled(false)
            setOrientationLocked(false)
            initiateScan()
        }
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        val res = IntentIntegrator.parseActivityResult(requestCode, resultCode, data)
        if (res != null) {
            val cb = qrCallback
            qrCallback = null
            cb?.invoke(res.contents)
            return
        }
        super.onActivityResult(requestCode, resultCode, data)
    }

    fun load() {
        ready = false
        web.loadUrl("https://$HOST/ui/index.html")
        readyCheck?.let { ui.removeCallbacks(it) }
        if (Updates.get(this).updater.activeUiDir() != null) { // a downloaded bundle must prove itself
            readyCheck = Runnable {
                if (!ready) {
                    Updates.get(this).updater.reportBad("ui")
                    web.loadUrl("https://$HOST/ui/index.html") // previous bundle, or the built-in one
                    ready = true
                }
            }
            ui.postDelayed(readyCheck!!, READY_TIMEOUT_MS)
        }
    }

    fun markReady() { ready = true; readyCheck?.let { ui.removeCallbacks(it) } }
    fun reload() = runOnUiThread { load() }
    fun openSafeMode() { startActivity(Intent(this, MainActivity::class.java)); if (!::web.isInitialized) finish() }

    override fun onRequestPermissionsResult(rc: Int, p: Array<out String>, r: IntArray) { if (::bridge.isInitialized) bridge.permissionResult() }
    override fun onDestroy() { readyCheck?.let { ui.removeCallbacks(it) }; if (::web.isInitialized) web.destroy(); super.onDestroy() }

    /** Serves the active downloaded bundle, else the built-in one. Paths are resolved inside the bundle only. */
    private inner class UiPathHandler : WebViewAssetLoader.PathHandler {
        override fun handle(path: String): WebResourceResponse? {
            val rel = path.ifEmpty { "index.html" }.trimStart('/')
            if (rel.contains("..") || rel.contains("\\")) return null
            val dir = Updates.get(this@UiActivity).updater.activeUiDir()
            val stream = try {
                if (dir != null) { val f = File(dir, rel).canonicalFile; if (!f.path.startsWith(dir.canonicalPath + File.separator) || !f.isFile) return null; f.inputStream() }
                else assets.open("ui-baseline/$rel")
            } catch (e: Exception) { return null }
            val mime = when (rel.substringAfterLast('.', "")) { "html" -> "text/html"; "js" -> "text/javascript"; "css" -> "text/css"; "json" -> "application/json"; "svg" -> "image/svg+xml"; "png" -> "image/png"; "woff2" -> "font/woff2"; else -> "application/octet-stream" }
            return WebResourceResponse(mime, "utf-8", 200, "OK", mapOf(
                "Content-Security-Policy" to "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; font-src 'self'; connect-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
                "X-Content-Type-Options" to "nosniff", "Cache-Control" to "no-store"), stream)
        }
    }

    companion object { const val HOST = "appassets.androidplatform.net"; const val READY_TIMEOUT_MS = 10_000L }
}
