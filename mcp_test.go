package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"localserver-go/internal/fileshare"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// newTestApp 创建使用临时配置目录和临时共享目录的 App。
func newTestApp(t *testing.T) *App {
	t.Helper()
	// 隔离配置文件与运行时文件，避免改动真实用户配置。
	t.Setenv("AppData", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	app := NewApp()
	app.cfg = Config{
		ShareDir:  t.TempDir(),
		Port:      freePort(t),
		AutoStart: false,
		Theme:     "dark",
	}
	app.syncDraft(app.GetStatus())
	t.Cleanup(func() {
		app.stopControl()
		_, _ = app.Stop()
	})
	return app
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func connectMCP(t *testing.T, srv *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("调用工具 %s 失败: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("工具 %s 返回错误: %s", name, toolText(res))
	}
	return res
}

func toolText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func structured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	var out T
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("序列化结构化结果失败: %v", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("解析结构化结果 %s 失败: %v", data, err)
	}
	return out
}

func TestMCPToolsInMemory(t *testing.T) {
	app := newTestApp(t)
	cs := connectMCP(t, newAppMCPServer(app))

	// 工具列表。
	wantTools := []string{
		"get_status", "start_server", "stop_server", "update_settings", "share_folder",
		"list_files", "create_folder", "delete_path", "open_share_folder",
	}
	got := map[string]bool{}
	for tool, err := range cs.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		got[tool.Name] = true
	}
	for _, name := range wantTools {
		if !got[name] {
			t.Errorf("缺少工具 %s，实际: %v", name, got)
		}
	}

	// get_status：初始未运行。
	st := structured[Status](t, callTool(t, cs, "get_status", nil))
	if st.Running || st.Port != app.cfg.Port || st.ShareDir != app.cfg.ShareDir {
		t.Fatalf("初始状态异常: %+v", st)
	}

	// update_settings：只改目录和自动启动，端口保持不变。
	newDir := t.TempDir()
	res := callTool(t, cs, "update_settings", map[string]any{"shareDir": newDir, "autoStart": true})
	st = structured[Status](t, res)
	if st.ShareDir != newDir || !st.AutoStart || st.Port != app.cfg.Port {
		t.Fatalf("update_settings 结果异常: %+v", st)
	}

	// share_folder：一步设置目录并启动。
	shareDir := t.TempDir()
	port := freePort(t)
	st = structured[Status](t, callTool(t, cs, "share_folder", map[string]any{
		"dir": shareDir, "port": port, "autoStart": false,
	}))
	if !st.Running || st.ShareDir != shareDir || st.Port != port || st.AutoStart {
		t.Fatalf("share_folder 结果异常: %+v", st)
	}
	if _, err := os.Stat(shareDir); err != nil {
		t.Fatalf("共享目录未创建: %v", err)
	}

	// create_folder / list_files / delete_path。
	out := structured[createFolderOutput](t, callTool(t, cs, "create_folder", map[string]any{"name": "docs"}))
	if out.Path != "docs" || out.Existed {
		t.Fatalf("create_folder 结果异常: %+v", out)
	}
	out = structured[createFolderOutput](t, callTool(t, cs, "create_folder", map[string]any{"name": "docs"}))
	if !out.Existed {
		t.Fatalf("重复创建应返回 existed=true: %+v", out)
	}
	if err := os.WriteFile(filepath.Join(shareDir, "docs", "note.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	list := structured[fileshare.ListResponse](t, callTool(t, cs, "list_files", map[string]any{"dir": "docs"}))
	if list.Dir != "docs" || len(list.Entries) != 1 || list.Entries[0].Name != "note.txt" || list.Entries[0].IsDir {
		t.Fatalf("list_files 结果异常: %+v", list)
	}

	// 越界路径和删除根目录必须是工具错误。
	for _, args := range []map[string]any{{"path": ""}, {"path": "../outside"}} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "delete_path", Arguments: args})
		if err == nil && !res.IsError {
			t.Fatalf("delete_path %v 应失败", args)
		}
	}

	dout := structured[deletePathOutput](t, callTool(t, cs, "delete_path", map[string]any{"path": "docs"}))
	if !dout.OK {
		t.Fatalf("delete_path 结果异常: %+v", dout)
	}
	if _, err := os.Stat(filepath.Join(shareDir, "docs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("目录未被删除: %v", err)
	}

	// stop_server。
	st = structured[Status](t, callTool(t, cs, "stop_server", nil))
	if st.Running {
		t.Fatalf("stop_server 后仍在运行: %+v", st)
	}

	// 启动失败（端口被占用）应作为工具错误返回。
	blocker, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	busyPort := blocker.Addr().(*net.TCPAddr).Port
	res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "update_settings",
		Arguments: map[string]any{"port": busyPort},
	})
	if err == nil && !res.IsError {
		// update_settings 本身不启动服务，不会失败；接着启动应当失败。
		res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "start_server"})
		if err == nil && !res.IsError {
			t.Fatal("端口被占用时 start_server 应返回错误")
		}
	}
}

