// Package maintenance runs the package-manager update shared by classic
// clients and the standalone Go process.
package maintenance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/0xforee/nas-tools/backend/internal/organization"
)

var ErrManualUpdate = errors.New("请更新容器镜像或完整发行包。源码安装请同时更新代码并重新构建前端、Go 服务和数据库工具。")

// Containers on DSM use image updates just like containers on other hosts.
func packageUpdater() (string, error) {
	if runtime.GOOS != "linux" {
		return "", ErrManualUpdate
	}
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return "", ErrManualUpdate
		}
	}
	root, err := filepath.EvalSymlinks("/var/packages/NASTool/target")
	if err != nil {
		return "", ErrManualUpdate
	}
	// A source checkout on the same NAS must not update a separate package.
	// Frozen classic packages unpack their helper beneath a temporary path,
	// so also check the executable which launched the helper.
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	parent, _ := os.Readlink(filepath.Join("/proc", strconv.Itoa(os.Getppid()), "exe"))
	if !packageOwnsExecutable(root, self) && !packageOwnsExecutable(root, parent) {
		return "", ErrManualUpdate
	}
	for _, p := range []string{filepath.Join(root, "bin", "nastool"), "/usr/local/bin/nastool", "/usr/local/sbin/nastool"} {
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("未找到群晖套件的 nastool 更新程序")
}

func packageOwnsExecutable(root, binary string) bool {
	if !filepath.IsAbs(binary) {
		return false
	}
	path, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// The package command may also have been started by DSM outside our lock.
func updateRunning(procRoot string) (bool, error) {
	processes, err := os.ReadDir(procRoot)
	if err != nil {
		return false, err
	}
	for _, p := range processes {
		if _, err := strconv.Atoi(p.Name()); err != nil || !p.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procRoot, p.Name(), "cmdline"))
		if err != nil {
			// The process may have exited or belong to another account.
			continue
		}
		args := bytes.Split(raw, []byte{0})
		for i := 0; i < 2 && i+1 < len(args); i++ {
			if filepath.Base(string(args[i])) == "nastool" && string(args[i+1]) == "update" {
				return true, nil
			}
		}
	}
	return false, nil
}

func Update(ctx context.Context, configPath string) (bool, error) {
	program, err := packageUpdater()
	if err != nil {
		return false, err
	}
	return updatePackage(ctx, configPath, program, "/proc")
}

func updatePackage(ctx context.Context, configPath, program, procRoot string) (bool, error) {
	locks, err := organization.OpenJobLocks(configPath)
	if err != nil {
		return false, err
	}
	guard, err := locks.AcquireJob(ctx, "synology-package-update")
	if errors.Is(err, organization.ErrBusy) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer guard.Close()
	running, err := updateRunning(procRoot)
	if err != nil || running {
		return false, err
	}
	if err := exec.CommandContext(ctx, program, "update").Run(); err != nil {
		return false, errors.New("群晖套件升级失败，请检查套件日志")
	}
	return true, nil
}

func UpdateCommand(ctx context.Context, configPath string, out io.Writer) error {
	restart, err := Update(ctx, configPath)
	result := map[string]any{"code": 0, "restart": restart}
	if err != nil {
		result["code"] = 1
		result["msg"] = err.Error()
	}
	return json.NewEncoder(out).Encode(result)
}
