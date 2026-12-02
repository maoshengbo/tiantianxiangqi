// Package proxy 实现 HTTP/HTTPS MITM 代理核心逻辑
package proxy

import (
	"bufio"
	"bytes"
	"chessmaster/cert"
	"chessmaster/engine"
	"chessmaster/logger"
	"chessmaster/platform"
	"chessmaster/qqproto"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// hop-by-hop 头不应被转发（WebSocket 升级时保留 Upgrade/Connection）
var hopByHopHeaders = []string{
	"Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
	"Proxy-Connection", "TE", "Trailers", "Transfer-Encoding",
}

// isWebSocket 判断是否为 WebSocket 升级请求
func isWebSocket(h http.Header) bool {
	return strings.EqualFold(h.Get("Upgrade"), "websocket")
}

// Proxy 是 MITM 代理服务器
type Proxy struct {
	ca        *cert.CA
	logger    *logger.Logger
	client    *http.Client
	advisor   *engine.Advisor // JJ 象棋 / 通用推荐器，可为 nil（未启用引擎推荐时）
	qqAdvisor *engine.Advisor // 天天象棋（腾讯版）专用推荐器，与 advisor 完全隔离；nil 时 QQ 仅解码、不推荐
	autoplay  *AutoPlay       // 可为 nil（托管模式未启用时）

	// mitmQQChess 是否解密天天象棋（腾讯版 *.qqchess.qq.com）。
	// 默认关闭：该族链路尚未逆向成功，解密会打断小程序 WS 握手。
	// 需要抓帧/联调时用 -qqmitm 打开，此时会额外把原始请求与帧落盘。
	mitmQQChess bool

	// 天天象棋腾讯版会话：登录（85001 下发密钥）与对局推送可能落在不同 WS 连接上，
	// 因此整个进程共用一份会话（单开小游戏场景足够），由 Session 内部加锁。
	qqOnce sync.Once
	qqSess *qqproto.Session
}

// qqSession 返回全局共享的天天象棋腾讯版协议会话（懒创建）
func (p *Proxy) qqSession() *qqproto.Session {
	p.qqOnce.Do(func() { p.qqSess = qqproto.NewSession() })
	return p.qqSess
}

// SetQQChessMITM 开关天天象棋（腾讯版）MITM 解密（抓帧实验用）
func (p *Proxy) SetQQChessMITM(on bool) { p.mitmQQChess = on }

// New 创建代理实例
func New(ca *cert.CA, l *logger.Logger) *Proxy {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: false,
			MinVersion:         tls.VersionTLS12,
		},
		// 强制只用 HTTP/1.1，禁止 HTTP/2（避免响应序列化错乱）
		TLSNextProto: make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, addr)
		},
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ForceAttemptHTTP2:     false,
	}
	return &Proxy{
		ca:     ca,
		logger: l,
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Timeout: 60 * time.Second,
		},
	}
}

// SetAdvisor 注入行棋推荐器（可选）
func (p *Proxy) SetAdvisor(a *engine.Advisor) {
	p.advisor = a
}

// SetQQAdvisor 注入天天象棋（腾讯版）专用推荐器（可选，nil 则 QQ 仅解码、不推荐）。
// 与 SetAdvisor 注入的通用/JJ 推荐器完全独立：两平台各自维护棋盘、历史、引擎思考，
// 互不串扰。仅 -qqmitm 模式下由 main 注入。
func (p *Proxy) SetQQAdvisor(a *engine.Advisor) {
	p.qqAdvisor = a
}

// SetAutoPlay 注入托管模式控制器（可选，nil 则托管功能关闭）
func (p *Proxy) SetAutoPlay(ap *AutoPlay) {
	p.autoplay = ap
}

// removeHopByHop 移除 hop-by-hop 头（WebSocket 请求保留 Upgrade/Connection）
func removeHopByHop(h http.Header) {
	if isWebSocket(h) {
		// WebSocket 升级：只删代理专用头，保留 Upgrade/Connection/Sec-WebSocket-*
		h.Del("Proxy-Connection")
		h.Del("Proxy-Authenticate")
		h.Del("Proxy-Authorization")
		return
	}
	// 普通 HTTP：处理 Connection 头指定的字段
	if conn := h.Get("Connection"); conn != "" {
		for _, f := range strings.Split(conn, ",") {
			h.Del(strings.TrimSpace(f))
		}
	}
	for _, hdr := range hopByHopHeaders {
		h.Del(hdr)
	}
	h.Del("Connection")
	h.Del("Upgrade")
}

