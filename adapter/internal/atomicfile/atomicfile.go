// Package atomicfile 原子地替换文件内容：先写临时文件并落盘，再改名。
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write 替换 path 的内容。失败时原文件保持不变。
func Write(path string, raw []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}
