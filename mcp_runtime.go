package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"localserver-go/internal/fileshare"
)

// mcpRuntimeInfo 由运行中的桌面应用写入，供 `LocalSever mcp` 桥接和其它
// 本机 MCP 客户端发现回环控制接口。文件只保存在本机用户配置目录。
type mcpRuntimeInfo struct {
	ControlURL string `json:"controlUrl"`
	URL        string `json:"url"`
	Token      string `json:"token"`
	PID        int    `json:"pid"`
}

// mcpRuntimeFile 返回运行时信息文件路径（与 config.json 同目录）。
func mcpRuntimeFile() string {
	return filepath.Join(filepath.Dir(configFile()), "mcp.json")
}

func newControlToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// controlClient 通过本机回环 HTTP 接口控制运行中的 LocalSever。
type controlClient struct {
	baseURL string
	token   string
	hc      *http.Client
}

// loadControlClient 读取运行时文件并创建客户端；每次工具调用都会重新读取，
// 这样桌面应用重启后桥接进程也能自动连上。
func loadControlClient() (*controlClient, error) {
	path := mcpRuntimeFile()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("LocalSever 未运行（找不到 %s）。请先启动 LocalSever 桌面应用", path)
		}
		return nil, fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	var info mcpRuntimeInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, fmt.Errorf("无法解析 %s: %w", path, err)
	}
	if info.ControlURL == "" || info.Token == "" {
		return nil, fmt.Errorf("MCP 运行时文件无效: %s", path)
	}
	return &controlClient{
		baseURL: strings.TrimRight(info.ControlURL, "/"),
		token:   info.Token,
		hc:      &http.Client{Timeout: 30 * time.Second},
	}, nil
}

func (c *controlClient) request(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("无法连接 LocalSever 控制接口: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("LocalSever 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return err
		}
	}
	return nil
}

func (c *controlClient) GetStatus() (Status, error) {
	var st Status
	err := c.request(http.MethodGet, "/api/status", nil, &st)
	return st, err
}

func (c *controlClient) Start() (Status, error) {
	var st Status
	err := c.request(http.MethodPost, "/api/start", nil, &st)
	return st, err
}

func (c *controlClient) Stop() (Status, error) {
	var st Status
	err := c.request(http.MethodPost, "/api/stop", nil, &st)
	return st, err
}

func (c *controlClient) UpdateSettings(port *int, shareDir *string, autoStart *bool) (Status, error) {
	body := map[string]any{}
	if port != nil {
		body["port"] = *port
	}
	if shareDir != nil {
		body["shareDir"] = *shareDir
	}
	if autoStart != nil {
		body["autoStart"] = *autoStart
	}
	var st Status
	err := c.request(http.MethodPost, "/api/settings", body, &st)
	return st, err
}

func (c *controlClient) ShareFolder(dir string, port *int, autoStart *bool) (Status, error) {
	body := map[string]any{"dir": dir}
	if port != nil {
		body["port"] = *port
	}
	if autoStart != nil {
		body["autoStart"] = *autoStart
	}
	var st Status
	err := c.request(http.MethodPost, "/api/share", body, &st)
	return st, err
}

func (c *controlClient) ListFiles(dir string) (fileshare.ListResponse, error) {
	var res fileshare.ListResponse
	err := c.request(http.MethodGet, "/api/files?dir="+url.QueryEscape(dir), nil, &res)
	return res, err
}

func (c *controlClient) CreateFolder(dir, name string) (string, bool, error) {
	var out createFolderOutput
	err := c.request(http.MethodPost, "/api/files/mkdir", map[string]any{"dir": dir, "name": name}, &out)
	return out.Path, out.Existed, err
}

func (c *controlClient) DeletePath(path string) error {
	return c.request(http.MethodPost, "/api/files/delete", map[string]any{"path": path}, nil)
}

func (c *controlClient) OpenShareDir() error {
	return c.request(http.MethodPost, "/api/open-share-dir", nil, nil)
}