// ServeHTTP 处理所有代理请求
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.handleConnect(w, r)
	} else {
		p.handleHTTP(w, r)
	}
}

// handleHTTP 处理普通 HTTP 请求
func (p *Proxy) handleHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	reqBody := logger.ReadBody(&r.Body, 1*1024*1024)
	reqHeaders := logger.ReadHeaders(r.Header)

	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	removeHopByHop(outReq.Header)

	resp, err := p.client.Do(outReq)
	if err != nil {
		http.Error(w, fmt.Sprintf("proxy error: %v", err), http.StatusBadGateway)
		p.logger.Add(&logger.Entry{
			Time: start, Method: r.Method, URL: r.URL.String(),
			Host: r.Host, Protocol: "HTTP",
			ReqHeader: reqHeaders, ReqBody: reqBody,
			Duration: time.Since(start).Milliseconds(),
		})
		return
	}
	defer resp.Body.Close()

	respBodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
	respBody := string(respBodyBytes)
	respHeaders := logger.ReadHeaders(resp.Header)

	// 透传响应头（去掉 hop-by-hop）
	removeHopByHop(resp.Header)
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	w.Write(respBodyBytes)

	p.logger.Add(&logger.Entry{
		Time: start, Method: r.Method, URL: r.URL.String(),
		Host: r.Host, Protocol: "HTTP",
		ReqHeader: reqHeaders, ReqBody: reqBody,
		StatusCode: resp.StatusCode,
		RespHeader: respHeaders, RespBody: respBody,
		Duration: time.Since(start).Milliseconds(),
	})
}

// shouldMITM 判断该域名是否需要解密解析
// 只拦截目标平台的服务端域名，其余域名一律透明直连，
// 避免 MITM 干扰微信加载、浏览器等其他流量（这是"开了工具 JJ 象棋就加载不进去"的根因）
func (p *Proxy) shouldMITM(hostname string) bool {
	h := strings.ToLower(hostname)
	// 只解密"服务端"域名（*.srv.jjmatch.cn / *.srv.jj.cn）：
	// 对局与大厅长连接在 wxminigame.srv.jjmatch.cn，推送长连接在 msgdx.srv.jj.cn。
	// 静态资源（img1.cache.jj.cn 等）和小游戏加载用的其它域名一律纯透传，
	// 否则小游戏会卡在"玩命加载中 95%"（MITM 干扰了它的资源加载流程）。
	if strings.HasSuffix(h, ".srv.jjmatch.cn") || h == "srv.jjmatch.cn" {
		log.Printf("[whitelist] 解密 host=%s family=%s", h, platform.FamilyOf(h))
		return true
	}
	if strings.HasSuffix(h, ".srv.jj.cn") || h == "srv.jj.cn" {
		log.Printf("[whitelist] 解密 host=%s family=%s", h, platform.FamilyOf(h))
		return true
	}
	// 天天象棋（腾讯版小程序）链路在 *.qqchess.qq.com 上。
	// 默认只透传保证可用；打开 -qqmitm 后只解密对局 WS 所在的 wxlogin 子域，
	// 其余（notify/image/out）仍透传，尽量少干扰小程序正常加载。
	if strings.HasSuffix(h, ".qqchess.qq.com") || h == "qqchess.qq.com" {
		if p.mitmQQChess && (h == "wxlogin.qqchess.qq.com" || strings.HasSuffix(h, ".wxlogin.qqchess.qq.com")) {
			log.Printf("[whitelist] 解密 host=%s family=%s（天天象棋实验模式）", h, platform.FamilyOf(h))
			return true
		}
		log.Printf("[whitelist] 仅透传 host=%s family=%s（加 -qqmitm 可解密 wxlogin）", h, platform.FamilyOf(h))
	}
	return false
}

