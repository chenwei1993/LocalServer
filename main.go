package main

import (
	"fmt"
	"log"
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func main() {
	// `LocalSever mcp` 以 stdio 方式运行 MCP 服务器，供 agent / MCP 客户端调用；
	// 它把工具调用转发给正在运行的桌面应用。不要在这一分支初始化窗口。
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := runMCPStdio(); err != nil {
			fmt.Fprintln(os.Stderr, "localserver mcp:", err)
			os.Exit(1)
		}
		return
	}

	app := NewApp()
	app.applyTheme()

	mygo.App.WhenReady(func() {
		// 启动仅本机的 MCP 控制接口（127.0.0.1 + 随机令牌）。
		if err := app.startControl(); err != nil {
			log.Printf("localserver: 启动 MCP 控制接口失败: %v", err)
		}

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "LocalSever · 局域网文件传输",
			Width:           1024,
			Height:          768,
			MinWidth:        880,
			MinHeight:       620,
			BackgroundColor: "light-dark(#f6f7f9, #101820)",
			// 记住用户上次摆放窗口的位置。
			StateKey: "main",
			// 原生 UI：面板由 MyGo 自己绘制，不加载任何网页。
			Content: ui.View(app.view),
		})
		app.setWindow(win)

		if app.GetStatus().AutoStart {
			go func() {
				if _, err := app.Start(); err != nil {
					log.Printf("localserver: 自动启动共享失败: %v", err)
					return
				}
				win.Invalidate()
			}()
		}
		go app.watchStatus(win)
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) { app.shutdown() })

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
