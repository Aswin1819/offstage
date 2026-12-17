package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/config"
	"github.com/hexadecimil/offstage/internal/version"
)

// Connect starts an offstage MCP server in this process and returns a client
// session to it, for the built-in agent. The server has no Bare tools.
func Connect(ctx context.Context) (*mcp.ClientSession, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	ct, st := mcp.NewInMemoryTransports()
	srv := newServer(cfg)
	ms := srv.mcpServer()
	go srv.registerBare(context.Background(), ms) // the hidden browser for the agent's web tool starts in the background
	if _, err := ms.Connect(ctx, st, nil); err != nil {
		return nil, err
	}
	return mcp.NewClient(&mcp.Implementation{Name: "offstage-agent", Version: version.Version}, nil).Connect(ctx, ct, nil)
}
