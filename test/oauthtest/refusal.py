"""The exact refusal for an MCP tool call outside the granted scope (test/oauthtest/gateway.py, AT-SCOPE-05), and the pod log line of a refused token request."""
import re

TOOL_REFUSED = "This tool is not available to you, or it does not exist. Ask your Ambit admin for access."


def tool_refusal(init_status, status, data):
    """True only for the exact refusal: initialize answered 200 and the call answered HTTP 403, or a JSON-RPC error
    -32602 with the refused-tool text (HTTP 400, or HTTP 200 for an MCP server that carries the error in the body)."""
    if init_status != 200:
        return False
    if status == 403:
        return True
    if status not in (200, 400):
        return False
    if not isinstance(data, dict) or not isinstance(data.get("error"), dict):
        return False
    error = data["error"]
    return error.get("code") == -32602 and error.get("message") == TOOL_REFUSED


def token_refusal_line(line, reason, agent, grant):
    """True for the pod log line of a token request that ambit-auth refused with this reason for this agent and grant.
    A grant ID may end in "-" (base64url): the value ends where no word character or "-" follows, which \\b does not see."""
    if "refused" not in line or "repeats are not recorded" in line:
        return False
    def has(key, value):
        return re.search(r'\b' + key + r'"?[=:]"?' + re.escape(value) + r'(?![\w-])', line) is not None
    return has("area", "oauth-token") and has("reason", reason) and has("agent", agent) and has("grant", grant)
