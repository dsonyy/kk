package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"slices"
)

var mcpVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

const mcpInstructions = "The browser_* tools drive your own tab of kk's browser. It keeps the user's sign-ins, and the user can watch the tab and use it in kk. Start with browser_navigate, read pages with browser_snapshot."

// runMCP is `kk mcp <conversation>`: an MCP server on stdin and stdout that an agent starts for itself. It holds no
// browser; every tool call goes to the kk server, so it works across restarts of kk.
func runMCP(conversation string) error {
	in := bufio.NewReader(os.Stdin)
	out := json.NewEncoder(os.Stdout)
	for {
		line, err := in.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			// A message without an id is a notification and gets no answer.
			if json.Unmarshal(line, &m) == nil && len(m.ID) > 0 {
				answer := map[string]any{"jsonrpc": "2.0", "id": m.ID}
				if result, ok := mcpAnswer(conversation, m.Method, m.Params); ok {
					answer["result"] = result
				} else {
					answer["error"] = map[string]any{"code": -32601, "message": "method not found"}
				}
				if out.Encode(answer) != nil {
					return nil
				}
			}
		}
		if err != nil {
			return nil
		}
	}
}

func mcpAnswer(conversation, method string, params json.RawMessage) (any, bool) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(params, &p)
		if !slices.Contains(mcpVersions, p.ProtocolVersion) {
			p.ProtocolVersion = mcpVersions[len(mcpVersions)-1]
		}
		return map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "kk", "version": "1"}, "instructions": mcpInstructions}, true
	case "ping":
		return map[string]any{}, true
	case "tools/list":
		return map[string]any{"tools": browserTools}, true
	case "tools/call":
		var result toolResult
		if err := call("POST", "/api/browser/"+conversation+"/tool", params, &result); err != nil {
			return toolResult{Content: []toolContent{{Type: "text", Text: err.Error()}}, IsError: true}, true
		}
		return result, true
	}
	return nil, false
}
