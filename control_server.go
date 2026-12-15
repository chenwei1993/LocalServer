package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"localserver-go/internal/fileshare"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// controlServer 是运行在桌面应用内的回环控制接口：
// 仅监听 127.0.0.1，使用启动时生成的随机 token 鉴权。
// /api/* 供 stdio 桥接使用，/mcp 直接提供 Streamable HTTP MCP。
type controlServer struct {
	app  *App
	ln   net.Listener
	srv  *http.Server
	info mcpRuntimeInfo
	file string
}

const maxControlBody = 1 << 20

// startControl 启动回环控制服务并写入运行时文件 mcp.json。
func (a *App) startControl() error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	token, err := newControlToken()
	if err != nil {
		_ = ln.Close()
		return err
	}
	base := "http://" + ln.Addr().String()
	info := mcpRuntimeInfo{
		ControlURL: base,
		URL:        base + "/mcp",
		Token:      token,
		PID:        os.Getpid(),
	}

	mcpSrv := newAppMCPServer(a)
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return mcpSrv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true},
	)

	cs := &controlServer{app: a, ln: ln, info: info, file: mcpRuntimeFile()}

	mux := http.NewServeMux()
	ops := appOps{a: a}
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		st, err := ops.GetStatus()
		if err != nil {
			writeControlError(w, http.StatusInternalServerError, err)
			return
		}
		writeControlJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /api/start", func(w http.ResponseWriter, r *http.Request) {
		st, err := ops.Start()
		if err != nil {
			writeControlError(w, http.StatusInternalServerError, err)
			return
		}
		writeControlJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /api/stop", func(w http.ResponseWriter, r *http.Request) {
		st, err := ops.Stop()
		if err != nil {
			writeControlError(w, http.StatusInternalServerError, err)
			return
		}
		writeControlJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var in updateSettingsInput
		if err := decodeControlBody(r, &in); err != nil {
			writeControlError(w, http.StatusBadRequest, err)
			return
		}
		st, err := ops.UpdateSettings(in.Port, in.ShareDir, in.AutoStart)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err)
			return
		}
		writeControlJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /api/share", func(w http.ResponseWriter, r *http.Request) {
		var in shareFolderInput
		if err := decodeControlBody(r, &in); err != nil {
			writeControlError(w, http.StatusBadRequest, err)
			return
		}
		if strings.TrimSpace(in.Dir) == "" {
			writeControlError(w, http.StatusBadRequest, errors.New("请选择共享目录"))
			return
		}
		st, err := ops.ShareFolder(in.Dir, in.Port, in.AutoStart)
		if err != nil {
			writeControlError(w, http.StatusBadRequest, err)
			return
		}
		writeControlJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("GET /api/files", func(w http.ResponseWriter, r *http.Request) {
		res, err := ops.ListFiles(r.URL.Query().Get("dir"))
		if err != nil {
			writeControlFilesError(w, err)
			return
		}
		writeControlJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /api/files/mkdir", func(w http.ResponseWriter, r *http.Request) {
		var in createFolderInput
		if err := decodeControlBody(r, &in); err != nil {
			writeControlError(w, http.StatusBadRequest, err)
			return
		}
		p, existed, err := ops.CreateFolder(in.Dir, in.Name)
		if err != nil {
			writeControlFilesError(w, err)
			return
		}
		writeControlJSON(w, http.StatusOK, createFolderOutput{Path: p, Existed: existed})
	})
	mux.HandleFunc("POST /api/files/delete", func(w http.ResponseWriter, r *http.Request) {
		var in deletePathInput
		if err := decodeControlBody(r, &in); err != nil {
			writeControlError(w, http.StatusBadRequest, err)
			return
		}
		if err := ops.DeletePath(in.Path); err != nil {
			writeControlFilesError(w, err)
			return
		}
		writeControlJSON(w, http.StatusOK, deletePathOutput{OK: true, Path: in.Path})
	})
	mux.HandleFunc("POST /api/open-share-dir", func(w http.ResponseWriter, r *http.Request) {
		if err := ops.OpenShareDir(); err != nil {
			writeControlError(w, http.StatusInternalServerError, err)
			return
		}
		st, _ := ops.GetStatus()
		writeControlJSON(w, http.StatusOK, openShareDirOutput{Opened: st.ShareDir})
	})
	mux.Handle("/mcp", mcpHandler)

	handler := requireControlToken(token, mux)
	cs.srv = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}

	if err := cs.writeRuntimeFile(); err != nil {
		_ = ln.Close()
		return err
	}

	a.mu.Lock()
	a.ctrl = cs
	a.mu.Unlock()

	go func() {
		if err := cs.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("localserver: MCP 控制服务异常退出: %v", err)
		}
	}()
	log.Printf("localserver: MCP 控制已启用（仅本机）%s", info.URL)
	return nil
}

// stopControl 停止控制服务并清理运行时文件。
func (a *App) stopControl() {
	a.mu.Lock()
	cs := a.ctrl
	a.ctrl = nil
	a.mu.Unlock()
	if cs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = cs.srv.Shutdown(ctx)
	_ = cs.ln.Close()

	// 只删除属于本次运行的文件，避免误删其它实例的。
	if data, err := os.ReadFile(cs.file); err == nil {
		var info mcpRuntimeInfo
		if json.Unmarshal(data, &info) == nil && info.PID == cs.info.PID && info.Token == cs.info.Token {
			_ = os.Remove(cs.file)
		}
	}
}

func (cs *controlServer) writeRuntimeFile() error {
	if err := os.MkdirAll(filepath.Dir(cs.file), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cs.info, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(cs.file, data, 0o600)
}

// mcpEndpointURL 返回当前运行的 MCP HTTP 地址；未启用时返回空字符串。
func (a *App) mcpEndpointURL() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctrl == nil {
		return ""
	}
	return a.ctrl.info.URL
}

// requireControlToken 校验 Authorization: Bearer <token>。
func requireControlToken(token string, next http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
			writeControlError(w, http.StatusUnauthorized, errors.New("未授权：需要有效的控制令牌"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decodeControlBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxControlBody))
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return errors.New("请求格式错误")
	}
	return nil
}

func writeControlJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeControlError(w http.ResponseWriter, code int, err error) {
	writeControlJSON(w, code, map[string]string{"error": err.Error()})
}

func writeControlFilesError(w http.ResponseWriter, err error) {
	var ae *fileshare.APIError
	if errors.As(err, &ae) {
		writeControlError(w, ae.Code, errors.New(ae.Msg))
		return
	}
	writeControlError(w, http.StatusInternalServerError, err)
}
