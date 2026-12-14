package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// SocksRelay is a lightweight RFC 1928 SOCKS5 server that gives the Qualcomm Modem
// access to the host's internet or chains to an upstream host proxy (e.g. 127.0.0.1:2080).
type SocksRelay struct {
	listenAddr string
	mu         sync.RWMutex
	chainAddr  string // empty = direct via host network; "127.0.0.1:2080" = chain to upstream SOCKS5
	outIP      string // optional local IPv4 to bind outbound sockets to (prevents loop when Qcom is default GW)
	ln         net.Listener
	activeConn atomic.Int64
	totalConn  atomic.Int64
	bytesUp    atomic.Int64
	bytesDown  atomic.Int64
	running    atomic.Bool
	lastErr    string
}

func NewSocksRelay(listenAddr, chainAddr string) *SocksRelay {
	return &SocksRelay{listenAddr: listenAddr, chainAddr: chainAddr}
}

func (r *SocksRelay) SetChain(addr string) {
	r.mu.Lock()
	r.chainAddr = addr
	r.mu.Unlock()
}

func (r *SocksRelay) GetChain() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.chainAddr
}

func (r *SocksRelay) SetOutIP(ip string) {
	r.mu.Lock()
	r.outIP = ip
	r.mu.Unlock()
}

func (r *SocksRelay) GetOutIP() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.outIP
}

func (r *SocksRelay) Start() error {
	ln, err := net.Listen("tcp", r.listenAddr)
	if err != nil {
		r.mu.Lock()
		r.lastErr = err.Error()
		r.mu.Unlock()
		return err
	}
	r.ln = ln
	r.running.Store(true)
	go func() {
		defer r.running.Store(false)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go r.handle(c)
		}
	}()
	return nil
}

func (r *SocksRelay) Stats() map[string]any {
	r.mu.RLock()
	chain := r.chainAddr
	outIP := r.outIP
	lerr := r.lastErr
	r.mu.RUnlock()
	return map[string]any{
		"running":      r.running.Load(),
		"listen":       r.listenAddr,
		"chain":        chain,
		"out_ip":       outIP,
		"active_conns": r.activeConn.Load(),
		"total_conns":  r.totalConn.Load(),
		"bytes_up":     r.bytesUp.Load(),
		"bytes_down":   r.bytesDown.Load(),
		"error":        lerr,
	}
}

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 64*1024)
		return &b
	},
}

func tuneTCP(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
	}
}

func (r *SocksRelay) handle(c net.Conn) {
	defer c.Close()
	tuneTCP(c)
	r.activeConn.Add(1)
	r.totalConn.Add(1)
	defer r.activeConn.Add(-1)

	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	// 1. Greeting: VER, NMETHODS, METHODS...
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 0x05 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	if _, err := c.Write([]byte{0x05, 0x00}); err != nil {
		return
	}

	// 2. Request: VER, CMD, RSV, ATYP, DST.ADDR, DST.PORT
	req := make([]byte, 4)
	if _, err := io.ReadFull(c, req); err != nil || req[0] != 0x05 || req[1] != 0x01 {
		_, _ = c.Write([]byte{0x05, 0x07, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	var host string
	switch req[3] {
	case 0x01: // IPv4
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 0x03: // Domain
		lb := make([]byte, 1)
		if _, err := io.ReadFull(c, lb); err != nil {
			return
		}
		b := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = string(b)
	case 0x04: // IPv6
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	default:
		_, _ = c.Write([]byte{0x05, 0x08, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(pb)
	target := net.JoinHostPort(host, strconv.Itoa(int(port)))

	var upstream net.Conn
	var err error
	chain := r.GetChain()
	outIP := r.GetOutIP()
	if chain != "" {
		upstream, err = dialViaSocks5(chain, host, port)
	} else {
		d := net.Dialer{Timeout: 10 * time.Second}
		if ip := net.ParseIP(outIP); ip != nil {
			d.LocalAddr = &net.TCPAddr{IP: ip}
			d.Control = bindDialerControl(outIP)
		}
		upstream, err = d.Dial("tcp4", target)
	}
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	tuneTCP(upstream)

	// Success reply
	if _, err := c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return
	}
	_ = c.SetDeadline(time.Time{})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		bp := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bp)
		n, _ := io.CopyBuffer(upstream, c, *bp)
		r.bytesUp.Add(n)
		if tc, ok := upstream.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		bp := copyBufPool.Get().(*[]byte)
		defer copyBufPool.Put(bp)
		n, _ := io.CopyBuffer(c, upstream, *bp)
		r.bytesDown.Add(n)
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	wg.Wait()
}

func dialViaSocks5(proxyAddr, dstHost string, dstPort uint16) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr, 8*time.Second)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		conn.Close()
		return nil, err
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil || resp[0] != 0x05 || resp[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("upstream socks5 auth failed")
	}
	// Build CONNECT request with domain ATYP 0x03
	buf := make([]byte, 0, 7+len(dstHost))
	buf = append(buf, 0x05, 0x01, 0x00, 0x03, byte(len(dstHost)))
	buf = append(buf, dstHost...)
	buf = append(buf, byte(dstPort>>8), byte(dstPort&0xff))
	if _, err := conn.Write(buf); err != nil {
		conn.Close()
		return nil, err
	}
	rhdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, rhdr); err != nil || rhdr[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("upstream socks5 connect failed: %v", err)
	}
	switch rhdr[3] {
	case 0x01:
		_, _ = io.ReadFull(conn, make([]byte, 6))
	case 0x03:
		lb := make([]byte, 1)
		_, _ = io.ReadFull(conn, lb)
		_, _ = io.ReadFull(conn, make([]byte, int(lb[0])+2))
	case 0x04:
		_, _ = io.ReadFull(conn, make([]byte, 18))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}
