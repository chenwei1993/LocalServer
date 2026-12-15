package fileshare

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpsListMkdirDelete(t *testing.T) {
	root := t.TempDir()

	p, existed, err := MkdirIn(root, "", "docs")
	if err != nil || p != "docs" || existed {
		t.Fatalf("MkdirIn 首次创建异常: %q %v %v", p, existed, err)
	}
	if _, existed, err := MkdirIn(root, "", "docs"); err != nil || !existed {
		t.Fatalf("MkdirIn 重复创建应返回 existed: %v %v", existed, err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	list, err := ListDir(root, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if list.Dir != "docs" || len(list.Entries) != 1 || list.Entries[0].Name != "a.txt" || list.Entries[0].Size != 5 {
		t.Fatalf("ListDir 结果异常: %+v", list)
	}

	// 越界路径、非法名称、删除根目录都应被拒绝。
	if _, err := ListDir(root, "C:/Windows"); err == nil {
		t.Fatal("带盘符的路径应被拒绝")
	}
	if _, _, err := MkdirIn(root, "", "bad<name>"); err == nil {
		t.Fatal("含非法字符的文件夹名应被拒绝")
	}
	if _, _, err := MkdirIn(root, "../../etc", "x"); err == nil {
		t.Fatal("越界父目录应被拒绝")
	}
	if err := DeleteIn(root, ""); err == nil {
		t.Fatal("不应允许删除共享根目录")
	}

	if err := DeleteIn(root, "docs"); err != nil {
		t.Fatalf("DeleteIn 失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "docs")); !os.IsNotExist(err) {
		t.Fatalf("目录未删除: %v", err)
	}
}
