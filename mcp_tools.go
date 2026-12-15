package main

import (
	"context"
	"os"

	"localserver-go/internal/fileshare"

	"github.com/egoist/mygo"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpServerName    = "localsever"
	mcpServerVersion = "0.2.0"
)

// localOps 是 MCP 工具与本地控制接口共用的操作集合。
// 运行中的桌面应用 (appOps) 和 stdio 桥接 (bridgeOps) 各实现一份。
type localOps interface {
	GetStatus() (Status, error)
	Start() (Status, error)
	Stop() (Status, error)
	UpdateSettings(port *int, shareDir *string, autoStart *bool) (Status, error)
	ShareFolder(dir string, port *int, autoStart *bool) (Status, error)
	ListFiles(dir string) (fileshare.ListResponse, error)
	CreateFolder(dir, name string) (string, bool, error)
	DeletePath(path string) error
	OpenShareDir() error
}

// ---- 工具参数 / 返回值 ----

type updateSettingsInput struct {
	Port      *int    `json:"port,omitempty" jsonschema:"new service port between 1 and 65535; omit to keep the current port"`
	ShareDir  *string `json:"shareDir,omitempty" jsonschema:"new shared directory path, created if missing; omit to keep the current directory"`
	AutoStart *bool   `json:"autoStart,omitempty" jsonschema:"whether to start sharing automatically when the app launches; omit to keep the current value"`
}

type shareFolderInput struct {
	Dir       string `json:"dir" jsonschema:"directory to share, created if it does not exist"`
	Port      *int   `json:"port,omitempty" jsonschema:"optional port to use; omit to keep the current port"`
	AutoStart *bool  `json:"autoStart,omitempty" jsonschema:"optional auto-start setting; omit to keep the current value"`
}

type listFilesInput struct {
	Dir string `json:"dir,omitempty" jsonschema:"directory relative to the shared root, for example 'docs'; omit or empty for the root directory"`
}

type createFolderInput struct {
	Dir  string `json:"dir,omitempty" jsonschema:"parent directory relative to the shared root; omit or empty for the root directory"`
	Name string `json:"name" jsonschema:"name of the new folder"`
}

type deletePathInput struct {
	Path string `json:"path" jsonschema:"path of the file or folder relative to the shared root, for example 'docs/old.txt'"`
}

type createFolderOutput struct {
	Path    string `json:"path"`
	Existed bool   `json:"existed"`
}

type deletePathOutput struct {
	OK   bool   `json:"ok"`
	Path string `json:"path"`
}

type openShareDirOutput struct {
	Opened string `json:"opened"`
}

// ---- 工具注册 ----

var mcpInstructions = `LocalSever 是局域网文件传输工具。可用工具：查看状态 get_status、启动/停止共享服务 start_server / stop_server、
修改设置 update_settings、一步共享某个目录并启动 share_folder、浏览共享目录 list_files、新建文件夹 create_folder、
删除文件或文件夹 delete_path、在系统文件管理器中打开共享目录 open_share_folder。
共享目录中的路径都使用相对路径（根目录为空字符串或 "."）。`

// newAppMCPServer 创建直接操作运行中 App 的 MCP 服务器。
func newAppMCPServer(a *App) *mcp.Server {
	return newMCPServer(appOps{a: a})
}

// newBridgeMCPServer 创建通过本地控制接口操作桌面应用的 MCP 服务器（用于 stdio）。
func newBridgeMCPServer() *mcp.Server {
	return newMCPServer(bridgeOps{})
}

func newMCPServer(ops localOps) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: mcpServerName, Version: mcpServerVersion}, &mcp.ServerOptions{
		Instructions: mcpInstructions,
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_status",
		Description: "获取 LocalSever 共享服务的当前状态：是否运行中、端口、共享目录、局域网访问地址、自动启动设置和错误信息。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, Status, error) {
		st, err := ops.GetStatus()
		return nil, st, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "start_server",
		Description: "用当前设置启动局域网文件共享服务，返回最新状态（包含可访问的 URL）。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, Status, error) {
		st, err := ops.Start()
		return nil, st, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "stop_server",
		Description: "停止局域网文件共享服务，返回最新状态。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, Status, error) {
		st, err := ops.Stop()
		return nil, st, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "update_settings",
		Description: "修改 LocalSever 设置（端口、共享目录、启动时自动共享），只需传入要修改的字段。若服务正在运行会自动用新设置重启并返回最新状态。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in updateSettingsInput) (*mcp.CallToolResult, Status, error) {
		st, err := ops.UpdateSettings(in.Port, in.ShareDir, in.AutoStart)
		return nil, st, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "share_folder",
		Description: "一步完成：把指定目录设为共享目录（目录不存在会创建），可选设置端口和自动启动，然后启动共享服务。适合“把某个文件夹分享出去”的请求。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in shareFolderInput) (*mcp.CallToolResult, Status, error) {
		st, err := ops.ShareFolder(in.Dir, in.Port, in.AutoStart)
		return nil, st, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_files",
		Description: "列出共享目录（或其子目录）中的文件和文件夹，按文件夹优先、名称排序。路径相对于共享根目录，根目录可省略或传空字符串。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in listFilesInput) (*mcp.CallToolResult, fileshare.ListResponse, error) {
		res, err := ops.ListFiles(in.Dir)
		return nil, res, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "create_folder",
		Description: "在共享目录（或其子目录）中新建文件夹。目录已存在时返回 existed=true。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in createFolderInput) (*mcp.CallToolResult, createFolderOutput, error) {
		p, existed, err := ops.CreateFolder(in.Dir, in.Name)
		return nil, createFolderOutput{Path: p, Existed: existed}, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "delete_path",
		Description: "删除共享目录中的文件或文件夹（文件夹会连同内容一起删除）。路径相对于共享根目录，不能删除根目录本身。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in deletePathInput) (*mcp.CallToolResult, deletePathOutput, error) {
		if err := ops.DeletePath(in.Path); err != nil {
			return nil, deletePathOutput{}, err
		}
		return nil, deletePathOutput{OK: true, Path: in.Path}, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "open_share_folder",
		Description: "在系统文件管理器（资源管理器 / Finder）中打开当前共享目录。",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, openShareDirOutput, error) {
		if err := ops.OpenShareDir(); err != nil {
			return nil, openShareDirOutput{}, err
		}
		st, _ := ops.GetStatus()
		return nil, openShareDirOutput{Opened: st.ShareDir}, nil
	})

	return s
}

