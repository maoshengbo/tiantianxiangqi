// Package webui 提供 Web 实时棋盘可视化（HTTP + Server-Sent Events）
package webui

import (
	"chessmaster/engine"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"sync"
	"time"
)

//go:embed assets/*
var assetsFS embed.FS

// 平台标识（与 engine.Snapshot.Platform 对应）
const (
	PlatformJJ = "jj" // JJ 象棋
	PlatformQQ = "qq" // 天天象棋（腾讯版）
)

// platformName 平台标识 → 前端显示名
var platformName = map[string]string{
	PlatformJJ: "JJ象棋",
	PlatformQQ: "天天象棋",
}

// Server 是 Web 可视化服务
type Server struct {
	addr string

	mu       sync.Mutex
	advisors map[string]*engine.Advisor // 按平台注册的推荐器："jj" / "qq"
	active   string                     // 当前面板显示的平台
	clients  map[chan []byte]struct{}

	// autoPlayHandler 处理 /autoplay 开关请求（由 main 注入，可 nil）
	autoPlayHandler func(on bool)

	httpServer *http.Server
}

// New 创建一个 Web 服务实例，并把传入的推荐器注册为默认（JJ）平台。
func New(advisor *engine.Advisor, addr string) *Server {
	s := &Server{
		addr:     addr,
		advisors: make(map[string]*engine.Advisor),
		active:   PlatformJJ,
		clients:  make(map[chan []byte]struct{}),
	}
	if advisor != nil {
		s.advisors[PlatformJJ] = advisor
	}
	return s
}

// AddAdvisor 追加注册一个平台的推荐器（例如 "qq"）。为 nil 时忽略。
func (s *Server) AddAdvisor(name string, a *engine.Advisor) {
	if a == nil {
		return
	}
	s.mu.Lock()
	s.advisors[name] = a
	s.mu.Unlock()
}

// activeSnapshotLocked 返回当前 active 平台的快照（已填充 Platform 字段）。需持锁调用。
func (s *Server) activeSnapshotLocked() (engine.Snapshot, bool) {
	a := s.advisors[s.active]
	if a == nil {
		// active 对应的推荐器不存在，回退到任意已注册平台
		for k, v := range s.advisors {
			s.active = k
			a = v
			break
		}
	}
	if a == nil {
		return engine.Snapshot{}, false
	}
	snap := a.Snapshot()
	if name, ok := platformName[s.active]; ok {
		snap.Platform = name
	} else {
		snap.Platform = s.active
	}
	return snap, true
}

// SetAutoPlayHandler 注入托管模式开关处理函数（nil 时 /autoplay 返回 400）
func (s *Server) SetAutoPlayHandler(fn func(on bool)) {
	s.autoPlayHandler = fn
}

// Start 在后台启动 HTTP 服务
func (s *Server) Start() error {
	mux := http.NewServeMux()

	sub, err := fs.Sub(assetsFS, "assets")
	if err != nil {
		return fmt.Errorf("embed sub: %w", err)
	}
	mux.Handle("/", http.FileServer(http.FS(sub)))
	mux.HandleFunc("/events", s.handleEvents)
	mux.HandleFunc("/snapshot", s.handleSnapshot)
	mux.HandleFunc("/autoplay", s.handleAutoPlay)
	mux.HandleFunc("/platform", s.handlePlatform)

	s.httpServer = &http.Server{
		Addr:    s.addr,
		Handler: mux,
	}

	go func() {
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("[webui] 服务异常退出: %v", err)
		}
	}()
	return nil
}

// Shutdown 优雅关闭
func (s *Server) Shutdown(ctx context.Context) error {
	if s.httpServer == nil {
		return nil
	}
	// 关闭所有 SSE 客户端通道
	s.mu.Lock()
	for ch := range s.clients {
		close(ch)
		delete(s.clients, ch)
	}
	s.mu.Unlock()
	return s.httpServer.Shutdown(ctx)
}

// Broadcast 广播一次最新快照。platform 标识本次状态变更来自哪个平台（"jj"/"qq"）。
//
// 自动跟随：若 platform 当前有活跃对局（matchID != 0），则把面板切换到该平台再推送；
// 否则保持当前 active 不变。这样用户玩 JJ 时面板显示 JJ，切去玩 QQ 时自动切到 QQ，
// 无需手动操作。/platform 接口可手动覆盖 active（为将来下拉框铺路）。
//
// 由各 advisor 的 watcher 分别调用：jj→Broadcast("jj")，qq→Broadcast("qq")。
func (s *Server) Broadcast(platform string) {
	s.mu.Lock()
	if a := s.advisors[platform]; a != nil && a.GetMatchID() != 0 {
		s.active = platform
	}
	snap, ok := s.activeSnapshotLocked()
	// 复制客户端列表后在锁外 marshal/发送，避免阻塞其它状态更新
	chs := make([]chan []byte, 0, len(s.clients))
	for ch := range s.clients {
		chs = append(chs, ch)
	}
	s.mu.Unlock()
	if !ok {
		return
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	for _, ch := range chs {
		// 非阻塞发送，慢客户端跳过
		select {
		case ch <- data:
		default:
		}
	}
}

// handleAutoPlay 托管模式开关接口：/autoplay?on=1|0
func (s *Server) handleAutoPlay(w http.ResponseWriter, r *http.Request) {
	if s.autoPlayHandler == nil {
		http.Error(w, "托管模式不可用（未启用引擎推荐）", http.StatusBadRequest)
		return
	}
	on := r.URL.Query().Get("on") == "1"
	s.autoPlayHandler(on)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	state := "false"
	if on {
		state = "true"
	}
	_, _ = w.Write([]byte(`{"ok":true,"autoPlay":` + state + `}`))
}

// handleSnapshot 一次性返回当前 active 平台的快照（便于调试）
func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	s.mu.Lock()
	snap, ok := s.activeSnapshotLocked()
	s.mu.Unlock()
	if !ok {
		_, _ = w.Write([]byte(`{"active":false}`))
		return
	}
	_ = json.NewEncoder(w).Encode(snap)
}

// handlePlatform 手动切换面板显示的平台：/platform?name=jj|qq
// 切换后立即推送一次该平台快照，供前端下拉框使用（自动跟随仍会在对局变化时生效）。
func (s *Server) handlePlatform(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	s.mu.Lock()
	if _, ok := s.advisors[name]; ok {
		s.active = name
	}
	cur := s.active
	snap, ok := s.activeSnapshotLocked()
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		_, _ = w.Write([]byte(`{"ok":false}`))
		return
	}
	_ = json.NewEncoder(w).Encode(struct {
		OK       bool            `json:"ok"`
		Active   string          `json:"active"`
		Snapshot engine.Snapshot `json:"snapshot"`
	}{OK: true, Active: cur, Snapshot: snap})
}

// handleEvents Server-Sent Events 端点
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan []byte, 4)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if _, ok := s.clients[ch]; ok {
			delete(s.clients, ch)
		}
		s.mu.Unlock()
	}()

	// 连接建立时立刻推一次当前 active 平台快照
	s.mu.Lock()
	snap, hasSnap := s.activeSnapshotLocked()
	s.mu.Unlock()
	if hasSnap {
		if data, err := json.Marshal(snap); err == nil {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}

	// 心跳定时器（防止代理断连）
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	notify := r.Context().Done()
	for {
		select {
		case <-notify:
			return
		case data, ok := <-ch:
			if !ok {
				return
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