// handleTunnelDirect 对非目标域名建立纯透传隧道（不解密、不记录、不改动数据）
func (p *Proxy) handleTunnelDirect(w http.ResponseWriter, r *http.Request, host string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, _, err := hijacker.Hijack()
	if err != nil {
		p.logger.LogHTTPError("[CONNECT] hijack error: %v", err)
		return
	}
	defer clientConn.Close()

	p.logger.LogTunnel(host)

	upstream, err := dialUpstreamV4First("tcp", host)
	if err != nil {
		p.logger.LogHTTPError("[CONNECT] tunnel dial %s: %v", host, err)
		return
	}
	defer upstream.Close()
	log.Printf("[tunnel] host=%s peer=%s", host, upstream.RemoteAddr())

	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	// 双向透传，直到任一端关闭
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, clientConn)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upstream)
		done <- struct{}{}
	}()
	<-done
}

// handleConnectIP 处理"目标是字面 IP"的 CONNECT（微信小游戏对局 socket 走的就是这种）。
// 先回过 200 让客户端发 ClientHello，再嗅出里面的 SNI：
//   - SNI 命中白名单 → 用该 SNI 现场签证书，走与域名 CONNECT 完全相同的 MITM 流程
//   - 否则 → 把 ClientHello 原样回放后透传，不干扰任何流量
func (p *Proxy) handleConnectIP(w http.ResponseWriter, host, hostname string) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, bufrw, err := hijacker.Hijack()
	if err != nil {
		p.logger.LogHTTPError("[CONNECT-IP] hijack error: %v", err)
		return
	}
	defer clientConn.Close()

	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	var raw net.Conn = clientConn
	if bufrw != nil && bufrw.Reader.Buffered() > 0 {
		pre := make([]byte, bufrw.Reader.Buffered())
		_, _ = bufrw.Reader.Read(pre)
		raw = &bufferedConn{Conn: clientConn, buf: bytes.NewReader(pre)}
	}

	hello, helloErr := readTLSClientHello(raw)
	sni := parseSNIFromClientHello(hello)
	hit := sni != "" && p.shouldMITM(sni)
	log.Printf("[connect-ip] host=%s sni=%q mitm=%v read_err=%v", host, sni, hit, helloErr)
	if len(hello) == 0 {
		return
	}

	// ClientHello 已被读走，必须回放给后续握手/透传
	replay := &bufferedConn{Conn: raw, buf: bytes.NewReader(hello)}

	if !hit {
		upstream, err := dialUpstreamV4First("tcp", host)
		if err != nil {
			p.logger.LogHTTPError("[CONNECT-IP] tunnel dial %s: %v", host, err)
			return
		}
		defer upstream.Close()
		p.logger.LogTunnel(fmt.Sprintf("%s (IP直连 SNI=%q)", host, sni))

		done := make(chan struct{}, 2)
		go func() {
			_, _ = io.Copy(upstream, replay)
			done <- struct{}{}
		}()
		go func() {
			_, _ = io.Copy(clientConn, upstream)
			done <- struct{}{}
		}()
		<-done
		return
	}

	tlsCfg, err := p.ca.TLSConfig(sni)
	if err != nil {
		p.logger.LogHTTPError("[CONNECT-IP] TLS config error for SNI %s: %v", sni, err)
		return
	}
	tlsCfg.MinVersion = tls.VersionTLS10
	tlsCfg.MaxVersion = tls.VersionTLS13

	tlsClientConn := tls.Server(replay, tlsCfg)
	if err := tlsClientConn.SetDeadline(time.Now().Add(10 * time.Second)); err == nil {
		if herr := tlsClientConn.Handshake(); herr != nil {
			p.logger.LogHTTPError("[CONNECT-IP] TLS handshake error for SNI %s: %v", sni, herr)
			tlsClientConn.Close()
			return
		}
		tlsClientConn.SetDeadline(time.Time{})
	}

	log.Printf("[connect-ip] MITM 建立 host=%s SNI=%s", host, sni)
	p.logger.LogTunnel(fmt.Sprintf("MITM %s (IP直连 %s)", sni, host))
	// 同步处理：之前用 go 启动，函数返回时 defer clientConn.Close() 会把连接关掉，
	// 导致 IP 直连的 MITM 会话刚握手就被掐断（表现为读不到任何响应）。
	p.handleTLSConn(tlsClientConn, sni+":443")
}