// ---- appOps：直接调用运行中的 App ----

type appOps struct{ a *App }

func (o appOps) GetStatus() (Status, error) {
	return o.a.GetStatus(), nil
}

func (o appOps) Start() (Status, error) {
	st, err := o.a.Start()
	if err == nil {
		o.a.notifyUI(true)
	}
	return st, err
}

func (o appOps) Stop() (Status, error) {
	st, err := o.a.Stop()
	if err == nil {
		o.a.notifyUI(true)
	}
	return st, err
}

func (o appOps) UpdateSettings(port *int, shareDir *string, autoStart *bool) (Status, error) {
	st, err := o.a.updateSettingsPartial(port, shareDir, autoStart)
	if err == nil {
		o.a.notifyUI(true)
	}
	return st, err
}

func (o appOps) ShareFolder(dir string, port *int, autoStart *bool) (Status, error) {
	st, err := o.a.updateSettingsPartial(port, &dir, autoStart)
	if err != nil {
		return st, err
	}
	if !st.Running {
		st, err = o.a.Start()
		if err != nil {
			return st, err
		}
	}
	o.a.notifyUI(true)
	return st, nil
}

func (o appOps) ListFiles(dir string) (fileshare.ListResponse, error) {
	return fileshare.ListDir(o.a.shareDir(), dir)
}

func (o appOps) CreateFolder(dir, name string) (string, bool, error) {
	return fileshare.MkdirIn(o.a.shareDir(), dir, name)
}

func (o appOps) DeletePath(path string) error {
	return fileshare.DeleteIn(o.a.shareDir(), path)
}

func (o appOps) OpenShareDir() error {
	dir := o.a.shareDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return mygo.Shell.OpenPath(dir)
}

// ---- bridgeOps：通过本地控制接口转发给运行中的 App ----

type bridgeOps struct{}

func (bridgeOps) GetStatus() (Status, error) {
	c, err := loadControlClient()
	if err != nil {
		return Status{}, err
	}
	return c.GetStatus()
}

func (bridgeOps) Start() (Status, error) {
	c, err := loadControlClient()
	if err != nil {
		return Status{}, err
	}
	return c.Start()
}

func (bridgeOps) Stop() (Status, error) {
	c, err := loadControlClient()
	if err != nil {
		return Status{}, err
	}
	return c.Stop()
}

func (bridgeOps) UpdateSettings(port *int, shareDir *string, autoStart *bool) (Status, error) {
	c, err := loadControlClient()
	if err != nil {
		return Status{}, err
	}
	return c.UpdateSettings(port, shareDir, autoStart)
}

func (bridgeOps) ShareFolder(dir string, port *int, autoStart *bool) (Status, error) {
	c, err := loadControlClient()
	if err != nil {
		return Status{}, err
	}
	return c.ShareFolder(dir, port, autoStart)
}

func (bridgeOps) ListFiles(dir string) (fileshare.ListResponse, error) {
	c, err := loadControlClient()
	if err != nil {
		return fileshare.ListResponse{}, err
	}
	return c.ListFiles(dir)
}

func (bridgeOps) CreateFolder(dir, name string) (string, bool, error) {
	c, err := loadControlClient()
	if err != nil {
		return "", false, err
	}
	return c.CreateFolder(dir, name)
}

func (bridgeOps) DeletePath(path string) error {
	c, err := loadControlClient()
	if err != nil {
		return err
	}
	return c.DeletePath(path)
}

func (bridgeOps) OpenShareDir() error {
	c, err := loadControlClient()
	if err != nil {
		return err
	}
	return c.OpenShareDir()
}
