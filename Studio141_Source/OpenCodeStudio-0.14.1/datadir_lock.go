package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Only the owning application process locks its storage. Browser/secondary
// windows share the owner's API and never open another writer. Keep the file
// on disk: deleting a locked file could create a second independently locked inode.
func acquireDataDir(root string) (func(), error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(root, "studio.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockDataFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("无法独占 Studio 数据目录（可能已启动另一个版本，请先关闭）：%w", err)
	}
	return func() { _ = f.Close() }, nil
}
