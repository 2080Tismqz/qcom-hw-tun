package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func runCLI(args []string, deviceAddr, localAPI string) bool {
	if len(args) == 0 {
		return false
	}
	sub := args[0]
	if strings.HasPrefix(sub, "-") || sub == "serve" {
		return false
	}

	client := &http.Client{
		Timeout:   6 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}

	switch sub {
	case "help", "-h", "--help":
		printCLIHelp()
		return true

	case "status":
		usbIP, usbIf := detectUSBSubnetIP()
		fmt.Printf("Host USB : %s (%s)\n", fallback(usbIP, "not found"), fallback(usbIf, "-"))
		// Check local daemon relay if running
		if r, err := client.Get("http://" + localAPI + "/api/host/status"); err == nil {
			defer r.Body.Close()
			var hs map[string]any
			if json.NewDecoder(r.Body).Decode(&hs) == nil {
				if rel, ok := hs["relay"].(map[string]any); ok {
					fmt.Printf("Relay    : running=%v listen=%v out_ip=%q chain=%q active=%v total=%v up=%vB down=%vB\n",
						rel["running"], rel["listen"], rel["out_ip"], rel["chain"], rel["active_conns"], rel["total_conns"], rel["bytes_up"], rel["bytes_down"])
				}
			}
		} else {
			fmt.Println("Relay    : host manager not running on", localAPI)
		}
		resp, err := client.Get("http://" + deviceAddr + "/cgi-bin/api.sh?action=status")
		if err != nil {
			fmt.Printf("Device   : OFFLINE (%v)\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		var d map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&d)
		fmt.Printf("Device   : ONLINE (%s)\n", deviceAddr)
		fmt.Printf("sing-box : running=%v pid=%v %v\n", d["running"], d["pid"], d["version"])
		fmt.Printf("TUN      : %v (RX=%vB TX=%vB)\n", d["tun_ip"], d["tun_rx"], d["tun_tx"])
		fmt.Printf("Upstream : %v://%v:%v (dhcp_gw=%v)\n", d["upstream_type"], d["upstream_host"], d["upstream_port"], d["dhcp_gw"])
		fmt.Printf("System   : RAM %v/%v MB | Temp %v°C | Uptime %vs\n", d["mem_free_mb"], d["mem_total_mb"], d["temp_c"], d["uptime_s"])
		return true

	case "start", "stop", "restart":
		resp, err := client.Get("http://" + deviceAddr + "/cgi-bin/api.sh?action=" + sub)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		fmt.Println(strings.TrimSpace(string(b)))
		return true

	case "logs", "routes", "config":
		act := sub
		if sub == "config" {
			act = "get_config"
		}
		resp, err := client.Get("http://" + deviceAddr + "/cgi-bin/api.sh?action=" + act)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(os.Stdout, resp.Body)
		return true

	case "bind":
		fs := flag.NewFlagSet("bind", flag.ExitOnError)
		chain := fs.String("chain", "", "Upstream SOCKS5 on host (e.g. 127.0.0.1:2080; empty=direct)")
		outIP := fs.String("out-ip", "", "Host physical NIC IPv4 to bind outbound traffic (e.g. 172.16.48.71 or 192.168.2.102)")
		hostIP := fs.String("host-ip", "", "Host USB IP (auto-detected if empty)")
		gw := fs.String("gw", "0", "USB DHCP gateway mode (0=safe, 1=transparent gateway)")
		_ = fs.Parse(args[1:])

		payload, _ := json.Marshal(map[string]string{
			"chain":   *chain,
			"out_ip":  *outIP,
			"host_ip": *hostIP,
			"dhcp_gw": *gw,
		})
		resp, err := client.Post("http://"+localAPI+"/api/host/bind", "application/json", bytes.NewReader(payload))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error calling host manager (%s): %v\n", localAPI, err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		fmt.Println(strings.TrimSpace(string(b)))
		return true

	case "test":
		fs := flag.NewFlagSet("test", flag.ExitOnError)
		proxyURL := fs.String("proxy", "http://192.168.225.1:7890", "Qualcomm Modem mixed proxy URL")
		targetURL := fs.String("url", "https://api.ipify.org?format=json", "Target URL to fetch via Qualcomm Modem")
		_ = fs.Parse(args[1:])

		pu, err := url.Parse(*proxyURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Invalid proxy URL: %v\n", err)
			os.Exit(1)
		}
		tc := &http.Client{
			Timeout:   12 * time.Second,
			Transport: &http.Transport{Proxy: http.ProxyURL(pu)},
		}
		t0 := time.Now()
		resp, err := tc.Get(*targetURL)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[FAIL] Proxy test via %s failed: %v\n", *proxyURL, err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("[OK] HTTP %d via %s in %dms\nResponse: %s\n", resp.StatusCode, *proxyURL, time.Since(t0).Milliseconds(), strings.TrimSpace(string(body)))
		return true

	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\n\n", sub)
		printCLIHelp()
		os.Exit(2)
		return true
	}
}

func fallback(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func printCLIHelp() {
	fmt.Println(`Qcom HW-TUN Manager & CLI v` + appVersion + `

Usage:
  qcom-hw-tun-cli <command> [flags]

Commands:
  status                         Show host USB IP, relay stats, and Qualcomm Modem sing-box/TUN status
  start | stop | restart         Control sing-box core on Qualcomm Modem
  bind [--chain 127.0.0.1:2080]  Bind host relay -> Qualcomm Modem (--gw 0|1)
  test [--proxy http://192.168.225.1:7890] [--url https://api.ipify.org?format=json]
                                 End-to-end proxy connectivity test through Qualcomm Modem
  logs                           Show Qualcomm Modem sing-box logs
  routes                         Show Qualcomm Modem IP addresses, routes, and NAT rules
  config                         Print active sing-box config.json on Qualcomm Modem
  serve [flags]                  Run host Web UI + SOCKS5 relay daemon`)
}
