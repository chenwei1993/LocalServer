package fileshare

import (
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// APIError 是带 HTTP 状态码的错误，/api 处理器据此返回。
type APIError struct {
	Code int
	Msg  string
}

func (e *APIError) Error() string { return e.Msg }

func fail(code int, msg string) error { return &APIError{Code: code, Msg: msg} }

func writeAPIError(w http.ResponseWriter, err error) {
	var ae *APIError
	if errors.As(err, &ae) {
		writeError(w, ae.Code, ae.Msg)
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

// resolveIn 把客户端传入的相对路径转换成 root 内的绝对路径。
// 返回的第二个值是规范化后的相对路径（根目录为 "."）。
func resolveIn(root, rel string) (string, string, error) {
	if root == "" {
		return "", "", errors.New("共享目录未设置")
	}

	clean := strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/")
	clean = strings.TrimPrefix(clean, "/")
	clean = path.Clean("/" + clean)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" {
		clean = "."
	}
	// Windows 下冒号可指向盘符或备用数据流，直接拒绝。
	if strings.Contains(clean, ":") || strings.ContainsRune(clean, 0) {
		return "", "", errInvalidPath
	}

	full := filepath.Join(root, filepath.FromSlash(clean))
	back, err := filepath.Rel(root, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(os.PathSeparator)) {
		return "", "", errInvalidPath
	}
	return full, clean, nil
}

// ListDir 列出 root 下 dir 子目录的内容（与 /api/list 相同）。
func ListDir(root, dir string) (ListResponse, error) {
	full, rel, err := resolveIn(root, dir)
	if err != nil {
		return ListResponse{}, fail(http.StatusBadRequest, err.Error())
	}

	info, err := os.Stat(full)
	if err != nil {
		return ListResponse{}, fail(http.StatusNotFound, "目录不存在")
	}
	if !info.IsDir() {
		return ListResponse{}, fail(http.StatusBadRequest, "目标不是目录")
	}

	dirents, err := os.ReadDir(full)
	if err != nil {
		return ListResponse{}, fail(http.StatusInternalServerError, "无法读取目录")
	}

	entries := make([]Entry, 0, len(dirents))
	for _, de := range dirents {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		entries = append(entries, Entry{
			Name:    de.Name(),
			IsDir:   de.IsDir(),
			Size:    fi.Size(),
			ModTime: fi.ModTime().UnixMilli(),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	parent := ""
	if rel != "." {
		if p := path.Dir(rel); p != "." {
			parent = p
		}
	}
	return ListResponse{Dir: rel, Parent: parent, Entries: entries}, nil
}

// MkdirIn 在 root 下的 dir 中新建文件夹 name（与 /api/mkdir 相同）。
func MkdirIn(root, dir, name string) (string, bool, error) {
	clean, err := cleanFileName(name)
	if err != nil {
		return "", false, fail(http.StatusBadRequest, err.Error())
	}
	dirFull, dirRel, err := resolveIn(root, dir)
	if err != nil {
		return "", false, fail(http.StatusBadRequest, err.Error())
	}
	if info, err := os.Stat(dirFull); err != nil || !info.IsDir() {
		return "", false, fail(http.StatusNotFound, "目标目录不存在")
	}

	target := filepath.Join(dirFull, clean)
	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return path.Join(dirRel, clean), true, nil
		}
		return "", false, fail(http.StatusInternalServerError, "创建文件夹失败")
	}
	return path.Join(dirRel, clean), false, nil
}

// DeleteIn 删除 root 下的文件或文件夹 rel（与 /api/delete 相同）。
func DeleteIn(root, rel string) error {
	full, clean, err := resolveIn(root, rel)
	if err != nil {
		return fail(http.StatusBadRequest, err.Error())
	}
	if clean == "." {
		return fail(http.StatusBadRequest, "不能删除共享根目录")
	}

	info, err := os.Lstat(full)
	if err != nil {
		return fail(http.StatusNotFound, "文件不存在")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		err = os.Remove(full)
	} else {
		err = os.RemoveAll(full)
	}
	if err != nil {
		return fail(http.StatusInternalServerError, "删除失败")
	}
	return nil
}

// List 列出当前共享目录下的 dir 子目录。
func (s *Server) List(dir string) (ListResponse, error) { return ListDir(s.Root(), dir) }

// Mkdir 在当前共享目录下的 dir 中新建文件夹。
func (s *Server) Mkdir(dir, name string) (string, bool, error) { return MkdirIn(s.Root(), dir, name) }

// Delete 删除当前共享目录下的文件或文件夹。
func (s *Server) Delete(rel string) error { return DeleteIn(s.Root(), rel) }
