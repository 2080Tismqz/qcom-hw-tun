package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

//go:embed ui.html
var uiHTML []byte

const appVersion = "1.0.0"

func main() {
	// Dispatch CLI subcommands before daemon flags (status, start, stop, restart, bind, test, logs, routes, config, help)
	if len(os.Args) > 1 && runCLI(os.Args[1:], "192.168.225.1:8080", "127.0.0.1:18080") {
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
	}

	listenAddr := flag.String("listen", "127.0.0.1:18080", "Local Web UI listen address")
	deviceAddr := flag.String("device", "192.168.225.1:8080", "Qualcomm Modem device Web API address")
	relayPort := flag.Int("relay-port", 10880, "Built-in host SOCKS5 relay port")
	chainAddr := flag.String("chain", "", "Optional upstream SOCKS5 proxy on host (e.g. 127.0.0.1:2080)")
	outIP := flag.String("out-ip", "", "Optional host physical NIC IPv4 for outbound binding (prevents routing loop)")
	noBrowser := flag.Bool("no-browser", false, "Do not auto-open browser on startup")
	flag.Parse()

	relay := NewSocksRelay(fmt.Sprintf("0.0.0.0:%d", *relayPort), *chainAddr)
	if *outIP != "" {
		relay.SetOutIP(*outIP)
	}
	if err := relay.Start(); err != nil {
		log.Printf("[WARN] SOCKS5 relay on :%d failed: %v", *relayPort, err)
	} else {
		log.Printf("[OK] Host SOCKS5 relay listening on 0.0.0.0:%d (chain=%q)", *relayPort, *chainAddr)
	}

	httpClient := &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			Proxy: nil, // Always connect directly to 192.168.225.1, never via host proxy
		},
	}
	clashBase := "http://" + strings.Split(*deviceAddr, ":")[0] + ":9090"
	store := NewNodeStore()

	syncDeviceTime := func() bool {
		u := fmt.Sprintf("http://%s/cgi-bin/api.sh?action=set_time&ts=%d", *deviceAddr, time.Now().Unix())
		resp, err := httpClient.Get(u)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode == 200
	}

	// Background auto-clock sync: sync immediately on startup, retry every 15s while offline/replugged, re-sync every 5m when online
	go func() {
		synced := false
		for {
			if syncDeviceTime() {
				if !synced {
					log.Printf("[OK] Synced host clock to Qualcomm Modem (%s)", time.Now().UTC().Format(time.RFC3339))
				}
				synced = true
				time.Sleep(5 * time.Minute)
			} else {
				synced = false
				time.Sleep(15 * time.Second)
			}
		}
	}()

	syncNodesToDevice := func() (bool, string) {
		_ = syncDeviceTime()
		nodes, active, _ := store.List()
		hostIP, _ := detectUSBSubnetIP()
		if hostIP == "" {
			hostIP = "192.168.225.100"
		}
		cfgBytes, err := BuildSingBoxConfig(nodes, active, hostIP, *relayPort)
		if err != nil {
			return false, err.Error()
		}
		resp, err := httpClient.Post("http://"+*deviceAddr+"/cgi-bin/api.sh?action=save_config", "application/json", bytes.NewReader(cfgBytes))
		if err != nil {
			return false, "连接模组失败: " + err.Error()
		}
		defer resp.Body.Close()
		var res map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			return false, "解析模组响应失败: " + err.Error()
		}
		if ok, _ := res["ok"].(bool); !ok {
			return false, fmt.Sprint(res["error"])
		}
		return true, fmt.Sprintf("已同步 %d 个节点到模组并生效", len(nodes))
	}

	mux := http.NewServeMux()

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(uiHTML)
	})

	// Host + Device combined status
	mux.HandleFunc("/api/host/status", func(w http.ResponseWriter, r *http.Request) {
		usbIP, usbIf := detectUSBSubnetIP()
		devOnline := false
		var devStatus any
		resp, err := httpClient.Get("http://" + *deviceAddr + "/cgi-bin/api.sh?action=status")
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 200 {
				var m map[string]any
				if json.NewDecoder(resp.Body).Decode(&m) == nil {
					devOnline = true
					devStatus = m
				}
			}
		}
		writeJSON(w, map[string]any{
			"app_version":   appVersion,
			"os":            runtime.GOOS + "/" + runtime.GOARCH,
			"device_addr":   *deviceAddr,
			"device_online": devOnline,
			"device":        devStatus,
			"host_usb_ip":   usbIP,
			"host_usb_if":   usbIf,
			"host_ifaces":   listHostOutboundIfaces(),
			"relay_port":    *relayPort,
			"relay":         relay.Stats(),
			"takeover":      globalTakeover.Status(),
		})
	})

	// Master one-click ON/OFF switch: starts/stops device sing-box AND enables/disables host split routes safely
	mux.HandleFunc("/api/host/power", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			On bool `json:"on"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if body.On {
			_ = syncDeviceTime()
			resp, err := httpClient.Get("http://" + *deviceAddr + "/cgi-bin/api.sh?action=start")
			if err != nil {
				writeJSON(w, map[string]any{"ok": false, "error": "模组未连接或网卡被禁用，请先启用 USB 网卡后重试"})
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if err := globalTakeover.Enable(); err != nil {
				writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "takeover": globalTakeover.Status()})
				return
			}
			writeJSON(w, map[string]any{"ok": true, "msg": "已启动模组内核并开启全机透明代理", "takeover": true})
		} else {
			// Always remove host takeover routes FIRST so normal internet restores immediately
			globalTakeover.Disable()
			if resp, err := httpClient.Get("http://" + *deviceAddr + "/cgi-bin/api.sh?action=stop"); err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			stillOn := globalTakeover.Status()
			if stillOn {
				writeJSON(w, map[string]any{"ok": false, "error": "内核已停止，但取消了管理员授权未能清除系统路由，请再点一次“停止代理”并在 UAC 弹窗点“是”", "takeover": true})
				return
			}
			writeJSON(w, map[string]any{"ok": true, "msg": "已停止代理并恢复本机直连上网", "takeover": false})
		}
	})

	// Global transparent route takeover (0.0.0.0/1 + 128.0.0.0/1 -> 192.168.225.1)
	mux.HandleFunc("/api/host/takeover", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Enable bool `json:"enable"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		if body.Enable {
			if err := globalTakeover.Enable(); err != nil {
				writeJSON(w, map[string]any{"ok": false, "error": err.Error(), "takeover": false})
				return
			}
			writeJSON(w, map[string]any{"ok": true, "msg": "已开启全局透明接管 (0.0.0.0/1 + 128.0.0.0/1 → 192.168.225.1)", "takeover": true})
		} else {
			globalTakeover.Disable()
			writeJSON(w, map[string]any{"ok": true, "msg": "已关闭全局透明接管并还原系统路由", "takeover": false})
		}
	})

	// Node list
	mux.HandleFunc("/api/nodes", func(w http.ResponseWriter, r *http.Request) {
		nodes, active, subURL := store.List()
		writeJSON(w, map[string]any{"nodes": nodes, "active": active, "sub_url": subURL})
	})

	// Import share links / Base64 / Subscription URL
	mux.HandleFunc("/api/nodes/import", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Text    string `json:"text"`
			Replace bool   `json:"replace"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		parsed, subURL, err := ImportFromText(body.Text)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		added := store.AddNodes(parsed, subURL, body.Replace)
		ok, syncMsg := syncNodesToDevice()
		nodes, active, _ := store.List()
		writeJSON(w, map[string]any{
			"ok":     ok,
			"added":  added,
			"msg":    fmt.Sprintf("导入 %d 个节点；%s", added, syncMsg),
			"error":  func() string { if ok { return "" }; return syncMsg }(),
			"nodes":  nodes,
			"active": active,
		})
	})

	// Force sync nodes to Qualcomm Modem
	mux.HandleFunc("/api/nodes/sync", func(w http.ResponseWriter, r *http.Request) {
		ok, msg := syncNodesToDevice()
		writeJSON(w, map[string]any{"ok": ok, "msg": msg, "error": func() string { if ok { return "" }; return msg }()})
	})

	// Instant hot-switch active node via Clash API (falls back to sync if needed)
	mux.HandleFunc("/api/nodes/select", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Name == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "invalid node name"})
			return
		}
		store.SetActive(body.Name)
		p, _ := json.Marshal(map[string]string{"name": body.Name})
		req, _ := http.NewRequest(http.MethodPut, clashBase+"/proxies/PROXY", bytes.NewReader(p))
		req.Header.Set("Content-Type", "application/json")
		resp, err := httpClient.Do(req)
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode == 204 || resp.StatusCode == 200 {
				writeJSON(w, map[string]any{"ok": true, "msg": "已无重启秒切节点: " + body.Name, "active": body.Name})
				return
			}
		}
		// Fallback: sync config.json to device
		ok, msg := syncNodesToDevice()
		writeJSON(w, map[string]any{"ok": ok, "msg": "已切换并同步节点: " + body.Name, "error": func() string { if ok { return "" }; return msg }(), "active": body.Name})
	})

	// Delete single node or clear all
	mux.HandleFunc("/api/nodes/delete", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name  string `json:"name"`
			Clear bool   `json:"clear"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Clear {
			store.Clear()
		} else if body.Name != "" {
			store.DeleteNode(body.Name)
		}
		ok, msg := syncNodesToDevice()
		nodes, active, _ := store.List()
		writeJSON(w, map[string]any{"ok": ok, "msg": msg, "nodes": nodes, "active": active})
	})

	// Delay test via Clash API
	mux.HandleFunc("/api/nodes/delay", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		if name == "" {
			writeJSON(w, map[string]any{"ok": false, "delay": -1})
			return
		}
		testURL := clashBase + "/proxies/" + url.PathEscape(name) + "/delay?timeout=5000&url=" + url.QueryEscape("http://www.gstatic.com/generate_204")
		resp, err := httpClient.Get(testURL)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "delay": -1, "error": err.Error()})
			return
		}
		defer resp.Body.Close()
		var res map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&res)
		if d, ok := res["delay"]; ok {
			writeJSON(w, map[string]any{"ok": true, "delay": d})
		} else {
			writeJSON(w, map[string]any{"ok": false, "delay": -1, "error": fmt.Sprint(res["message"])})
		}
	})

	// Update host relay upstream chain & outbound NIC
	mux.HandleFunc("/api/host/relay", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Chain string `json:"chain"`
			OutIP string `json:"out_ip"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		relay.SetChain(strings.TrimSpace(body.Chain))
		relay.SetOutIP(strings.TrimSpace(body.OutIP))
		writeJSON(w, map[string]any{"ok": true, "msg": "Host relay updated", "relay": relay.Stats()})
	})

	// One-click bind: set host relay chain/out_ip AND push bridge config to Qualcomm Modem
	mux.HandleFunc("/api/host/bind", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Chain  string `json:"chain"`
			OutIP  string `json:"out_ip"`
			HostIP string `json:"host_ip"`
			DhcpGw string `json:"dhcp_gw"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		relay.SetChain(strings.TrimSpace(body.Chain))
		relay.SetOutIP(strings.TrimSpace(body.OutIP))
		hostIP := strings.TrimSpace(body.HostIP)
		if hostIP == "" {
			hostIP, _ = detectUSBSubnetIP()
		}
		if hostIP == "" {
			writeJSON(w, map[string]any{"ok": false, "error": "未检测到宿主机 192.168.225.x 网卡 IP，请先确认 USB 网卡已分配地址或手动填写"})
			return
		}
		dgw := body.DhcpGw
		if dgw == "" {
			dgw = "0"
		}
		payload, _ := json.Marshal(map[string]any{
			"type":    "socks",
			"host":    hostIP,
			"port":    *relayPort,
			"dhcp_gw": dgw,
		})
		resp, err := httpClient.Post("http://"+*deviceAddr+"/cgi-bin/api.sh?action=apply_bridge", "application/json", bytes.NewReader(payload))
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "连接模组失败: " + err.Error()})
			return
		}
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.Copy(w, resp.Body)
	})

	// Proxy device API actions (/api/device?action=...)
	mux.HandleFunc("/api/device", func(w http.ResponseWriter, r *http.Request) {
		action := r.URL.Query().Get("action")
		if action == "stop" {
			globalTakeover.Disable()
		}
		target := "http://" + *deviceAddr + "/cgi-bin/api.sh?action=" + action
		var req *http.Request
		var err error
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(r.Body)
			req, err = http.NewRequest(http.MethodPost, target, bytes.NewReader(data))
		} else {
			req, err = http.NewRequest(http.MethodGet, target, nil)
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "error": "设备离线或不可达: " + err.Error()})
			return
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})

	url := "http://" + *listenAddr
	if strings.HasPrefix(*listenAddr, ":") {
		url = "http://127.0.0.1" + *listenAddr
	}
	log.Printf("[OK] Qcom HW-TUN Host Manager v%s", appVersion)
	log.Printf("[OK] Web Console: %s (Device: http://%s)", url, *deviceAddr)
	if !*noBrowser {
		go func() {
			time.Sleep(400 * time.Millisecond)
			openBrowser(url)
		}()
	}
	go func() {
		if err := http.ListenAndServe(*listenAddr, mux); err != nil {
			log.Fatal(err)
		}
	}()
	runTray(url, *deviceAddr)
}

func detectUSBSubnetIP() (string, string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				ip := ipnet.IP.To4().String()
				if strings.HasPrefix(ip, "192.168.225.") {
					return ip, iface.Name
				}
			}
		}
	}
	return "", ""
}

func listHostOutboundIfaces() []map[string]string {
	var res []map[string]string
	ifaces, err := net.Interfaces()
	if err != nil {
		return res
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				ip := ipnet.IP.To4().String()
				if strings.HasPrefix(ip, "192.168.225.") || strings.HasPrefix(ip, "169.254.") || strings.HasPrefix(ip, "127.") {
					continue
				}
				res = append(res, map[string]string{"name": iface.Name, "ip": ip})
			}
		}
	}
	return res
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "linux":
		_ = exec.Command("xdg-open", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	}
}
