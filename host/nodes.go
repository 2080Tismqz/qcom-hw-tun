package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Node struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Type     string         `json:"type"`
	Server   string         `json:"server"`
	Port     int            `json:"port"`
	RawURI   string         `json:"raw_uri,omitempty"`
	Outbound map[string]any `json:"outbound"`
}

type NodeStore struct {
	mu       sync.RWMutex
	path     string
	Nodes    []Node `json:"nodes"`
	Active   string `json:"active"`
	SubURL   string `json:"sub_url"`
	DhcpGw   string `json:"dhcp_gw"`
}

func NewNodeStore() *NodeStore {
	cfgDir, err := os.UserConfigDir()
	if err != nil || cfgDir == "" {
		cfgDir = "."
	}
	dir := filepath.Join(cfgDir, "qcom-hw-tun")
	_ = os.MkdirAll(dir, 0o755)
	ns := &NodeStore{
		path:   filepath.Join(dir, "nodes.json"),
		DhcpGw: "1",
	}
	ns.Load()
	return ns
}

func (s *NodeStore) Load() {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	_ = json.Unmarshal(b, s)
}

func (s *NodeStore) Save() {
	s.mu.RLock()
	b, err := json.MarshalIndent(s, "", "  ")
	s.mu.RUnlock()
	if err == nil {
		_ = os.WriteFile(s.path, b, 0o644)
	}
}

func (s *NodeStore) List() ([]Node, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cp := make([]Node, len(s.Nodes))
	copy(cp, s.Nodes)
	return cp, s.Active, s.SubURL
}

func (s *NodeStore) AddNodes(newNodes []Node, subURL string, replace bool) int {
	s.mu.Lock()
	if replace {
		s.Nodes = nil
	}
	if subURL != "" {
		s.SubURL = subURL
	}
	used := map[string]bool{}
	for _, n := range s.Nodes {
		used[n.Name] = true
	}
	added := 0
	for _, n := range newNodes {
		base := sanitizeTag(n.Name)
		if base == "" {
			base = fmt.Sprintf("%s-%s:%d", n.Type, n.Server, n.Port)
		}
		name := base
		idx := 2
		for used[name] || name == "PROXY" || name == "direct" || name == "host-relay" || name == "dns-out" {
			name = fmt.Sprintf("%s-%d", base, idx)
			idx++
		}
		used[name] = true
		n.Name = name
		n.ID = name
		n.Outbound["tag"] = name
		s.Nodes = append(s.Nodes, n)
		added++
	}
	if s.Active == "" && len(s.Nodes) > 0 {
		s.Active = s.Nodes[0].Name
	}
	s.mu.Unlock()
	s.Save()
	return added
}

func (s *NodeStore) DeleteNode(name string) {
	s.mu.Lock()
	out := make([]Node, 0, len(s.Nodes))
	for _, n := range s.Nodes {
		if n.Name != name {
			out = append(out, n)
		}
	}
	s.Nodes = out
	if s.Active == name {
		if len(out) > 0 {
			s.Active = out[0].Name
		} else {
			s.Active = ""
		}
	}
	s.mu.Unlock()
	s.Save()
}

func (s *NodeStore) Clear() {
	s.mu.Lock()
	s.Nodes = nil
	s.Active = ""
	s.mu.Unlock()
	s.Save()
}

func (s *NodeStore) SetActive(name string) {
	s.mu.Lock()
	s.Active = name
	s.mu.Unlock()
	s.Save()
}

func sanitizeTag(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\"", "")
	if len(s) > 48 {
		s = s[:48]
	}
	return s
}

