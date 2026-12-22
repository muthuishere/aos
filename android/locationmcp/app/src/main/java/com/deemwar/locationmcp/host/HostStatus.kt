package com.deemwar.locationmcp.host

import android.content.Context
import com.deemwar.locationmcp.BuildConfig
import com.deemwar.locationmcp.core.HostInfo
import org.json.JSONObject
import java.io.File

/** What is running, for the host_status tool and the UI. No coordinates. */
class HostStatus(private val app: Context) : HostInfo {
    override fun status(): JSONObject {
        val u = Updates.get(app)
        val pi = app.packageManager.getPackageInfo(app.packageName, 0)
        val uiDir = u.updater.activeUiDir()
        val uiMeta = try { JSONObject((if (uiDir != null) File(uiDir, "bundle.json").readText() else app.assets.open("ui-baseline/bundle.json").bufferedReader().readText())) } catch (e: Exception) { JSONObject() }
        val lg = LogicRuntime.get(app)
        return JSONObject()
            .put("apk", JSONObject().put("package", app.packageName).put("version_name", pi.versionName).put("version_code", if (android.os.Build.VERSION.SDK_INT >= 28) pi.longVersionCode else @Suppress("DEPRECATION") pi.versionCode.toLong()))
            .put("host_api", BuildConfig.HOST_API)
            .put("ui", JSONObject().put("code", u.updater.currentCode("ui")).put("version", uiMeta.optString("version")).put("source", if (uiDir != null) "downloaded" else "built-in"))
            .put("logic", lg.info().put("source", if (u.updater.activeLogicWasm() != null) "downloaded" else "built-in").put("available", lg.available()))
            .put("updater", u.updater.summary().put("channel", BuildConfig.UPDATE_BASE_URL))
    }
}