// handleConnect 处理 HTTPS CONNECT 隧道，执行 MITM
func (p *Proxy) handleConnect(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	hostname := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		hostname = h
	}

	// 目标是字面 IP：微信小游戏的对局 socket 就是这种（无域名、只有 IP），
	// 域名白名单命不中，必须靠 TLS ClientHello 里的 SNI 来决定是否 MITM
	if net.ParseIP(hostname) != nil {
		p.handleConnectIP(w, host, hostname)
		return
	}

	log.Printf("[connect] host=%s mitm=%v", host, p.shouldMITM(hostname))

	// 非目标域名：直接透传，不做 MITM，保证微信加载、浏览器等其他流量不受干扰
	if !p.shouldMITM(hostname) {
		p.handleTunnelDirect(w, r, host)
		return
	}

	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	clientConn, bufrw, err := hijacker.Hijack()
	if err != nil {
		p.logger.LogHTTPError("[CONNECT] hijack error: %v", err)
		return
	}
	_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

	// 为该域名动态签发证书
	tlsCfg, err := p.ca.TLSConfig(hostname)
	if err != nil {
		p.logger.LogHTTPError("[CONNECT] TLS config error for %s: %v", hostname, err)
		clientConn.Close()
		return
	}
	// 宽松的 TLS 服务端配置，兼容更多客户端
	tlsCfg.MinVersion = tls.VersionTLS10
	tlsCfg.MaxVersion = tls.VersionTLS13

	// 如果 bufio 缓冲区有剩余数据，需要合并回连接
	var rawConn net.Conn = clientConn
	if bufrw.Reader.Buffered() > 0 {
		buffered := make([]byte, bufrw.Reader.Buffered())
		bufrw.Reader.Read(buffered)
		rawConn = &bufferedConn{Conn: clientConn, buf: bytes.NewReader(buffered)}
	}

	tlsClientConn := tls.Server(rawConn, tlsCfg)
	if err := tlsClientConn.SetDeadline(time.Now().Add(10 * time.Second)); err == nil {
		if err := tlsClientConn.Handshake(); err != nil {
			p.logger.LogHTTPError("[CONNECT] TLS handshake error for %s: %v", hostname, err)
			tlsClientConn.Close()
			return
		}
		tlsClientConn.SetDeadline(time.Time{}) // 清除 deadline
	}

	go p.handleTLSConn(tlsClientConn, host)
}

// bufferedConn 将缓冲数据与底层连接合并
type bufferedConn struct {
	net.Conn
	buf *bytes.Reader
}

// headRecorder 记录客户端发来的 HTTP 请求头原始字节（只记到首个空行为止）。
// 用于 WS 升级时逐字节原样转发，避免 Go 重新序列化请求带来的差异。
type headRecorder struct {
	r    io.Reader
	buf  bytes.Buffer
	done bool
}

func (h *headRecorder) Reset() {
	h.buf.Reset()
	h.done = false
}

func (h *headRecorder) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if n > 0 && !h.done {
		h.buf.Write(p[:n])
		if bytes.Contains(h.buf.Bytes(), []byte("\r\n\r\n")) || h.buf.Len() > 64*1024 {
			h.done = true
		}
	}
	return n, err
}

// Head 返回完整的请求头字节（含结尾空行），尚未读全时返回 nil
func (h *headRecorder) Head() []byte {
	b := h.buf.Bytes()
	if i := bytes.Index(b, []byte("\r\n\r\n")); i >= 0 {
		return b[:i+4]
	}
	return nil
}

// rewriteHostHeader 只替换请求头里 Host 行的值，其余字节保持原样。
// 腾讯网关不认带端口的 Host（wxlogin.qqchess.qq.com:443 会直接 502）。
func rewriteHostHeader(raw []byte, host string) []byte {
	lines := bytes.SplitAfter(raw, []byte("\r\n"))
	for i, line := range lines {
		if len(line) >= 5 && strings.EqualFold(string(line[:5]), "Host:") {
			suffix := ""
			if bytes.HasSuffix(line, []byte("\r\n")) {
				suffix = "\r\n"
			}
			lines[i] = []byte("Host: " + host + suffix)
			break
		}
	}
	return bytes.Join(lines, nil)
}

func (c *bufferedConn) Read(b []byte) (int, error) {
	if c.buf.Len() > 0 {
		return c.buf.Read(b)
	}
	return c.Conn.Read(b)
}

