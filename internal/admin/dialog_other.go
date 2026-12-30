//go:build !windows

package admin

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
)

func browseFolder(_ context.Context) (string, bool, error) {
	return "", false, errors.New("当前系统暂不支持弹窗选择，请直接粘贴文件夹路径")
}

func openFolder(dir string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", dir).Start()
	}
	return exec.Command("xdg-open", dir).Start()
}
