package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type healthOutput struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

func RegisterHealth(server *mcp.Server, version string) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "health",
		Description: "Check MCP server availability",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, healthOutput, error) {
		return nil, healthOutput{Status: "ok", Version: version}, nil
	})
}