func (p *Proxy) handleTLSConn(conn *tls.Conn, originalHost string) {
	defer conn.Close()
	// 记录客户端请求头的原始字节：WS 升级时必须原样转发，
	// 用 req.Write 重新序列化会注入 User-Agent、调整 Header 顺序，
	// 实测腾讯网关会因此不回 101（天天象棋链路的卡点）。
	rec := &headRecorder{r: conn}
	reader := bufio.NewReader(rec)
	for {
		rec.Reset()
		conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		req, err := http.ReadRequest(reader)
		if err != nil {
			// 天天象棋实验模式：读不出 HTTP 请求时把原始字节落盘，
			// 用于判断对局链路到底是 WS 还是自定义二进制协议。
			if platform.FamilyOf(originalHost) == platform.FamilyQQChess {
				p.logger.DumpRaw("tt_unknown", rec.buf.Bytes())
			}
			if err != io.EOF &&
				!strings.Contains(err.Error(), "connection reset") &&
				!strings.Contains(err.Error(), "use of closed") &&
				!strings.Contains(err.Error(), "timeout") {
				p.logger.LogHTTPError("[HTTPS] read request error from %s: %v", originalHost, err)
			}
			return
		}
		conn.SetReadDeadline(time.Time{})

		req.URL.Host = originalHost
		req.URL.Scheme = "https"
		req.RequestURI = ""
		if req.Host == "" {
			req.Host = originalHost
		}

		// WebSocket 升级请求：直接建立透明隧道转发，不做 MITM 解析
		if isWebSocket(req.Header) {
			p.handleWebSocket(conn, reader, req, originalHost, rec.Head())
			return
		}

		removeHopByHop(req.Header)

		start := time.Now()
		reqBody := logger.ReadBody(&req.Body, 1*1024*1024)
		reqHeaders := logger.ReadHeaders(req.Header)

		resp, err := p.client.Do(req)
		if err != nil {
			p.logger.LogHTTPError("[HTTPS] upstream error %s %s: %v", req.Method, req.URL.String(), err)
			p.logger.Add(&logger.Entry{
				Time: start, Method: req.Method, URL: req.URL.String(),
				Host: originalHost, Protocol: "HTTPS",
				ReqHeader: reqHeaders, ReqBody: reqBody,
				Duration: time.Since(start).Milliseconds(),
			})
			// 写回 502，让客户端知道出错而非静默断开
			errResp := &http.Response{
				Status:     "502 Bad Gateway",
				StatusCode: http.StatusBadGateway,
				Proto:      "HTTP/1.1",
				ProtoMajor: 1, ProtoMinor: 1,
				Header:        make(http.Header),
				Body:          io.NopCloser(strings.NewReader(err.Error())),
				ContentLength: int64(len(err.Error())),
			}
			errResp.Header.Set("Content-Type", "text/plain")
			_ = errResp.Write(conn)
			return // 出错后断开，避免死循环
		}

		// 读取响应体（先缓存，再回写）
		respBodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1*1024*1024))
		resp.Body.Close()
		respBody := string(respBodyBytes)
		respHeaders := logger.ReadHeaders(resp.Header)

		p.logger.Add(&logger.Entry{
			Time: start, Method: req.Method, URL: req.URL.String(),
			Host: originalHost, Protocol: "HTTPS",
			ReqHeader: reqHeaders, ReqBody: reqBody,
			StatusCode: resp.StatusCode,
			RespHeader: respHeaders, RespBody: respBody,
			Duration: time.Since(start).Milliseconds(),
		})

		// 手动构造 HTTP/1.1 响应写回客户端（避免 Transfer-Encoding 错乱）
		removeHopByHop(resp.Header)
		resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(respBodyBytes)))
		resp.Header.Del("Transfer-Encoding")
		resp.TransferEncoding = nil
		resp.ContentLength = int64(len(respBodyBytes))
		resp.Body = io.NopCloser(bytes.NewReader(respBodyBytes))
		resp.Proto = "HTTP/1.1"
		resp.ProtoMajor = 1
		resp.ProtoMinor = 1

		if err := resp.Write(conn); err != nil {
			p.logger.LogHTTPError("[HTTPS] write response error: %v", err)
			return
		}

		// 连接关闭判断
		if req.ProtoMajor == 1 && req.ProtoMinor == 0 {
			return
		}
		if strings.EqualFold(resp.Header.Get("Connection"), "close") {
			return
		}
	}
}

