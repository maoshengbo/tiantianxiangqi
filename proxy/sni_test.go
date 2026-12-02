package proxy

import (
	"crypto/tls"
	"net"
	"testing"
	"time"
)

// TestParseSNIFromRealClientHello 用一个真实 TLS 客户端产生的 ClientHello
// 验证 SNI 嗅探能正确解出域名（这是 IP 直连 MITM 的关键前提）
func TestParseSNIFromRealClientHello(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	got := make(chan string, 1)
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			got <- ""
			return
		}
		defer conn.Close()
		hello, _ := readTLSClientHello(conn)
		got <- parseSNIFromClientHello(hello)
	}()

	dialer := &net.Dialer{Timeout: 3 * time.Second}
	raw, err := dialer.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer raw.Close()
	c := tls.Client(raw, &tls.Config{ServerName: "wxminigame.srv.jjmatch.cn", InsecureSkipVerify: true})
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	_ = c.Handshake()

	select {
	case sni := <-got:
		if sni != "wxminigame.srv.jjmatch.cn" {
			t.Fatalf("SNI 解析错误，得到 %q", sni)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("超时未拿到 SNI")
	}
}
