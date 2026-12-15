# Two-harness demo for `aos live`

A throwaway Linux desktop in Docker (Xvfb + xterm) runs `aos serve mcp
--groups=live` on 127.0.0.1:7777. Two different agent harnesses then drive
it over MCP and each makes the terminal run a command.

```sh
export AOS_MCP_TOKEN=$(openssl rand -hex 24)     # never print it
sh test/live/demo/up.sh

# Codex
AOS_DEMO_TOKEN=$AOS_MCP_TOKEN codex exec --skip-git-repo-check \
  -c 'mcp_servers.aos.url="http://127.0.0.1:7777/mcp"' \
  -c 'mcp_servers.aos.bearer_token_env_var="AOS_DEMO_TOKEN"' "$(cat test/live/demo/prompt.txt)"

# Claude Code (the config expands \${AOS_DEMO_TOKEN} itself)
echo '{"mcpServers":{"aos":{"type":"http","url":"http://127.0.0.1:7777/mcp","headers":{"Authorization":"Bearer ${AOS_DEMO_TOKEN}"}}}}' > /tmp/aos-mcp.json
AOS_DEMO_TOKEN=$AOS_MCP_TOKEN claude -p --mcp-config /tmp/aos-mcp.json --strict-mcp-config \
  --allowedTools "mcp__aos__live_start mcp__aos__live_act mcp__aos__live_events mcp__aos__live_stop" \
  "$(sed 's/codex/claude/g' test/live/demo/prompt.txt)"

docker exec aos-live-demo cat /tmp/codex.txt /tmp/claude.txt   # codex-ok, claude-ok
docker rm -f aos-live-demo
```

`aos serve mcp` prints its token on start; don't share the container log.
