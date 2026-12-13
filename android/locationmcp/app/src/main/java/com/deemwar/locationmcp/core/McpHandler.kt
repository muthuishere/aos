package com.deemwar.locationmcp.core

import org.json.JSONArray
import org.json.JSONObject

/**
 * MCP over JSON-RPC 2.0.
 * - Backward compatible: a location.read-only pairing with no PhoneAutomation sees only [get_location, location_status].
 * - With PhoneAutomation + CapabilityStore: enforces Emergency Pause, voice read-only guard, 3-state capability
 *   modes (OFF / ASK / AUTO), AuditLog, compact ref-based UI automation, and mobile_* progressive discovery.
 */
class McpHandler(
    private val loc: LocationService,
    private val version: String,
    private val stream: StreamControl? = null,
    private val upstream: Upstream? = null,
    private val logic: LogicBridge? = null,
    private val info: HostInfo? = null,
    private val phone: PhoneAutomation? = null,
    private val caps: CapabilityStore? = null,
    private val audit: AuditLog? = null,
    private val approval: ApprovalGate? = null,
    private val clock: () -> Long = System::currentTimeMillis,
) {
    private data class IdemEntry(val response: JSONObject, val expiresMs: Long)
    private val idemCache = LinkedHashMap<String, IdemEntry>()

    fun handle(
        body: String,
        scopes: Set<String> = setOf(PairStore.SCOPE),
        caller: String = "",
        channel: String = "local",
        voice: Boolean = false,
    ): JSONObject? {
        val req = try { JSONObject(body) } catch (e: Exception) {
            return error(JSONObject.NULL, -32700, "parse error")
        }
        val id = if (req.has("id")) req.get("id") else null
        val method = req.optString("method", "")
        if (id == null) return null // notification, e.g. notifications/initialized
        return when (method) {
            "initialize" -> {
                val asked = req.optJSONObject("params")?.optString("protocolVersion", "") ?: ""
                val v = if (asked in SUPPORTED) asked else SUPPORTED.first()
                ok(id, JSONObject()
                    .put("protocolVersion", v)
                    .put("capabilities", JSONObject()
                        .put("tools", JSONObject().put("listChanged", true))
                        .put("resources", JSONObject().put("listChanged", false)))
                    .put("serverInfo", JSONObject().put("name", "agentic-mobile-os").put("version", version))
                    .put("instructions", "Android Mobile Automation & Location MCP. Read skill://android/SKILL.md for usage rules, call mobile_status or mobile_capabilities to inspect enabled tools, and call tools directly."))
            }
            "ping" -> ok(id, JSONObject())
            "tools/list" -> ok(id, JSONObject().put("tools", allTools(scopes, channel)))
            "tools/get" -> ok(id, toolGetResult(req.optJSONObject("params") ?: JSONObject(), scopes, channel))
            "tools/call" -> call(id, req.optJSONObject("params"), scopes, caller, channel, voice)
            "resources/list", "skills/list" -> if (phone != null) ok(id, JSONObject().put("resources", skillResources())) else error(id, -32601, "method not found: $method")
            "resources/read", "skills/read" -> if (phone != null) readResource(id, req.optJSONObject("params")) else error(id, -32601, "method not found: $method")
            else -> error(id, -32601, "method not found: $method")
        }
    }

    private fun hasExtendedScopes(scopes: Set<String>): Boolean =
        phone != null && scopes.any { it != PairStore.SCOPE }

    private fun capEnabled(capId: String): Boolean = caps?.isEnabled(capId) ?: true

    private fun isRelayed(channel: String): Boolean = channel == "relay" || channel == "voice"

    private fun allTools(scopes: Set<String>, channel: String = "local"): JSONArray {
        val out = JSONArray()
        val relayed = isRelayed(channel)
        val native = nativeTools()
        for (i in 0 until native.length()) {
            val t = native.getJSONObject(i)
            val name = t.getString("name")
            if (relayed && name == "mobile_invoke") continue // Spec 009: expose real read/write tools over relay
            if (isToolVisible(name, scopes)) {
                out.put(annotateTool(t, name))
            }
        }
        val taken = HashSet<String>(allNativeNames)
        if (PairStore.AOS in scopes && capEnabled(CapabilityStore.AOS)) {
            upstream?.tools()?.let {
                for (i in 0 until it.length()) {
                    val obj = it.optJSONObject(i)
                    if (obj != null) {
                        val n = obj.optString("name", "")
                        if (n.isNotEmpty()) taken.add(n)
                        out.put(if (phone != null) annotateTool(obj, n) else obj)
                    } else {
                        out.put(it.get(i))
                    }
                }
            }
        }
        if (PairStore.LOGIC in scopes && capEnabled(CapabilityStore.LOGIC)) {
            out.put(annotateTool(hostStatusTool(), "host_status"))
            LogicTools.sanitize(logic?.tools(), taken).forEach { out.put(annotateTool(it, it.getString("name"))) }
        }
        return out
    }

    private fun annotateTool(src: JSONObject, name: String): JSONObject {
        if (phone == null) return src
        val copy = JSONObject(src.toString())
        val ann = copy.optJSONObject("annotations") ?: JSONObject()
        if (!ann.has("readOnlyHint")) ann.put("readOnlyHint", !isWriteTool(name))
        copy.put("annotations", ann)
        val meta = copy.optJSONObject("_meta") ?: JSONObject()
        if (!meta.has("com.deemwar/skills")) meta.put("com.deemwar/skills", JSONArray().put(SKILL_URI))
        copy.put("_meta", meta)
        return copy
    }

    private fun skillResources(): JSONArray = JSONArray().put(
        JSONObject()
            .put("uri", SKILL_URI)
            .put("name", "Agentic Mobile OS (Android)")
            .put("description", "Usage guide, safety rules, background vs unlocked-screen limits, and compact UI automation workflow for this Android phone.")
            .put("mimeType", "text/markdown"),
    )

    private fun readResource(id: Any, params: JSONObject?): JSONObject {
        val uri = params?.optString("uri", "")?.trim() ?: ""
        if (uri != SKILL_URI) return error(id, -32602, "unknown resource: $uri")
        return ok(id, JSONObject().put("contents", JSONArray().put(
            JSONObject()
                .put("uri", SKILL_URI)
                .put("mimeType", "text/markdown")
                .put("text", ANDROID_SKILL_MD),
        )))
    }

    private fun isToolVisible(name: String, scopes: Set<String>): Boolean {
        if (name in META_TOOLS) return hasExtendedScopes(scopes)
        val sc = scopeFor(name) ?: return false
        if (sc !in scopes) return false
        val cap = capFor(name)
        if (cap != null && !capEnabled(cap)) return false
        if (name in PHONE_ONLY_TOOLS && phone == null) return false
        return true
    }

    private fun scopeFor(tool: String): String? = when (tool) {
        "get_location", "location_status" -> PairStore.SCOPE
        "location_stream_configure", "location_stream_status", "location_stream_stop" -> PairStore.STREAM
        "host_status" -> PairStore.LOGIC
        "screen_tree", "screen_capture", "ui_tap", "ui_click_text", "ui_click_ref", "ui_type", "ui_swipe", "ui_action",
        "apps_list", "app_launch", "app_close", "app_restart", "open_url",
        "device_status", "clipboard_get", "clipboard_set", "bluetooth_status", "bluetooth_set",
        "brightness_get", "brightness_set" -> PairStore.AUTOMATION
        "notifications_list", "notifications_recent", "notifications_dismiss" -> PairStore.NOTIFICATIONS
        "sms_list", "sms_send" -> PairStore.SMS
        "contacts_search", "contacts_list" -> PairStore.CONTACTS
        "calls_list", "call_dial" -> PairStore.CALLS
        in META_TOOLS -> PairStore.SCOPE
        else -> null
    }

    private fun capFor(tool: String): String? = when (tool) {
        "get_location", "location_status" -> CapabilityStore.LOCATION
        "location_stream_configure", "location_stream_status", "location_stream_stop" -> CapabilityStore.STREAM
        "host_status" -> CapabilityStore.LOGIC
        "screen_tree", "screen_capture", "ui_tap", "ui_click_text", "ui_click_ref", "ui_type", "ui_swipe", "ui_action",
        "bluetooth_set", "app_close", "app_restart" -> CapabilityStore.SCREEN
        "apps_list", "app_launch", "open_url" -> CapabilityStore.APPS
        "brightness_get", "brightness_set" -> CapabilityStore.SETTINGS
        "device_status", "clipboard_get", "clipboard_set", "bluetooth_status" -> CapabilityStore.DEVICE
        "notifications_list", "notifications_recent", "notifications_dismiss" -> CapabilityStore.NOTIFICATIONS
        "sms_list", "sms_send" -> CapabilityStore.SMS
        "contacts_search", "contacts_list" -> CapabilityStore.CONTACTS
        "calls_list", "call_dial" -> CapabilityStore.CALLS
        else -> null
    }

    /**
     * Explicit read-only allowlist (fail-closed: any unknown tool defaults to WRITE = true).
     * Prevents name-guessing bypasses on tools like batch, headless_run, trash_empty, update, etc.
     */
    private fun isWriteTool(name: String): Boolean {
        if (name in READ_ONLY_NATIVE_TOOLS) return false
        if (name in allNativeNames) return true
        // For forwarded AOS tools and WASM logic tools: allow only if explicitly annotated readOnlyHint=true
        // or in the curated READ_ONLY_AOS_TOOLS allowlist. Everything else defaults to WRITE.
        if (name in READ_ONLY_AOS_TOOLS) return false
        val listed = if (name.startsWith("logic_")) logic?.tools() else upstream?.tools()
        if (listed != null) {
            for (i in 0 until listed.length()) {
                val t = listed.optJSONObject(i) ?: continue
                if (t.optString("name") == name) {
                    val ann = t.optJSONObject("annotations")
                    return !(ann != null && ann.optBoolean("readOnlyHint", false))
                }
            }
        }
        return true
    }

    private fun call(
        id: Any,
        params: JSONObject?,
        scopes: Set<String>,
        caller: String,
        channel: String,
        voice: Boolean,
    ): JSONObject {
        val started = System.currentTimeMillis()
        val name = params?.optString("name", "") ?: ""
        val args = params?.optJSONObject("arguments") ?: JSONObject()

        fun log(cap: String, outcome: String, detail: String = "") {
            audit?.record(name, cap, caller, channel, outcome, System.currentTimeMillis() - started, detail)
        }

        // Spec 007: honor _meta["com.deemwar/idempotencyKey"] (or params.idempotency_key) to prevent duplicate execution on retries
        val idemKey = params?.optJSONObject("_meta")?.optString("com.deemwar/idempotencyKey", "")?.ifBlank { null }
            ?: params?.optString("idempotency_key", "")?.ifBlank { null }
        if (idemKey != null) {
            lookupIdem(idemKey)?.let { cached ->
                return JSONObject(cached.toString()).put("id", id)
            }
        }
        fun remember(resp: JSONObject): JSONObject {
            if (idemKey != null) storeIdem(idemKey, resp)
            return resp
        }

        // Progressive discovery & control meta-tools
        if (name in META_TOOLS) {
            if (phone == null) return notRunError(id, -32602, "unknown tool: $name")
            if (name == "mobile_invoke") {
                if (isRelayed(channel)) return notRunError(id, -32602, "mobile_invoke is not exposed over relay; call the target tool directly")
                val target = args.optString("name", "")
                if (target.isBlank() || target == "mobile_invoke") return notRunError(id, -32602, "mobile_invoke requires a valid tool name")
                val targetArgs = args.optJSONObject("arguments") ?: JSONObject()
                return call(id, JSONObject().put("name", target).put("arguments", targetArgs), scopes, caller, channel, voice)
            }
            val res = when (name) {
                "mobile_status" -> phoneStatusResult(scopes)
                "mobile_capabilities" -> aosToolsResult(args, scopes, channel)
                "mobile_tool_detail" -> toolGetResult(args, scopes, channel)
                else -> return notRunError(id, -32602, "unknown tool: $name")
            }
            log("meta", "ok")
            return wrap(id, res)
        }

        val resolvedCap = capFor(name) ?: if (name.startsWith("logic_")) CapabilityStore.LOGIC else CapabilityStore.AOS

        // Emergency Pause All
        if (caps?.isPausedAll() == true) {
            log(resolvedCap, "paused")
            return notRunError(id, -32003, "all capabilities are paused on the phone (tap Resume on the phone)")
        }

        // Voice read-only guard
        if (voice && isWriteTool(name)) {
            log(resolvedCap, "voice_blocked")
            return notRunError(id, -32004, "read-only over voice: '$name' is not allowed during a voice call")
        }

        // Updatable WASM logic tools
        if (name.startsWith("logic_")) {
            if (PairStore.LOGIC !in scopes) return notRunError(id, -32602, "unknown tool: $name")
            if (!capEnabled(CapabilityStore.LOGIC)) { log(CapabilityStore.LOGIC, "blocked"); return notRunError(id, -32003, "capability 'logic' is turned off on the phone") }
            val lg = logic ?: return notRunError(id, -32002, "logic module is not available")
            if (name !in LogicTools.sanitize(lg.tools(), allNativeNames).map { it.getString("name") }) return notRunError(id, -32602, "unknown tool: $name")
            caps?.recordUse(CapabilityStore.LOGIC)
            val r = lg.call(name, args) ?: run { log(CapabilityStore.LOGIC, "error", "no answer"); return error(id, -32002, "logic module did not answer") }
            val isErr = r.has("error")
            val text = if (isErr) r.optString("error") else r.optString("text")
            val res = JSONObject().put("content", JSONArray().put(JSONObject().put("type", "text").put("text", text))).put("isError", isErr)
            if (!isErr) r.optJSONObject("data")?.let { res.put("structuredContent", it) }
            log(CapabilityStore.LOGIC, if (isErr) "error" else "ok")
            return remember(ok(id, res))
        }

        // Forwarded AOS CLI tools
        if (name !in allNativeNames) {
            if (PairStore.AOS !in scopes) return notRunError(id, -32602, "unknown tool: $name")
            val aosMode = caps?.mode(CapabilityStore.AOS) ?: CapabilityMode.AUTO
            if (aosMode == CapabilityMode.OFF) { log(CapabilityStore.AOS, "blocked"); return notRunError(id, -32003, "capability 'aos' is turned off on the phone") }
            if (aosMode == CapabilityMode.ASK && isWriteTool(name)) {
                val approved = approval?.requestApproval(name, CapabilityStore.AOS, caller, args.toString().take(80)) ?: false
                if (!approved) { log(CapabilityStore.AOS, "denied"); return notRunError(id, -32003, "action '$name' was denied or timed out on the phone") }
            }
            val up = upstream ?: return notRunError(id, -32002, "AOS is not available on this phone")
            caps?.recordUse(CapabilityStore.AOS)
            val r = up.call(params ?: JSONObject()) ?: run { log(CapabilityStore.AOS, "error", "no answer"); return error(id, -32002, "AOS did not answer") }
            log(CapabilityStore.AOS, "ok")
            return remember(JSONObject(r.toString()).put("id", id))
        }

        // Native tools
        val reqScope = scopeFor(name) ?: return notRunError(id, -32602, "unknown tool: $name")
        if (reqScope !in scopes) return notRunError(id, -32001, "this pairing does not include $name; pair again with it allowed")
        val capId = capFor(name)
        if (capId != null) {
            val mode = caps?.mode(capId) ?: CapabilityMode.AUTO
            if (mode == CapabilityMode.OFF) {
                log(capId, "blocked")
                return notRunError(id, -32003, "capability '$capId' is turned off on the phone (enable it in the Capabilities screen)")
            }
            if (mode == CapabilityMode.ASK && isWriteTool(name)) {
                val summary = summarizeArgs(name, args)
                val approved = approval?.requestApproval(name, capId, caller, summary) ?: false
                if (!approved) {
                    log(capId, "denied", summary)
                    return notRunError(id, -32003, "action '$name' was denied or timed out on the phone")
                }
            }
            caps?.recordUse(capId)
        }

        val result: JSONObject = when (name) {
            "location_stream_configure" -> {
                val s = stream ?: return notRunError(id, -32002, "location updates are not available")
                val url = args.optString("url", "")
                UrlPolicy.check(url)?.let { return notRunError(id, -32602, it) }
                val iv = args.optInt("interval_seconds", 30)
                if (iv !in StreamConfig.MIN_INTERVAL_S..StreamConfig.MAX_INTERVAL_S) return notRunError(id, -32602, "interval_seconds must be ${StreamConfig.MIN_INTERVAL_S}..${StreamConfig.MAX_INTERVAL_S}")
                val dist = args.optDouble("min_distance_m", 0.0).toFloat()
                if (dist < 0f || dist > 100_000f) return notRunError(id, -32602, "min_distance_m must be 0..100000")
                s.configure(StreamConfig(url, args.optString("bearer_token", "").ifBlank { null }, iv, dist))
            }
            "host_status" -> (info ?: return notRunError(id, -32002, "host status is not available")).status()
            "location_stream_status" -> (stream ?: return notRunError(id, -32002, "location updates are not available")).status()
            "location_stream_stop" -> (stream ?: return notRunError(id, -32002, "location updates are not available")).stop()
            "get_location" -> {
                val maxAge = args.optLong("max_age_seconds", 30).coerceIn(0, 600) * 1000
                val timeout = args.optLong("timeout_seconds", 15).coerceIn(1, 60) * 1000
                loc.get(maxAge, timeout)
            }
            "location_status" -> loc.status()
            else -> {
                val p = phone ?: return notRunError(id, -32002, "phone automation is not available")
                dispatchPhone(p, name, args) ?: return notRunError(id, -32602, "unknown tool: $name")
            }
        }
        val isErr = result.has("ok") && !result.optBoolean("ok", true)
        log(resolvedCap, if (isErr) "error" else "ok", if (isErr) result.optString("error", "") else "")
        return remember(wrap(id, result, isErr))
    }

    private fun summarizeArgs(name: String, args: JSONObject): String = when (name) {
        "sms_send" -> "to ${args.optString("to")}: ${args.optString("body").take(40)}"
        "call_dial" -> "${if (args.optBoolean("place_call", false)) "CALL" else "dial"} ${args.optString("number")}"
        "brightness_set" -> "level ${args.optInt("level", -1)}%"
        "bluetooth_set" -> if (args.optBoolean("enabled", false)) "turn ON" else "turn OFF"
        "app_close", "app_restart", "app_launch" -> args.optString("package")
        "open_url" -> args.optString("url").take(60)
        "ui_click_ref" -> "ref ${args.optString("ref")}"
        "ui_click_text" -> "'${args.optString("text").take(30)}'"
        "ui_type" -> "${args.optString("text").length} chars"
        "ui_action" -> args.optString("action")
        else -> ""
    }

    private fun dispatchPhone(p: PhoneAutomation, name: String, args: JSONObject): JSONObject? = when (name) {
        "device_status" -> p.deviceStatus()
        "clipboard_get" -> p.clipboardGet()
        "clipboard_set" -> p.clipboardSet(args.optString("text", ""))
        "apps_list" -> p.appsList(args.optString("query", "").ifBlank { null }, args.optBoolean("include_system", false))
        "app_launch" -> p.appLaunch(args.optString("package", ""))
        "open_url" -> p.openUrl(args.optString("url", ""))
        "notifications_list" -> p.notificationsList(args.optInt("limit", 25))
        "notifications_recent" -> p.notificationsRecent(args.optInt("limit", 25))
        "notifications_dismiss" -> p.notificationsDismiss(args.optString("key", ""))
        "sms_list" -> p.smsList(args.optInt("limit", 20), args.optString("query", "").ifBlank { null })
        "sms_send" -> p.smsSend(args.optString("to", ""), args.optString("body", ""))
        "contacts_search" -> p.contactsSearch(args.optString("query", ""), args.optInt("limit", 25))
        "contacts_list" -> p.contactsList(args.optInt("limit", 50))
        "screen_tree" -> p.screenTree(args.optInt("max_depth", 10), args.optBoolean("compact", true))
        "screen_capture" -> p.screenCapture()
        "ui_tap" -> p.uiTap(args.optDouble("x", 0.0).toFloat(), args.optDouble("y", 0.0).toFloat())
        "ui_click_text" -> p.uiClickText(args.optString("text", ""), args.optBoolean("exact", false))
        "ui_click_ref" -> p.uiClickRef(args.optString("ref", ""))
        "ui_type" -> p.uiType(args.optString("text", ""), args.optBoolean("submit", false))
        "ui_swipe" -> p.uiSwipe(
            args.optDouble("x1", 0.0).toFloat(), args.optDouble("y1", 0.0).toFloat(),
            args.optDouble("x2", 0.0).toFloat(), args.optDouble("y2", 0.0).toFloat(),
            args.optLong("duration_ms", 300L),
        )
        "ui_action" -> p.uiAction(args.optString("action", ""))
        "brightness_get" -> p.brightnessGet()
        "brightness_set" -> p.brightnessSet(
            args.optInt("level", 50).coerceIn(0, 100),
            if (args.has("auto")) args.optBoolean("auto") else null,
        )
        "bluetooth_status" -> p.bluetoothStatus()
        "bluetooth_set" -> p.bluetoothSet(args.optBoolean("enabled", false))
        "app_close" -> p.appClose(args.optString("package", ""))
        "app_restart" -> p.appRestart(args.optString("package", ""))
        "calls_list" -> p.callsList(args.optInt("limit", 25), args.optString("query", "").ifBlank { null })
        "call_dial" -> p.callDial(args.optString("number", ""), args.optBoolean("place_call", false))
        else -> null
    }

    private fun phoneStatusResult(scopes: Set<String>): JSONObject {
        val osPerms = phone?.osPermissions() ?: JSONObject()
        val out = JSONObject()
            .put("online", true)
            .put("paused_all", caps?.isPausedAll() ?: false)
            .put("version", version)
            .put("granted_scopes", JSONArray(scopes.sorted()))
            .put("capabilities", caps?.snapshot(osPerms) ?: JSONArray())
        phone?.deviceStatus()?.let { out.put("device", it) }
        info?.status()?.let { out.put("host", it) }
        return out
    }

    private fun aosToolsResult(args: JSONObject, scopes: Set<String>, channel: String = "local"): JSONObject {
        val groupFilter = args.optString("group", "").trim().lowercase()
        val query = args.optString("query", "").trim().lowercase()
        val all = allTools(scopes, channel)
        val groups = LinkedHashMap<String, JSONArray>()
        var total = 0
        for (i in 0 until all.length()) {
            val t = all.getJSONObject(i)
            val name = t.getString("name")
            val desc = t.optString("description", "")
            val grp = groupFor(name)
            if (groupFilter.isNotEmpty() && grp != groupFilter) continue
            if (query.isNotEmpty() && !name.lowercase().contains(query) && !desc.lowercase().contains(query)) continue
            val arr = groups.getOrPut(grp) { JSONArray() }
            arr.put(JSONObject().put("name", name).put("read_only", !isWriteTool(name)).put("summary", desc.take(120)))
            total++
        }
        val groupObj = JSONObject()
        for ((k, v) in groups) groupObj.put(k, v)
        return JSONObject()
            .put("total", total)
            .put("paused_all", caps?.isPausedAll() ?: false)
            .put("groups", groupObj)
            .put("hint", if (isRelayed(channel)) "Call mobile_tool_detail with {name} for full inputSchema, then call the tool directly." else "Call mobile_tool_detail with {name} for full inputSchema and usage, then mobile_invoke with {name, arguments}.")
    }

    private fun toolGetResult(args: JSONObject, scopes: Set<String>, channel: String = "local"): JSONObject {
        val wanted = args.optString("name", "").trim()
        if (wanted.isEmpty()) return JSONObject().put("ok", false).put("error", "name is required")
        val all = allTools(scopes, channel)
        for (i in 0 until all.length()) {
            val t = all.getJSONObject(i)
            if (t.getString("name") == wanted) {
                val cap = capFor(wanted)
                return JSONObject()
                    .put("ok", true)
                    .put("name", wanted)
                    .put("group", groupFor(wanted))
                    .put("capability", cap ?: if (wanted.startsWith("logic_")) "logic" else "aos")
                    .put("callable", caps?.isPausedAll() != true)
                    .put("write_tool", isWriteTool(wanted))
                    .put("description", t.optString("description", ""))
                    .put("inputSchema", t.optJSONObject("inputSchema") ?: JSONObject())
                    .put("how_to", "Call tools/call with name='$wanted' (or mobile_invoke with {name:'$wanted', arguments:{...}}).")
            }
        }
        return JSONObject().put("ok", false).put("error", "tool '$wanted' is not available (unknown, not in pairing scope, or capability turned off on the phone)")
    }

    private fun groupFor(name: String): String = when {
        name in META_TOOLS -> "meta"
        name.startsWith("logic_") || name == "host_status" -> "logic"
        name in setOf("get_location", "location_status") -> "location"
        name.startsWith("location_stream_") -> "stream"
        name.startsWith("screen_") || name.startsWith("ui_") -> "screen"
        name in setOf("apps_list", "app_launch", "app_close", "app_restart", "open_url") -> "apps"
        name.startsWith("brightness_") -> "settings"
        name.startsWith("calls_") || name == "call_dial" -> "calls"
        name.startsWith("notifications_") -> "notifications"
        name.startsWith("sms_") -> "sms"
        name.startsWith("contacts_") -> "contacts"
        name in setOf("device_status", "clipboard_get", "clipboard_set", "bluetooth_status", "bluetooth_set") -> "device"
        else -> "aos"
    }

    private fun wrap(id: Any, result: JSONObject, isErr: Boolean = false) = ok(id, JSONObject()
        .put("content", JSONArray().put(JSONObject().put("type", "text").put("text", result.toString())))
        .put("structuredContent", result)
        .put("isError", isErr))

    private fun hostStatusTool() = tool("host_status",
        "Versions of the app (APK), the UI bundle and the logic module that are running, and the update state. No coordinates.")

    private fun nativeTools() = JSONArray()
        .put(tool("get_location",
            "Get the phone's current precise GPS position (latitude, longitude, accuracy in metres, timestamp, permission status). " +
                "Asks the phone for one fix now; the phone does not track continuously. status is ok, approximate, stale, permission_denied, location_disabled or no_fix.",
            JSONObject()
                .put("max_age_seconds", JSONObject().put("type", "integer").put("description", "Accept a cached fix this fresh. Default 30, 0 forces a new fix.").put("minimum", 0).put("maximum", 600))
                .put("timeout_seconds", JSONObject().put("type", "integer").put("description", "How long to wait for a new fix. Default 15.").put("minimum", 1).put("maximum", 60))))
        .put(tool("location_stream_configure",
            "Set where the phone should deliver location events (webhook) and how often. This does NOT start anything: delivery starts only when the person taps Start on the phone and confirms. url must be https, or http on a private/VPN address. bearer_token is sent as Authorization: Bearer.",
            JSONObject()
                .put("url", JSONObject().put("type", "string"))
                .put("bearer_token", JSONObject().put("type", "string"))
                .put("interval_seconds", JSONObject().put("type", "integer").put("minimum", 5).put("maximum", 3600).put("description", "Minimum seconds between events. Default 30."))
                .put("min_distance_m", JSONObject().put("type", "number").put("minimum", 0).put("description", "Minimum metres moved between events. Default 0 (time only).")),
            listOf("url")))
        .put(tool("location_stream_status", "State of location delivery: off, running or auth_failed, destination host, interval, counts delivered, failed and dropped, queue length, last error. Never returns the token or coordinates."))
        .put(tool("location_stream_stop", "Stop location delivery now and clear anything queued."))
        .put(tool("location_status", "Permission and location-services state, network state and age of the last cached fix. Does not return coordinates and does not wake the GPS."))
        .put(tool("mobile_status", "Mobile device online status, pause state, battery, network, permissions, versions, and all capabilities (OS granted + OFF/Ask/Auto mode)."))
        .put(tool("mobile_capabilities", "List enabled mobile capability groups and short tool summaries. Filter by group (location, screen, apps, notifications, sms, contacts, device, aos, logic) or keyword query.",
            JSONObject()
                .put("group", JSONObject().put("type", "string").put("description", "Optional capability group filter."))
                .put("query", JSONObject().put("type", "string").put("description", "Optional keyword filter."))))
        .put(tool("mobile_tool_detail", "Get full description, inputSchema, and usage instructions for a specific mobile tool by name.",
            JSONObject().put("name", JSONObject().put("type", "string")), listOf("name")))
        .put(tool("mobile_invoke", "Invoke any enabled mobile tool on the phone by name and arguments (subject to pairing scopes and Capabilities screen toggles).",
            JSONObject()
                .put("name", JSONObject().put("type", "string"))
                .put("arguments", JSONObject().put("type", "object")), listOf("name")))
        .put(tool("device_status", "Battery percentage, charging state, network type, screen on/off, ringer mode, Android version, model, uptime, and service health."))
        .put(tool("clipboard_get", "Read the current plain-text clipboard contents (Android restricts background clipboard reads on Android 10+)."))
        .put(tool("clipboard_set", "Copy plain text to the phone clipboard.",
            JSONObject().put("text", JSONObject().put("type", "string")), listOf("text")))
        .put(tool("apps_list", "List installed launchable apps on the phone (package name and label). Optional search query and include_system flag.",
            JSONObject()
                .put("query", JSONObject().put("type", "string"))
                .put("include_system", JSONObject().put("type", "boolean"))))
        .put(tool("app_launch", "Launch an installed app by its Android package name (e.g. com.android.chrome).",
            JSONObject().put("package", JSONObject().put("type", "string")), listOf("package")))
        .put(tool("open_url", "Open an http://, https://, tel:, or mailto: URL on the phone (opens the browser or matching app).",
            JSONObject().put("url", JSONObject().put("type", "string")), listOf("url")))
        .put(tool("notifications_list", "List currently active status-bar notifications (package, title, text, timestamp, key).",
            JSONObject().put("limit", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 100))))
        .put(tool("notifications_recent", "Read the ring buffer of recent notifications (including dismissed ones — useful for OTPs and alerts).",
            JSONObject().put("limit", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 100))))
        .put(tool("notifications_dismiss", "Dismiss an active notification by its key (from notifications_list).",
            JSONObject().put("key", JSONObject().put("type", "string")), listOf("key")))
        .put(tool("sms_list", "Read recent incoming SMS messages from the phone inbox. Optional query filters by sender or body.",
            JSONObject()
                .put("limit", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 100))
                .put("query", JSONObject().put("type", "string"))))
        .put(tool("sms_send", "Send an SMS message to a phone number (rate-limited to 10 per 5 minutes).",
            JSONObject()
                .put("to", JSONObject().put("type", "string").put("description", "Recipient phone number."))
                .put("body", JSONObject().put("type", "string").put("description", "SMS message text.")), listOf("to", "body")))
        .put(tool("contacts_search", "Search phone contacts by name or phone number.",
            JSONObject()
                .put("query", JSONObject().put("type", "string"))
                .put("limit", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 200)), listOf("query")))
        .put(tool("contacts_list", "List phone contacts (name and number).",
            JSONObject().put("limit", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 200))))
        .put(tool("screen_tree", "Dump the current screen UI elements. Default compact=true prunes empty layout wrappers and assigns short refs (e1, e2, ...) for ui_click_ref.",
            JSONObject()
                .put("max_depth", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 20))
                .put("compact", JSONObject().put("type", "boolean").put("description", "Default true: flat interactive/text list with refs e1, e2..."))))
        .put(tool("screen_capture", "Take a JPEG screenshot of the current screen via AccessibilityService (Android 11+, scaled to max 720px wide, returned as base64)."))
        .put(tool("ui_tap", "Tap on the screen at pixel coordinates (x, y).",
            JSONObject()
                .put("x", JSONObject().put("type", "number"))
                .put("y", JSONObject().put("type", "number")), listOf("x", "y")))
        .put(tool("ui_click_text", "Find a UI element matching text/content-description and click it (or tap its center).",
            JSONObject()
                .put("text", JSONObject().put("type", "string"))
                .put("exact", JSONObject().put("type", "boolean")), listOf("text")))
        .put(tool("ui_click_ref", "Click an element by its short ref (e.g. 'e4') returned by screen_tree(compact=true).",
            JSONObject().put("ref", JSONObject().put("type", "string")), listOf("ref")))
        .put(tool("ui_type", "Type text into the currently focused (or first editable) input field on screen.",
            JSONObject()
                .put("text", JSONObject().put("type", "string"))
                .put("submit", JSONObject().put("type", "boolean")), listOf("text")))
        .put(tool("ui_swipe", "Swipe from (x1, y1) to (x2, y2) over duration_ms milliseconds.",
            JSONObject()
                .put("x1", JSONObject().put("type", "number"))
                .put("y1", JSONObject().put("type", "number"))
                .put("x2", JSONObject().put("type", "number"))
                .put("y2", JSONObject().put("type", "number"))
                .put("duration_ms", JSONObject().put("type", "integer")), listOf("x1", "y1", "x2", "y2")))
        .put(tool("ui_action", "Perform a global Android navigation action: back, home, recents, notifications, quick_settings, lock_screen, take_screenshot.",
            JSONObject().put("action", JSONObject().put("type", "string")), listOf("action")))
        .put(tool("brightness_get", "Read current screen brightness (0..100 percent and raw setting), auto-brightness mode, and whether Modify System Settings is granted. Works with screen off/locked."))
        .put(tool("brightness_set", "Set screen brightness (0..100 percent) and optional auto-brightness mode in the background using Modify System Settings (no ADB, works with screen off/locked).",
            JSONObject()
                .put("level", JSONObject().put("type", "integer").put("minimum", 0).put("maximum", 100).put("description", "Brightness percentage 0..100."))
                .put("auto", JSONObject().put("type", "boolean").put("description", "Optional: true for adaptive brightness, false for manual."))))
        .put(tool("bluetooth_status", "Read whether Bluetooth is currently enabled on the phone. Works in the background with screen off/locked."))
        .put(tool("bluetooth_set", "Toggle Bluetooth ON or OFF using Android Settings via Accessibility (no ADB). Requires an unlocked screen on Android 13+; returns device_locked honestly if locked.",
            JSONObject().put("enabled", JSONObject().put("type", "boolean")), listOf("enabled")))
        .put(tool("app_close", "Force-stop an installed app by opening its Android App Info screen and tapping Force Stop via Accessibility (no ADB). Requires an unlocked screen.",
            JSONObject().put("package", JSONObject().put("type", "string")), listOf("package")))
        .put(tool("app_restart", "Force-stop an app via App Info + Accessibility and then relaunch it (no ADB). Requires an unlocked screen.",
            JSONObject().put("package", JSONObject().put("type", "string")), listOf("package")))
        .put(tool("calls_list", "Read recent call log history (number, name, type incoming/outgoing/missed, timestamp, duration). Works in the background with screen off/locked (requires READ_CALL_LOG).",
            JSONObject()
                .put("limit", JSONObject().put("type", "integer").put("minimum", 1).put("maximum", 100))
                .put("query", JSONObject().put("type", "string"))))
        .put(tool("call_dial", "Open the phone dialer with a number (place_call=false, default) or place an actual call (place_call=true, requires CALL_PHONE and explicit phone approval in Ask mode; blocked over voice).",
            JSONObject()
                .put("number", JSONObject().put("type", "string"))
                .put("place_call", JSONObject().put("type", "boolean").put("description", "Default false (opens dialer safely). Set true only when explicitly placing a call.")), listOf("number")))

    private fun tool(name: String, desc: String, props: JSONObject = JSONObject(), required: List<String> = emptyList()): JSONObject {
        val schema = JSONObject().put("type", "object").put("properties", props)
        if (required.isNotEmpty()) schema.put("required", JSONArray(required))
        return JSONObject().put("name", name).put("description", desc).put("inputSchema", schema)
    }

    private fun lookupIdem(key: String): JSONObject? = synchronized(idemCache) {
        val now = clock()
        val entry = idemCache[key] ?: return null
        if (entry.expiresMs < now) {
            idemCache.remove(key)
            return null
        }
        entry.response
    }

    private fun storeIdem(key: String, response: JSONObject) = synchronized(idemCache) {
        val now = clock()
        val it = idemCache.entries.iterator()
        while (it.hasNext()) {
            if (it.next().value.expiresMs < now) it.remove()
        }
        while (idemCache.size >= MAX_IDEM_ENTRIES) {
            val firstKey = idemCache.keys.firstOrNull() ?: break
            idemCache.remove(firstKey)
        }
        idemCache[key] = IdemEntry(JSONObject(response.toString()), now + IDEM_TTL_MS)
    }

    private fun ok(id: Any, r: JSONObject) = JSONObject().put("jsonrpc", "2.0").put("id", id).put("result", r)
    private fun error(id: Any?, code: Int, msg: String) = JSONObject().put("jsonrpc", "2.0")
        .put("id", id ?: JSONObject.NULL).put("error", JSONObject().put("code", code).put("message", msg))
    private fun notRunError(id: Any?, code: Int, msg: String) = JSONObject().put("jsonrpc", "2.0")
        .put("id", id ?: JSONObject.NULL)
        .put("error", JSONObject().put("code", code).put("message", msg).put("data", JSONObject().put("notRun", true)))

    companion object {
        const val SKILL_URI = "skill://android/SKILL.md"
        private const val MAX_IDEM_ENTRIES = 256
        private const val IDEM_TTL_MS = 15 * 60 * 1000L
        private val ANDROID_SKILL_MD = """
            # Agentic Mobile OS (Android)

            On-device Android MCP server gated by the phone's Capabilities screen (`OFF` / `Ask` / `Auto`) and Emergency Pause.

            ## Background vs Unlocked Screen
            - **Works with screen off & PIN-locked:** `mobile_status`, `mobile_capabilities`, `get_location`, `location_status`, `brightness_get`, `brightness_set` (with Modify System Settings), `bluetooth_status`, `device_status`, `notifications_list`, `notifications_recent`, `sms_list`, `sms_send`, `contacts_search`, `contacts_list`, `calls_list`, `call_dial`, and AOS CLI tools.
            - **Requires unlocked screen:** `screen_tree`, `screen_capture`, `ui_*`, `bluetooth_set`, `app_close`, `app_restart`. Tools honestly return `reason: "device_locked"` when locked.

            ## UI Automation Workflow
            1. Call `screen_tree` (default `compact: true`) to get interactive elements with short refs (`e1`, `e2`, ...).
            2. Click via `ui_click_ref({ref: "e4"})` or `ui_click_text({text: "...", exact: true})`.
            3. Type via `ui_type({text: "...", submit: true})`.

            ## Safety, Retries & Voice
            - Capabilities in **Ask** mode pop a native Approve/Deny notification on the phone (30s timeout).
            - Over voice (`voice: true`), all write tools are blocked (`-32004`).
            - Every pre-run refusal includes `data: {notRun: true}` so callers know the action did not execute.
            - Pass `_meta["com.deemwar/idempotencyKey"]` on write calls so retries never double-execute.
        """.trimIndent()
        val SUPPORTED = listOf("2025-06-18", "2025-03-26", "2024-11-05")
        val META_TOOLS = setOf("mobile_status", "mobile_capabilities", "mobile_tool_detail", "mobile_invoke")
        val READ_ONLY_NATIVE_TOOLS = setOf(
            "get_location", "location_status", "location_stream_status", "host_status",
            "mobile_status", "mobile_capabilities", "mobile_tool_detail",
            "device_status", "clipboard_get",
            "brightness_get", "bluetooth_status",
            "apps_list",
            "notifications_list", "notifications_recent",
            "sms_list",
            "contacts_search", "contacts_list",
            "calls_list",
            "screen_tree", "screen_capture",
        )
        val READ_ONLY_AOS_TOOLS = setOf(
            "system_info", "system_load", "system_memory", "system_uptime",
            "file_read", "file_list", "file_stat", "file_search", "file_recent",
            "disk_usage", "disk_mounts", "disk_largest",
            "network_status", "network_ip", "network_ports", "network_wifi",
            "process_list", "process_find",
            "doctor", "commands", "version", "obs_status", "font_list", "adapters_list", "skill_list", "ocr_status",
        )
        val PHONE_ONLY_TOOLS = setOf(
            "device_status", "clipboard_get", "clipboard_set",
            "brightness_get", "brightness_set",
            "bluetooth_status", "bluetooth_set",
            "apps_list", "app_launch", "app_close", "app_restart", "open_url",
            "notifications_list", "notifications_recent", "notifications_dismiss",
            "sms_list", "sms_send",
            "contacts_search", "contacts_list",
            "calls_list", "call_dial",
            "screen_tree", "screen_capture", "ui_tap", "ui_click_text", "ui_click_ref", "ui_type", "ui_swipe", "ui_action",
        )
        private val CORE_NATIVE_NAMES = setOf(
            "get_location", "location_status",
            "location_stream_configure", "location_stream_status", "location_stream_stop",
            "host_status",
        )
        val allNativeNames = CORE_NATIVE_NAMES + META_TOOLS + PHONE_ONLY_TOOLS
    }
}