// ImportFromText parses share links, base64 subscription text, or fetches http(s) subscription URLs.
func ImportFromText(input string) ([]Node, string, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return nil, "", fmt.Errorf("输入内容为空")
	}
	subURL := ""
	if (strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://")) && !strings.Contains(trimmed, "\n") {
		subURL = trimmed
		client := &http.Client{Timeout: 15 * time.Second}
		req, err := http.NewRequest("GET", subURL, nil)
		if err != nil {
			return nil, subURL, err
		}
		req.Header.Set("User-Agent", "sing-box/1.10.7")
		resp, err := client.Do(req)
		if err != nil {
			return nil, subURL, fmt.Errorf("拉取订阅失败: %v", err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		if err != nil {
			return nil, subURL, err
		}
		trimmed = strings.TrimSpace(string(body))
	}

	// If no known scheme is present, try Base64 decode
	if !containsScheme(trimmed) {
		if dec, err := decodeB64Flexible(trimmed); err == nil && containsScheme(dec) {
			trimmed = dec
		}
	}

	var nodes []Node
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if n, err := parseShareURI(line); err == nil {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		return nil, subURL, fmt.Errorf("未识别到有效节点链接（支持 vless/vmess/trojan/ss/hy2/socks/http 或 Base64 订阅）")
	}
	return nodes, subURL, nil
}

func containsScheme(s string) bool {
	for _, p := range []string{"vless://", "vmess://", "trojan://", "ss://", "hysteria2://", "hy2://", "socks5://", "socks://", "http://"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func decodeB64Flexible(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	b, err := base64.StdEncoding.DecodeString(s)
	return string(b), err
}

func parseShareURI(uri string) (Node, error) {
	switch {
	case strings.HasPrefix(uri, "vless://"):
		return parseVLESS(uri)
	case strings.HasPrefix(uri, "vmess://"):
		return parseVMess(uri)
	case strings.HasPrefix(uri, "trojan://"):
		return parseTrojan(uri)
	case strings.HasPrefix(uri, "ss://"):
		return parseSS(uri)
	case strings.HasPrefix(uri, "hysteria2://"), strings.HasPrefix(uri, "hy2://"):
		return parseHy2(uri)
	case strings.HasPrefix(uri, "socks5://"), strings.HasPrefix(uri, "socks://"):
		return parseSocksOrHTTP(uri, "socks")
	case strings.HasPrefix(uri, "http://"):
		return parseSocksOrHTTP(uri, "http")
	default:
		return Node{}, fmt.Errorf("unsupported scheme")
	}
}

func parseVLESS(uri string) (Node, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return Node{}, err
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())
	if host == "" || port == 0 {
		return Node{}, fmt.Errorf("invalid vless host/port")
	}
	q := u.Query()
	name, _ := url.QueryUnescape(u.Fragment)
	if name == "" {
		name = "VLESS-" + host
	}
	ob := map[string]any{
		"type":        "vless",
		"server":      host,
		"server_port": port,
		"uuid":        u.User.Username(),
	}
	if flow := q.Get("flow"); flow != "" {
		ob["flow"] = flow
	}
	sec := q.Get("security")
	if sec == "tls" || sec == "reality" {
		tlsObj := map[string]any{
			"enabled":     true,
			"server_name": firstNonEmpty(q.Get("sni"), q.Get("host"), host),
		}
		if q.Get("allowInsecure") == "1" || q.Get("insecure") == "1" {
			tlsObj["insecure"] = true
		}
		if fp := q.Get("fp"); fp != "" {
			tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if sec == "reality" {
			tlsObj["reality"] = map[string]any{
				"enabled":    true,
				"public_key": q.Get("pbk"),
				"short_id":   q.Get("sid"),
			}
			if _, ok := tlsObj["utls"]; !ok {
				tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": "chrome"}
			}
		}
		ob["tls"] = tlsObj
	}
	applyTransport(ob, q.Get("type"), q.Get("path"), q.Get("host"), q.Get("serviceName"))
	return Node{Name: name, Type: "vless", Server: host, Port: port, RawURI: uri, Outbound: ob}, nil
}

func parseVMess(uri string) (Node, error) {
	raw, err := decodeB64Flexible(strings.TrimPrefix(uri, "vmess://"))
	if err != nil {
		return Node{}, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return Node{}, err
	}
	host := strVal(m["add"])
	port, _ := strconv.Atoi(strVal(m["port"]))
	if host == "" || port == 0 {
		return Node{}, fmt.Errorf("invalid vmess")
	}
	name := firstNonEmpty(strVal(m["ps"]), "VMess-"+host)
	aid, _ := strconv.Atoi(strVal(m["aid"]))
	sec := firstNonEmpty(strVal(m["scy"]), "auto")
	ob := map[string]any{
		"type":        "vmess",
		"server":      host,
		"server_port": port,
		"uuid":        strVal(m["id"]),
		"alter_id":    aid,
		"security":    sec,
	}
	if strVal(m["tls"]) == "tls" {
		ob["tls"] = map[string]any{
			"enabled":     true,
			"server_name": firstNonEmpty(strVal(m["sni"]), strVal(m["host"]), host),
		}
	}
	applyTransport(ob, strVal(m["net"]), strVal(m["path"]), strVal(m["host"]), strVal(m["path"]))
	return Node{Name: name, Type: "vmess", Server: host, Port: port, RawURI: uri, Outbound: ob}, nil
}

func parseTrojan(uri string) (Node, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return Node{}, err
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())
	if host == "" || port == 0 {
		return Node{}, fmt.Errorf("invalid trojan")
	}
	q := u.Query()
	name, _ := url.QueryUnescape(u.Fragment)
	if name == "" {
		name = "Trojan-" + host
	}
	tlsObj := map[string]any{
		"enabled":     true,
		"server_name": firstNonEmpty(q.Get("sni"), q.Get("peer"), host),
	}
	if q.Get("allowInsecure") == "1" || q.Get("insecure") == "1" {
		tlsObj["insecure"] = true
	}
	ob := map[string]any{
		"type":        "trojan",
		"server":      host,
		"server_port": port,
		"password":    u.User.Username(),
		"tls":         tlsObj,
	}
	applyTransport(ob, q.Get("type"), q.Get("path"), q.Get("host"), q.Get("serviceName"))
	return Node{Name: name, Type: "trojan", Server: host, Port: port, RawURI: uri, Outbound: ob}, nil
}

func parseSS(uri string) (Node, error) {
	rest := strings.TrimPrefix(uri, "ss://")
	name := ""
	if i := strings.Index(rest, "#"); i >= 0 {
		name, _ = url.QueryUnescape(rest[i+1:])
		rest = rest[:i]
	}
	if i := strings.Index(rest, "?"); i >= 0 {
		rest = rest[:i]
	}
	var method, pass, host string
	var port int
	if strings.Contains(rest, "@") {
		parts := strings.SplitN(rest, "@", 2)
		cred := parts[0]
		if !strings.Contains(cred, ":") {
			if d, err := decodeB64Flexible(cred); err == nil {
				cred = d
			}
		}
		cp := strings.SplitN(cred, ":", 2)
		if len(cp) != 2 {
			return Node{}, fmt.Errorf("invalid ss cred")
		}
		method, pass = cp[0], cp[1]
		hp := strings.SplitN(parts[1], ":", 2)
		if len(hp) != 2 {
			return Node{}, fmt.Errorf("invalid ss host")
		}
		host = strings.Trim(hp[0], "[]")
		port, _ = strconv.Atoi(hp[1])
	} else {
		dec, err := decodeB64Flexible(rest)
		if err != nil {
			return Node{}, err
		}
		at := strings.LastIndex(dec, "@")
		if at < 0 {
			return Node{}, fmt.Errorf("invalid legacy ss")
		}
		cp := strings.SplitN(dec[:at], ":", 2)
		hp := strings.SplitN(dec[at+1:], ":", 2)
		if len(cp) != 2 || len(hp) != 2 {
			return Node{}, fmt.Errorf("invalid legacy ss fields")
		}
		method, pass = cp[0], cp[1]
		host = strings.Trim(hp[0], "[]")
		port, _ = strconv.Atoi(hp[1])
	}
	if host == "" || port == 0 {
		return Node{}, fmt.Errorf("invalid ss host/port")
	}
	if name == "" {
		name = "SS-" + host
	}
	ob := map[string]any{
		"type":        "shadowsocks",
		"server":      host,
		"server_port": port,
		"method":      method,
		"password":    pass,
	}
	return Node{Name: name, Type: "shadowsocks", Server: host, Port: port, RawURI: uri, Outbound: ob}, nil
}

func parseHy2(uri string) (Node, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return Node{}, err
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())
	if host == "" || port == 0 {
		return Node{}, fmt.Errorf("invalid hy2")
	}
	q := u.Query()
	name, _ := url.QueryUnescape(u.Fragment)
	if name == "" {
		name = "Hy2-" + host
	}
	tlsObj := map[string]any{
		"enabled":     true,
		"server_name": firstNonEmpty(q.Get("sni"), host),
	}
	if q.Get("insecure") == "1" {
		tlsObj["insecure"] = true
	}
	ob := map[string]any{
		"type":        "hysteria2",
		"server":      host,
		"server_port": port,
		"password":    u.User.Username(),
		"tls":         tlsObj,
	}
	if obfs := q.Get("obfs"); obfs != "" {
		ob["obfs"] = map[string]any{"type": obfs, "password": q.Get("obfs-password")}
	}
	return Node{Name: name, Type: "hysteria2", Server: host, Port: port, RawURI: uri, Outbound: ob}, nil
}

func parseSocksOrHTTP(uri, kind string) (Node, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return Node{}, err
	}
	host := u.Hostname()
	port, _ := strconv.Atoi(u.Port())
	if host == "" || port == 0 {
		return Node{}, fmt.Errorf("invalid %s", kind)
	}
	name, _ := url.QueryUnescape(u.Fragment)
	if name == "" {
		name = strings.ToUpper(kind) + "-" + host
	}
	ob := map[string]any{
		"type":        kind,
		"server":      host,
		"server_port": port,
	}
	if u.User != nil {
		if un := u.User.Username(); un != "" {
			ob["username"] = un
			if pw, ok := u.User.Password(); ok {
				ob["password"] = pw
			}
		}
	}
	return Node{Name: name, Type: kind, Server: host, Port: port, RawURI: uri, Outbound: ob}, nil
}

