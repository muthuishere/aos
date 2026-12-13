package com.deemwar.locationmcp.core

import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.util.concurrent.Executors

class Request(val method: String, val path: String, val headers: Map<String, String>, val body: String)
class Response(val status: Int, val body: String = "", val headers: Map<String, String> = emptyMap())

/**
 * Routes: POST /mcp (Bearer token), POST /pair (one-time code), GET /health (no data).
 * Rejects a browser Origin that is not localhost (MCP spec, DNS-rebinding), and when bound to
 * loopback also a Host that is not localhost.
 */
class Router(private val mcp: McpHandler, private val pairs: PairStore, private val loopbackOnly: Boolean) {

    fun handle(r: Request): Response {
        val origin = r.headers["origin"]
        if (origin != null && !isLocal(hostOf(origin))) return json(403, err("forbidden origin"))
        if (loopbackOnly && !isLocal(r.headers["host"]?.substringBeforeLast(':', r.headers["host"] ?: "") ?: "")) {
            return json(403, err("forbidden host"))
        }
        return when {
            r.path == "/health" && r.method == "GET" -> json(200, JSONObject().put("ok", true).put("name", "deemwar-location"))
            r.path == "/pair" && r.method == "POST" -> pair(r)
            r.path == "/mcp" && r.method == "POST" -> mcpCall(r)
            r.path == "/mcp" -> Response(405, "", mapOf("Allow" to "POST"))
            else -> json(404, err("not found"))
        }
    }

    private fun pair(r: Request): Response {
        val b = try { JSONObject(r.body) } catch (e: Exception) { return json(400, err("bad json")) }
        return try {
            val token = pairs.redeem(b.optString("code", ""), b.optString("client_name", "client"))
            json(200, JSONObject().put("token", token).put("scope", pairs.scopesOf(token)).put("token_type", "Bearer"))
        } catch (e: PairStore.BadCode) {
            json(403, err("bad or expired pairing code"))
        }
    }

    private fun mcpCall(r: Request): Response {
        val auth = r.headers["authorization"] ?: ""
        val token = if (auth.startsWith("Bearer ", ignoreCase = true)) auth.substring(7).trim() else ""
        val client = pairs.lookup(token)
            ?: return json(401, err("unauthorized"), mapOf("WWW-Authenticate" to "Bearer"))
        val reply = mcp.handle(r.body, client.scopes) ?: return Response(202)
        return json(200, reply)
    }

    private fun hostOf(origin: String): String {
        val noScheme = origin.substringAfter("://", origin)
        return if (noScheme.startsWith("[")) noScheme.substringBefore("]") + "]" else noScheme.substringBefore(':').substringBefore('/')
    }
    private fun isLocal(h: String) = h == "localhost" || h == "127.0.0.1" || h == "[::1]"
    private fun err(m: String) = JSONObject().put("error", m)
    private fun json(s: Int, o: JSONObject, h: Map<String, String> = emptyMap()) =
        Response(s, o.toString(), h + ("Content-Type" to "application/json"))
}

/** Plain HTTP/1.1 over a ServerSocket: no dependency, one request per connection. */
class HttpServer(private val router: Router, private val bind: InetAddress, private val port: Int) {
    private var sock: ServerSocket? = null
    private val pool = Executors.newFixedThreadPool(4)

    val boundPort: Int get() = sock?.localPort ?: -1

    fun start() {
        val s = ServerSocket(port, 16, bind)
        sock = s
        Thread({
            while (!s.isClosed) {
                val c = try { s.accept() } catch (e: Exception) { break }
                pool.execute { serve(c) }
            }
        }, "location-mcp-accept").apply { isDaemon = true }.start()
    }

    fun stop() {
        try { sock?.close() } catch (_: Exception) {}
        pool.shutdownNow()
    }

    private fun serve(c: Socket) = c.use {
        it.soTimeout = 5000
        val resp = try { parse(it.getInputStream())?.let(router::handle) } catch (e: TooBig) {
            Response(413, "{\"error\":\"too large\"}", mapOf("Content-Type" to "application/json"))
        } catch (e: Exception) { Response(400, "{\"error\":\"bad request\"}", mapOf("Content-Type" to "application/json")) }
            ?: return@use
        val body = resp.body.toByteArray()
        val h = StringBuilder("HTTP/1.1 ${resp.status} ${reason(resp.status)}\r\n")
        resp.headers.forEach { (k, v) -> h.append("$k: $v\r\n") }
        h.append("Content-Length: ${body.size}\r\nConnection: close\r\n\r\n")
        it.getOutputStream().apply { write(h.toString().toByteArray()); write(body); flush() }
    }

    private class TooBig : Exception()

    private fun parse(i: InputStream): Request? {
        val head = ByteArrayOutputStream()
        var last4 = 0
        while (true) {
            val b = i.read()
            if (b < 0) return null
            head.write(b)
            last4 = (last4 shl 8) or b
            if (last4 == 0x0d0a0d0a) break
            if (head.size() > MAX_HEAD) throw TooBig()
        }
        val lines = head.toString(Charsets.ISO_8859_1.name()).split("\r\n")
        val (method, path) = lines[0].split(" ").let { it[0] to it[1].substringBefore('?') }
        val headers = HashMap<String, String>()
        for (l in lines.drop(1)) {
            val k = l.indexOf(':')
            if (k > 0) headers[l.substring(0, k).trim().lowercase()] = l.substring(k + 1).trim()
        }
        val len = headers["content-length"]?.toIntOrNull() ?: 0
        if (len > MAX_BODY) throw TooBig()
        val body = ByteArray(len)
        var off = 0
        while (off < len) { val n = i.read(body, off, len - off); if (n < 0) return null; off += n }
        return Request(method, path, headers, String(body, Charsets.UTF_8))
    }

    private fun reason(s: Int) = when (s) {
        200 -> "OK"; 202 -> "Accepted"; 400 -> "Bad Request"; 401 -> "Unauthorized"; 403 -> "Forbidden"
        404 -> "Not Found"; 405 -> "Method Not Allowed"; 413 -> "Payload Too Large"; else -> "OK"
    }

    companion object { const val MAX_HEAD = 16 * 1024; const val MAX_BODY = 64 * 1024 }
}
