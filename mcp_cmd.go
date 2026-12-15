package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runMCPStdio 以 stdio 方式运行 MCP 服务器（`LocalSever mcp`），
// 把工具调用转发给正在运行的桌面应用。MCP 客户端不再需要时关闭 stdin 即可退出。
func runMCPStdio() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return newBridgeMCPServer().Run(ctx, &mcp.StdioTransport{})
}