func bearerClient(token string) *http.Client {
	return &http.Client{
		Timeout:   30 * time.Second,
		Transport: bearerRoundTripper{token: token},
	}
}

type bearerRoundTripper struct{ token string }

func (b bearerRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func TestControlServerAndHTTPMCP(t *testing.T) {
	app := newTestApp(t)
	if err := app.startControl(); err != nil {
		t.Fatal(err)
	}
	if app.mcpEndpointURL() == "" {
		t.Fatal("MCP 端点未启用")
	}

	// 运行时文件应包含回环地址和 token。
	data, err := os.ReadFile(mcpRuntimeFile())
	if err != nil {
		t.Fatal(err)
	}
	var info mcpRuntimeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.ControlURL, "http://127.0.0.1:") || info.Token == "" || info.PID != os.Getpid() {
		t.Fatalf("运行时信息异常: %+v", info)
	}
	if !strings.HasSuffix(info.URL, "/mcp") {
		t.Fatalf("MCP URL 异常: %s", info.URL)
	}

	// 未带 token 的请求应被拒绝。
	resp, err := http.Get(info.ControlURL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未授权请求返回 %d，期望 401", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, info.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未授权 /mcp 请求返回 %d，期望 401", resp.StatusCode)
	}

	// 带 token 的 REST 接口。
	hc := bearerClient(info.Token)
	doJSON := func(method, url string, body io.Reader) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, url, body)
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	code, body := doJSON(http.MethodGet, info.ControlURL+"/api/status", nil)
	if code != http.StatusOK {
		t.Fatalf("status 返回 %d: %s", code, body)
	}
	var st Status
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatal(err)
	}
	if st.Running || st.Port != app.cfg.Port {
		t.Fatalf("status 内容异常: %+v", st)
	}

	// Streamable HTTP MCP 客户端连接同一端点。
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "http-test-client", Version: "1.0.0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             info.URL,
		HTTPClient:           hc,
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatalf("连接 HTTP MCP 失败: %v", err)
	}
	defer cs.Close()

	shareDir := t.TempDir()
	st = structured[Status](t, callTool(t, cs, "share_folder", map[string]any{
		"dir": shareDir, "port": freePort(t),
	}))
	if !st.Running || st.ShareDir != shareDir {
		t.Fatalf("HTTP MCP share_folder 结果异常: %+v", st)
	}
	// 通过控制接口创建目录，再通过 MCP 列出。
	code, body = doJSON(http.MethodPost, info.ControlURL+"/api/files/mkdir", strings.NewReader(`{"dir":"","name":"from-rest"}`))
	if code != http.StatusOK {
		t.Fatalf("REST mkdir 返回 %d: %s", code, body)
	}
	list := structured[fileshare.ListResponse](t, callTool(t, cs, "list_files", nil))
	if len(list.Entries) != 1 || list.Entries[0].Name != "from-rest" {
		t.Fatalf("list_files 结果异常: %+v", list)
	}

	// stopControl 后运行时文件应被清理，接口不可再连接。
	app.stopControl()
	if _, err := os.Stat(mcpRuntimeFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("退出后运行时文件仍存在: %v", err)
	}
}

func TestBridgeMCP(t *testing.T) {
	app := newTestApp(t)
	if err := app.startControl(); err != nil {
		t.Fatal(err)
	}

	cs := connectMCP(t, newBridgeMCPServer())

	shareDir := t.TempDir()
	port := freePort(t)
	st := structured[Status](t, callTool(t, cs, "share_folder", map[string]any{
		"dir": shareDir, "port": port,
	}))
	if !st.Running || st.ShareDir != shareDir || st.Port != port {
		t.Fatalf("桥接 share_folder 结果异常: %+v", st)
	}
	if got := app.GetStatus(); !got.Running || got.ShareDir != shareDir {
		t.Fatalf("桌面应用状态未同步: %+v", got)
	}
	out := structured[createFolderOutput](t, callTool(t, cs, "create_folder", map[string]any{"name": "bridge-docs"}))
	if out.Path != "bridge-docs" {
		t.Fatalf("桥接 create_folder 结果异常: %+v", out)
	}
	list := structured[fileshare.ListResponse](t, callTool(t, cs, "list_files", nil))
	if len(list.Entries) != 1 || list.Entries[0].Name != "bridge-docs" {
		t.Fatalf("桥接 list_files 结果异常: %+v", list)
	}
	st = structured[Status](t, callTool(t, cs, "stop_server", nil))
	if st.Running {
		t.Fatalf("桥接 stop_server 后仍在运行: %+v", st)
	}

	// 应用关闭（运行时文件被移除）后，工具调用应返回明确的错误。
	app.stopControl()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_status"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(toolText(res), "未运行") {
		t.Fatalf("应用未运行时应返回明确错误，实际 isError=%v text=%q", res.IsError, toolText(res))
	}
}