// handleWebSocket 对 WebSocket 升级请求做透明隧道转发，同时记录握手信息
// rawHead 为客户端升级请求的原始字节（可能为 nil），优先原样转发。
func (p *Proxy) handleWebSocket(clientConn net.Conn, clientReader *bufio.Reader, req *http.Request, originalHost string, rawHead []byte) {
	start := time.Now()
	reqHeaders := logger.ReadHeaders(req.Header)

	// 连接真实服务器
	hostname, port, err := net.SplitHostPort(originalHost)
	if err != nil {
		hostname = originalHost
		port = "443"
	}
	// 注意：客户端经代理发来的 Host 常带端口（wxlogin.qqchess.qq.com:443），
	// 腾讯网关不认带端口的 Host 会直接回 502，这里统一改成不带端口。
	if req.Host != hostname {
		log.Printf("[ws] 改写 Host: %q -> %q", req.Host, hostname)
		req.Host = hostname
	}
	family := platform.FamilyOf(hostname)

	// 优先逐字节转发原始请求头：用 req.Write 会注入 User-Agent / 调整头顺序，
	// 实测腾讯网关会因此不回任何响应（12s 读超时）。
	var rawReq []byte
	if len(rawHead) > 0 {
		rawReq = rewriteHostHeader(rawHead, hostname)
		log.Printf("[ws] 原样转发客户端请求头（%d 字节）", len(rawReq))
	} else {
		req.Header.Del("Proxy-Connection")
		req.Header.Del("Proxy-Authorization")
		var reqBuf bytes.Buffer
		if err := req.Write(&reqBuf); err != nil {
			p.logger.LogHTTPError("[WS] 序列化升级请求失败 %s: %v", originalHost, err)
			return
		}
		rawReq = reqBuf.Bytes()
		log.Printf("[ws] 原始请求头缺失，退回 req.Write 序列化（%d 字节）", len(rawReq))
	}
	if family == platform.FamilyQQChess {
		p.logger.DumpRaw("tt_ws_req", rawReq)
	}
	if i := bytes.Index(rawReq, []byte("\r\n")); i > 0 {
		log.Printf("[ws] 转发请求行=%q 字节=%d", string(rawReq[:i]), len(rawReq))
	}

	// 多节点握手探测：同一域名可能解析到多个网关，只有部分节点接受该 WS，
	// 其余会直接 502（实测 wxlogin.qqchess.qq.com 的 117.131.22.53 节点即如此）。
	// 逐个拨号 + 发升级请求，谁回 101 就用谁。
	var candidates = upstreamCandidates(hostname, port)
	var upstreamConn *tls.Conn
	var upstreamReader *bufio.Reader
	var statusLine string
	var headBuf bytes.Buffer
	for idx, cand := range candidates {
		rawConn, derr := dialUpstreamV4First("tcp", cand)
		if derr != nil {
			p.logger.LogHTTPError("[WS] 候选 %d/%d 拨号失败 %s: %v", idx+1, len(candidates), cand, derr)
			continue
		}
		_ = rawConn.SetDeadline(time.Now().Add(12 * time.Second))
		tc := tls.Client(rawConn, &tls.Config{
			InsecureSkipVerify: false,
			ServerName:         hostname,
			MinVersion:         tls.VersionTLS12,
			// 必须声明 ALPN http/1.1：部分腾讯网关对"无 ALPN"的 TLS 连接
			// 直接静默丢弃（不发任何响应），表现为读超时而不是报错。
			NextProtos: []string{"http/1.1"},
		})
		if herr := tc.Handshake(); herr != nil {
			p.logger.LogHTTPError("[WS] 候选 %d/%d TLS 握手失败 %s: %v", idx+1, len(candidates), cand, herr)
			rawConn.Close()
			continue
		}
		log.Printf("[ws] 候选 %d/%d TLS 已建立 %s ALPN=%q", idx+1, len(candidates), cand, tc.ConnectionState().NegotiatedProtocol)
		if _, werr := tc.Write(rawReq); werr != nil {
			rawConn.Close()
			continue
		}
		rd := bufio.NewReader(tc)
		var hb bytes.Buffer
		sl := ""
		ok := true
		for {
			line, rerr := rd.ReadString('\n')
			if rerr != nil {
				ok = false
				break
			}
			if sl == "" {
				sl = strings.TrimSpace(line)
			}
			hb.WriteString(line)
			if line == "\r\n" || line == "\n" {
				break
			}
			if hb.Len() > 8*1024 {
				ok = false
				break
			}
		}
		_ = rawConn.SetDeadline(time.Time{})
		if family == platform.FamilyQQChess {
			// 抓帧实验：把上游握手响应（含读失败时的半截数据）落盘，
			// 便于判断"不回 101"到底是网关拒绝还是我们没读对。
			p.logger.DumpRaw("tt_ws_resp", []byte(fmt.Sprintf("--- %s status=%q err_ok=%v ---\n%s\n",
				cand, sl, ok, hb.Bytes())))
		}
		if !ok {
			rawConn.Close()
			continue
		}
		log.Printf("[ws] 候选 %d/%d %s 握手响应 status=%q", idx+1, len(candidates), cand, sl)
		if strings.Contains(sl, " 101") {
			upstreamConn = tc
			upstreamReader = rd
			statusLine = sl
			headBuf = *bytes.NewBuffer(hb.Bytes())
			log.Printf("[ws] 上游已连接 host=%s peer=%s status=101", originalHost, rawConn.RemoteAddr())
			break
		}
		// 非 101：换下一个节点，同时留下证据
		p.logger.LogHTTPError("[WS] 节点 %s 拒绝升级：%s", cand, sl)
		rawConn.Close()
	}

	if upstreamConn == nil {
		p.logger.LogHTTPError("[WS] 所有候选节点都未返回 101（%s）", originalHost)
		errResp := "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n"
		clientConn.Write([]byte(errResp))
		p.logger.Add(&logger.Entry{
			Time: start, Method: "WS-UPGRADE", URL: "wss://" + originalHost + req.URL.RequestURI(),
			Host: originalHost, Protocol: "WSS",
			ReqHeader: reqHeaders, RespBody: "upstream dial error: 全部候选节点拒绝升级",
			Duration: time.Since(start).Milliseconds(),
		})
		return
	}
	defer upstreamConn.Close()

	// 记录 WebSocket 握手
	code := 0
	if parts := strings.Fields(statusLine); len(parts) >= 2 {
		fmt.Sscanf(parts[1], "%d", &code)
	}
	p.logger.Add(&logger.Entry{
		Time: start, Method: "WS-UPGRADE", URL: "wss://" + originalHost + req.URL.RequestURI(),
		Host: originalHost, Protocol: "WSS",
		ReqHeader:  reqHeaders,
		StatusCode: code,
		RespBody:   fmt.Sprintf("WebSocket 隧道已建立 (%s)", statusLine),
		Duration:   time.Since(start).Milliseconds(),
	})

	// 原始字节写回客户端（保留 Connection: Upgrade / Upgrade: websocket / Sec-WebSocket-Accept）
	if _, werr := clientConn.Write(headBuf.Bytes()); werr != nil {
		p.logger.LogHTTPError("[WS] write upgrade response to client error: %v", werr)
		return
	}

	// 双向帧级别转发 + 日志记录
	// 使用 bufio reader 以确保握手阶段已缓冲的数据不丢失
	// C→S 方向用 *wsConn 包装（托管注入与转发共享写锁）；托管启用时注册进 hub 以便定向注入
	wsURL := "wss://" + originalHost + req.URL.RequestURI()
	log.Printf("[platform] WS 隧道建立 url=%s family=%s（首帧到达后会打印客户端平台判定）",
		wsURL, platform.FamilyOf(originalHost))
	done := make(chan struct{}, 2)

	var csConn *wsConn
	var csDst io.Writer = upstreamConn
	if p.autoplay != nil {
		csConn = newWSConn(upstreamConn)
		csDst = csConn
		p.autoplay.hub.Register(csConn)
		defer p.autoplay.hub.Unregister(csConn)
	}

	// 天天象棋腾讯版：同一条 WS 连接上先登录（85001 下发 sSecKey），再推对局事件。
	// 会话按连接隔离，保存解密密钥与棋盘状态，供 advisor 使用。
	var qqSess *qqproto.Session
	if platform.FamilyOf(originalHost) == platform.FamilyQQChess {
		qqSess = p.qqSession()
	}

	go p.wsRelayWithLog(clientReader, csDst, csConn, wsURL, originalHost, "C→S", qqSess, done)
	go p.wsRelayWithLog(upstreamReader, clientConn, csConn, wsURL, originalHost, "S→C", qqSess, done)
	<-done
}