func applyTransport(ob map[string]any, netType, path, host, svcName string) {
	switch strings.ToLower(netType) {
	case "ws":
		tr := map[string]any{"type": "ws", "path": firstNonEmpty(path, "/")}
		if host != "" {
			tr["headers"] = map[string]any{"Host": host}
		}
		ob["transport"] = tr
	case "grpc":
		ob["transport"] = map[string]any{"type": "grpc", "service_name": firstNonEmpty(svcName, path)}
	case "http", "h2":
		tr := map[string]any{"type": "http", "path": firstNonEmpty(path, "/")}
		if host != "" {
			tr["host"] = []string{host}
		}
		ob["transport"] = tr
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func strVal(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.Itoa(int(x))
	default:
		return ""
	}
}

// BuildSingBoxConfig creates a complete sing-box config with:
// - tun0 + :53 DNS + :7890 mixed + :9090 Clash API
// - host-relay outbound (gives bare Qualcomm Modem internet via host physical NIC)
// - PROXY selector outbound containing all imported nodes (each detoured via host-relay) + host-relay fallback
func BuildSingBoxConfig(nodes []Node, active, hostUSBIP string, relayPort int) ([]byte, error) {
	outbounds := []map[string]any{}
	selectorList := []string{}

	for _, n := range nodes {
		// Clone outbound map and attach detour -> host-relay so Qualcomm Modem dials node through host NIC
		ob := map[string]any{}
		for k, v := range n.Outbound {
			ob[k] = v
		}
		ob["tag"] = n.Name
		if n.Type != "hysteria2" { // TCP-based protocols detour cleanly through our TCP SOCKS5 host relay
			ob["detour"] = "host-relay"
		}
		outbounds = append(outbounds, ob)
		selectorList = append(selectorList, n.Name)
	}
	selectorList = append(selectorList, "host-relay")

	defSel := active
	found := false
	for _, tag := range selectorList {
		if tag == defSel {
			found = true
			break
		}
	}
	if !found && len(selectorList) > 0 {
		defSel = selectorList[0]
	}

	// Put selector first
	finalOutbounds := []map[string]any{
		{
			"type":      "selector",
			"tag":       "PROXY",
			"outbounds": selectorList,
			"default":   defSel,
		},
		{
			"type":        "socks",
			"tag":         "host-relay",
			"server":      hostUSBIP,
			"server_port": relayPort,
		},
	}
	finalOutbounds = append(finalOutbounds, outbounds...)
	finalOutbounds = append(finalOutbounds,
		map[string]any{"type": "direct", "tag": "direct"},
		map[string]any{"type": "block", "tag": "block"},
		map[string]any{"type": "dns", "tag": "dns-out"},
	)

	cfg := map[string]any{
		"log": map[string]any{"level": "warn", "timestamp": true},
		"dns": map[string]any{
			"servers": []map[string]any{
				{"tag": "remote", "address": "tcp://8.8.8.8", "detour": "PROXY"},
			},
			"final":    "remote",
			"strategy": "ipv4_only",
		},
		"inbounds": []map[string]any{
			{
				"type":                       "tun",
				"tag":                        "tun-in",
				"interface_name":             "tun0",
				"address":                    []string{"172.19.0.1/30"},
				"mtu":                        1400,
				"auto_route":                 true,
				"strict_route":               false,
				"route_exclude_address":      []string{"192.168.225.0/24", "255.255.255.255/32"},
				"stack":                      "system",
				"sniff":                      true,
				"sniff_override_destination": true,
			},
			{
				"type":                       "redirect",
				"tag":                        "redirect-in",
				"listen":                     "0.0.0.0",
				"listen_port":                7891,
				"sniff":                      true,
				"sniff_override_destination": true,
			},
			{
				"type":        "direct",
				"tag":         "dns-in",
				"listen":      "0.0.0.0",
				"listen_port": 53,
			},
			{
				"type":        "mixed",
				"tag":         "mixed-in",
				"listen":      "0.0.0.0",
				"listen_port": 7890,
			},
		},
		"outbounds": finalOutbounds,
		"route": map[string]any{
			"default_interface": "bridge0",
			"final":             "PROXY",
			"rules": []map[string]any{
				{"inbound": "dns-in", "outbound": "dns-out"},
				{"protocol": "dns", "outbound": "dns-out"},
				{"network": "udp", "port": 443, "outbound": "block"},
				{"ip_cidr": []string{"192.168.225.0/24", "127.0.0.0/8"}, "outbound": "direct"},
			},
		},
		"experimental": map[string]any{
			"clash_api": map[string]any{
				"external_controller": "0.0.0.0:9090",
			},
		},
	}
	return json.MarshalIndent(cfg, "", "  ")
}
