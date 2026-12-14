package main

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
)

type RouteTakeover struct {
	mu      sync.Mutex
	enabled bool
	gateway string
}

var globalTakeover = &RouteTakeover{gateway: "192.168.225.1"}

func (t *RouteTakeover) probeActive() bool {
	if runtime.GOOS == "windows" {
		out, err := exec.Command("route", "print", "0.0.0.0").CombinedOutput()
		if err != nil {
			return t.enabled
		}
		s := string(out)
		return strings.Contains(s, "128.0.0.0") && strings.Contains(s, t.gateway)
	}
	if runtime.GOOS == "linux" {
		out, err := exec.Command("ip", "route", "show", "0.0.0.0/1").CombinedOutput()
		if err != nil {
			return t.enabled
		}
		return strings.Contains(string(out), t.gateway)
	}
	return t.enabled
}

func (t *RouteTakeover) Status() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.enabled = t.probeActive()
	return t.enabled
}

func (t *RouteTakeover) Enable() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if runtime.GOOS == "windows" {
		// Split-default 0.0.0.0/1 + 128.0.0.0/1 beats 0.0.0.0/0 on any physical NIC (exact same technique as v2ray TUN)
		out1, err1 := exec.Command("route", "add", "0.0.0.0", "mask", "128.0.0.0", t.gateway, "metric", "1").CombinedOutput()
		if err1 != nil && !strings.Contains(string(out1), "already exists") {
			// Not running as Administrator -> trigger a single Windows UAC prompt to add both routes cleanly
			psCmd := fmt.Sprintf(
				"Start-Process -FilePath cmd.exe -ArgumentList '/c route add 0.0.0.0 mask 128.0.0.0 %s metric 1 & route add 128.0.0.0 mask 128.0.0.0 %s metric 1' -Verb RunAs -WindowStyle Hidden -Wait",
				t.gateway, t.gateway,
			)
			if err := exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", psCmd).Run(); err != nil {
				return fmt.Errorf("已取消管理员授权，未能开启全局接管（请在 UAC 弹窗点击“是”，或右键以管理员身份运行本程序）")
			}
			// Verify the split-default routes were actually installed
			chk, _ := exec.Command("route", "print", "0.0.0.0").CombinedOutput()
			if !strings.Contains(string(chk), "128.0.0.0") || !strings.Contains(string(chk), t.gateway) {
				return fmt.Errorf("系统路由写入未生效，请右键以管理员身份运行本程序后重试")
			}
			t.enabled = true
			return nil
		}
		if out2, err2 := exec.Command("route", "add", "128.0.0.0", "mask", "128.0.0.0", t.gateway, "metric", "1").CombinedOutput(); err2 != nil && !strings.Contains(string(out2), "already exists") {
			_ = exec.Command("route", "delete", "0.0.0.0", "mask", "128.0.0.0", t.gateway).Run()
			return fmt.Errorf("添加 128.0.0.0/1 路由失败，请以管理员身份运行后重试")
		}
	} else if runtime.GOOS == "linux" {
		if out, err := exec.Command("ip", "route", "replace", "0.0.0.0/1", "via", t.gateway).CombinedOutput(); err != nil {
			return fmt.Errorf("需要 root/CAP_NET_ADMIN 权限: %s (%v)", strings.TrimSpace(string(out)), err)
		}
		if out, err := exec.Command("ip", "route", "replace", "128.0.0.0/1", "via", t.gateway).CombinedOutput(); err != nil {
			_ = exec.Command("ip", "route", "del", "0.0.0.0/1", "via", t.gateway).Run()
			return fmt.Errorf("添加 128.0.0.0/1 失败: %s (%v)", strings.TrimSpace(string(out)), err)
		}
	}
	t.enabled = true
	return nil
}

func (t *RouteTakeover) Disable() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if runtime.GOOS == "windows" {
		err1 := exec.Command("route", "delete", "0.0.0.0", "mask", "128.0.0.0", t.gateway).Run()
		err2 := exec.Command("route", "delete", "128.0.0.0", "mask", "128.0.0.0", t.gateway).Run()
		if err1 != nil || err2 != nil {
			chk, _ := exec.Command("route", "print", "0.0.0.0").CombinedOutput()
			if strings.Contains(string(chk), "128.0.0.0") && strings.Contains(string(chk), t.gateway) {
				psCmd := fmt.Sprintf(
					"Start-Process -FilePath cmd.exe -ArgumentList '/c route delete 0.0.0.0 mask 128.0.0.0 %s & route delete 128.0.0.0 mask 128.0.0.0 %s' -Verb RunAs -WindowStyle Hidden -Wait",
					t.gateway, t.gateway,
				)
				_ = exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", psCmd).Run()
			}
		}
	} else if runtime.GOOS == "linux" {
		_ = exec.Command("ip", "route", "del", "0.0.0.0/1", "via", t.gateway).Run()
		_ = exec.Command("ip", "route", "del", "128.0.0.0/1", "via", t.gateway).Run()
	}
	t.enabled = false
}
