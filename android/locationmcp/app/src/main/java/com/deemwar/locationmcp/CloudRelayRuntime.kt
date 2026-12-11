package com.deemwar.locationmcp

import android.content.Context
import android.os.Build
import com.deemwar.locationmcp.core.CapabilityStore
import com.deemwar.locationmcp.core.LocationService
import com.deemwar.locationmcp.core.McpHandler
import com.deemwar.locationmcp.core.PairStore
import com.deemwar.locationmcp.core.RelayClient
import com.deemwar.locationmcp.core.RelayConfig
import com.deemwar.locationmcp.core.RelayPairUri
import org.json.JSONArray
import org.json.JSONObject

/**
 * Process-wide Cloud Relay manager (007-relayed-mcp.md).
 * Runs inside ShareService's foreground lifecycle so Android Doze won't kill the 25s long-poll,
 * and dispatches incoming MCP calls directly to the active McpHandler with the phone's enabled capabilities.
 */
object CloudRelayRuntime {
    @Volatile private var client: RelayClient? = null
    @Volatile private var activeHandler: McpHandler? = null

    fun attachHandler(h: McpHandler?) {
        activeHandler = h
    }

    fun get(c: Context): RelayClient = client ?: synchronized(this) {
        client ?: buildClient(c.applicationContext).also { client = it }
    }

    private fun buildClient(app: Context): RelayClient {
        val deviceName = "${Build.MANUFACTURER}-${Build.MODEL}".lowercase().replace(Regex("[^a-z0-9-]"), "-").take(40)
        return RelayClient(
            store = Store.relay(app),
            deviceName = deviceName,
            appVersion = BuildConfig.VERSION_NAME,
            capabilitiesProvider = {
                val caps = Store.capabilities(app)
                val os = AndroidPhoneAutomation(app).osPermissions()
                val snap = caps.snapshot(os)
                val activeGroups = JSONArray()
                for (i in 0 until snap.length()) {
                    val item = snap.getJSONObject(i)
                    if (item.optBoolean("active", false)) activeGroups.put(item.getString("id"))
                }
                JSONObject().put("groups", activeGroups).put("active_count", activeGroups.length())
            },
            scopesProvider = {
                // Cloud relay exposes whatever capabilities the user currently has enabled on the phone.
                val caps = Store.capabilities(app)
                val out = LinkedHashSet<String>()
                out.add(PairStore.SCOPE)
                for (def in CapabilityStore.ALL) {
                    if (caps.isEnabled(def.id)) out.add(def.scope)
                }
                out.sorted()
            },
            mcpInvoker = { body, scopes, caller, channel, voice ->
                val h = activeHandler ?: McpHandler(
                    loc = LocationService(AndroidDevice(app)),
                    version = BuildConfig.VERSION_NAME,
                    stream = Streams.get(app),
                    logic = com.deemwar.locationmcp.host.LogicRuntime.get(app),
                    info = com.deemwar.locationmcp.host.HostStatus(app),
                    phone = AndroidPhoneAutomation(app),
                    caps = Store.capabilities(app),
                    audit = Store.audit(),
                    approval = AndroidApprovalGate(app),
                )
                h.handle(body, scopes, caller = caller, channel = channel, voice = voice)
            },
            pausedProvider = { Store.capabilities(app).isPausedAll() },
        )
    }

    fun pairAndConnect(c: Context, pair: RelayPairUri): RelayConfig {
        val cl = get(c)
        val cfg = cl.exchange(pair)
        if (!ShareService.running) {
            ShareService.start(c, minutes = 0, network = false)
        } else {
            cl.start()
        }
        return cfg
    }

    fun startIfPaired(c: Context) {
        if (Store.relay(c).get() != null) get(c).start()
    }

    fun stop() {
        client?.stop()
    }

    fun disconnect(c: Context) {
        get(c).disconnectAndForget()
    }

    fun pushState() {
        client?.pushState()
    }

    fun statusJson(c: Context): JSONObject = get(c).statusJson()
}
