//go:build windows

package admin

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

const createNoWindow = 0x08000000

// browseFolder opens the native Windows folder picker dialog and returns the selected path.
func browseFolder(ctx context.Context) (string, bool, error) {
	script := `
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Windows.Forms
$f = New-Object System.Windows.Forms.Form
$f.TopMost = $true
$f.StartPosition = 'CenterScreen'
$f.Width = 0
$f.Height = 0
$f.ShowInTaskbar = $false
$dlg = New-Object System.Windows.Forms.FolderBrowserDialog
$dlg.Description = '选择存放本地模型（.gguf）的文件夹'
$dlg.ShowNewFolderButton = $true
$res = $dlg.ShowDialog($f)
$f.Dispose()
if ($res -eq [System.Windows.Forms.DialogResult]::OK) {
  [Console]::Out.Write($dlg.SelectedPath)
}
`
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "powershell", "-NoProfile", "-STA", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", false, fmt.Errorf("打开文件夹选择框失败：%w（%s）", err, strings.TrimSpace(stderr.String()))
	}
	selected := strings.TrimSpace(stdout.String())
	if selected == "" {
		return "", true, nil
	}
	return selected, false, nil
}

// openFolder ensures dir exists and opens it in Windows Explorer.
func openFolder(dir string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	cmd := exec.Command("explorer.exe", dir)
	return cmd.Start()
}
