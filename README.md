# LocalSever（MyGo 原生界面版）

局域网文件传输工具。桌面控制面板使用 **MyGo 原生 UI（`ui` 包）** 绘制，不使用 webview；
控制面板只负责配置和启停服务，局域网设备用浏览器访问服务内置的网页即可传输文件。

## 功能

- 一键开启 / 停止文件共享，可设置端口（默认 `8080`）
- 自定义共享目录，默认 `~/LocalSeverShare`
- 客户端网页支持：
  - 浏览目录、面包屑导航
  - 上传文件（多选、拖拽）、上传整个文件夹（保留目录结构）
  - 下载文件（支持断点续传 / Range）
  - 图片、视频、音频、PDF 在线预览
  - 新建文件夹、删除文件或文件夹
  - 移动端自适应布局
- 显示所有可用的局域网访问地址，一键复制、在浏览器打开
- 每个局域网地址可生成二维码，手机扫码直接打开
- 深色 / 浅色主题切换并记住选择（跟随系统也可在 `config.json` 中设置 `system`）
- 设置持久化到 `%AppData%\LocalSever\config.json`（沿用原 Wails 版路径）
- 退出应用时自动停止服务
- 内置 **MCP（Model Context Protocol）** 控制接口：AI agent 可以启停共享、改设置、浏览/管理共享目录
  （见下文「MCP（Agent 控制）」）

## 目录结构

```
main.go                          # 入口：MyGo 窗口、生命周期与 `mcp` 子命令
app.go                           # 原生 UI 面板（ui.View）与服务控制逻辑
config.go                        # 配置文件读写
control_server.go                # 回环控制接口（REST + Streamable HTTP MCP）
mcp_tools.go                     # MCP 工具定义（运行中 App / stdio 桥接共用）
mcp_runtime.go                   # 运行时文件与本地控制客户端
mcp_cmd.go                       # `LocalSever mcp` stdio 服务器
internal/fileshare/server.go     # 文件共享 HTTP 服务与接口
internal/fileshare/ops.go        # 目录列表/新建/删除（HTTP 与 MCP 共用）
internal/fileshare/web/index.html# 客户端网页（内嵌进二进制）
mygo.json                        # MyGo 原生应用配置（无前端/webview）
```

## MCP（Agent 控制）

桌面应用启动后会在 `127.0.0.1` 的随机端口上开启一个**仅限本机**的控制接口，使用每次启动随机生成的令牌鉴权。
运行时信息写入 `%AppData%\LocalSever\mcp.json`（`controlUrl`、`url`、`token`、`pid`），退出时自动删除。
AI agent 可以通过 MCP 工具直接控制正在运行的 LocalSever，改动会实时反映到桌面界面。

### 接入方式一：stdio（推荐）

在 MCP 客户端里把 `LocalSever mcp` 配成一个 stdio 服务器（需要先启动桌面应用）：

```json
{
  "mcpServers": {
    "localsever": {
      "command": "C:\\Program Files\\LocalSever\\LocalSever.exe",
      "args": ["mcp"]
    }
  }
}
```

Linux / macOS 同理，把 `command` 换成 `localsever` 或 `LocalSever.app/Contents/MacOS/LocalSever` 的路径。
`LocalSever.exe mcp` 本身不打开窗口，只是把工具调用转发给桌面应用；应用没运行时工具会返回明确提示。

### 接入方式二：Streamable HTTP

MCP 客户端支持 HTTP 传输时，读取 `%AppData%\LocalSever\mcp.json` 里的 `url`（形如 `http://127.0.0.1:端口/mcp`）和 `token`，
请求头带上 `Authorization: Bearer <token>` 即可直接连接。

### 可用工具

| 工具 | 作用 |
|---|---|
| `get_status` | 查看运行状态、端口、共享目录、局域网地址、错误信息 |
| `start_server` / `stop_server` | 启动 / 停止文件共享服务 |
| `update_settings` | 修改端口、共享目录、启动时自动共享（可选字段；运行中自动重启） |
| `share_folder` | 一步：设置共享目录（可选端口）并启动共享 |
| `list_files` | 列出共享目录 / 子目录内容 |
| `create_folder` | 在共享目录中新建文件夹 |
| `delete_path` | 删除共享目录中的文件或文件夹（相对路径，不能删根目录） |
| `open_share_folder` | 在系统文件管理器中打开共享目录 |

安全说明：控制接口只绑定回环地址，令牌仅保存在本机用户配置目录；局域网内其它设备无法访问控制接口
（但它们仍可像以前一样访问不带密码的文件共享网页）。

## 开发

CLI 作为 Go tool 固定在 `go.mod` 中，无需 Bun / npm：

```bash
go tool mygo dev              # 开发运行
go tool mygo build            # 正式打包到 build/windows-amd64/（含安装包）
go tool mygo vet .            # 检查 MyGo 构建期取值与 goroutine 捕获
go test ./...
CGO_ENABLED=0 go test ./...
```

`go tool mygo build` 会生成 `LocalSever.exe` 和安装程序 `localsever-setup-0.1.0-amd64.exe`，
并把 `resources/` 下的图标等资源一起复制到输出目录。

跨平台打包（MyGo 不需要 cgo，可在 Windows 上直接交叉编译）：

```bash
go tool mygo build -platform linux/amd64          # deb / rpm / tar.gz / PKGBUILD
go tool mygo build -platform darwin/universal     # LocalSever.app（Intel + Apple Silicon）
go tool mygo build -platform windows/amd64,linux/amd64,darwin/universal
```

macOS 的 `.dmg` 和签名需要在 macOS 上执行；在其它系统上打包时 MyGo 会跳过磁盘映像，
但仍会产出可用的 `LocalSever.app`。Linux 包由于 `mygo.json` 里 `linux.webview: false`，
只依赖 GTK，不依赖 WebKitGTK。

原生桌面能力均使用 MyGo 自带 API：`mygo.Dialog`（目录选择）、`mygo.Clipboard`（复制）、
`mygo.Shell`（打开链接/文件夹）、`mygo.Theme`（主题），无需 webview，也无需额外的原生模块。

> 服务没有访问密码，局域网内的任何人都可以访问。请只在可信网络中使用。
