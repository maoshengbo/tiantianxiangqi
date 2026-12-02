// 托管模式：引擎算完推荐后，通过 WebSocket 注入走棋报文替用户自动走棋。
//
// 走棋请求报文格式（已抓包验证，无签名/时间戳校验）：
//
//	{
//	  "param": 0,
//	  "chess_req_msg": {
//	    "matchid": 370564822,
//	    "chessmove_req_msg": {
//	      "beginposx": 7, "beginposy": 2,
//	      "endposx": 4, "endposy": 2,
//	      "islocal": 0, "seat": 0, "roundtime": 0
//	    }
//	  }
//	}
//
// 坐标系与 UCI/FEN 完全一致（x: 0..8 列，y: 0..9 行，红方底 y=0），
// 引擎返回的 UCI 可直接用 engine.UCIToXY 转回协议坐标。
package proxy

import (
	"chessmaster/engine"
	"chessmaster/platform"
	"fmt"
	"io"
	"log"
	"math/rand"
	"sync"
	"time"
)

// ---- WebSocket 连接管理（托管注入用） ----

// wsConn 包装一条 WS 连接的目标写入端。
// 注入帧与正常转发共享同一写锁，避免并发写同一 net.Conn 导致字节交错。
type wsConn struct {
	mu       sync.Mutex
	dst      io.Writer
	matchID  int64 // 该连接携带的最近对局 ID（0=未知）
	lastSeen time.Time
	closed   bool
	kind     platform.Kind // 该连接已判定的客户端平台（unknown=尚未判定）
}

func newWSConn(dst io.Writer) *wsConn {
	return &wsConn{dst: dst, lastSeen: time.Now(), kind: platform.KindUnknown}
}

// SetKind 记录首帧判定出的客户端平台（只记录，不参与转发逻辑）
func (c *wsConn) SetKind(k platform.Kind) {
	c.mu.Lock()
	c.kind = k
	c.mu.Unlock()
}

// KindOf 读取该连接已判定的平台
func (c *wsConn) KindOf() platform.Kind {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.kind
}

// WriteFrame 加锁写入一帧原始 WebSocket 字节
func (c *wsConn) WriteFrame(raw []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return io.ErrClosedPipe
	}
	_, err := c.dst.Write(raw)
	return err
}

// Write 实现 io.Writer（转发与注入共用同一把锁，保证并发写安全）
func (c *wsConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return 0, io.ErrClosedPipe
	}
	return c.dst.Write(p)
}

// Touch 关联一个对局 ID（收到携带 matchid 的帧时调用）
func (c *wsConn) Touch(matchID int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if matchID != 0 {
		c.matchID = matchID
		c.lastSeen = time.Now()
	}
}

// Close 标记连接已关闭，后续写入返回错误
func (c *wsConn) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
}

// matchIDAndSeen 供 hub 挑选注入目标时读取（避免嵌套锁）
func (c *wsConn) matchIDAndSeen() (int64, time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.matchID, c.lastSeen, c.closed
}

// wsHub 管理所有 WebSocket 隧道，用于按对局 ID 定向注入
type wsHub struct {
	mu    sync.Mutex
	conns map[*wsConn]struct{}
}

// NewWSHub 创建连接管理 hub（托管注入用）
func NewWSHub() *wsHub {
	return &wsHub{conns: make(map[*wsConn]struct{})}
}

// Register 注册一条新连接
func (h *wsHub) Register(c *wsConn) {
	h.mu.Lock()
	h.conns[c] = struct{}{}
	h.mu.Unlock()
}

// Unregister 移除连接并标记关闭
func (h *wsHub) Unregister(c *wsConn) {
	h.mu.Lock()
	delete(h.conns, c)
	h.mu.Unlock()
	c.Close()
}

// InjectText 向 matchID 匹配且最近活跃的连接注入一帧文本消息（自动构造 TEXT 帧）
func (h *wsHub) InjectText(matchID int64, payload []byte) error {
	return h.InjectFrame(matchID, maskedTextFrame(payload))
}

// InjectFrame 向 matchID 匹配且最近活跃的连接注入一帧原始 WebSocket 帧。
// 找不到匹配连接时返回错误（调用方记日志即可，不阻塞对局）。
func (h *wsHub) InjectFrame(matchID int64, frame []byte) error {
	h.mu.Lock()
	cands := make([]*wsConn, 0, len(h.conns))
	for c := range h.conns {
		cands = append(cands, c)
	}
	h.mu.Unlock()

	var best *wsConn
	var bestSeen time.Time
	for _, c := range cands {
		mid, seen, closed := c.matchIDAndSeen()
		if mid == matchID && !closed {
			if best == nil || seen.After(bestSeen) {
				best = c
				bestSeen = seen
			}
		}
	}
	if best == nil {
		return fmt.Errorf("未找到 matchid=%d 的活动连接", matchID)
	}
	return best.WriteFrame(frame)
}

// KindFor 返回 matchid 匹配连接上已判定的客户端平台（无匹配/未判定返回 unknown）。
// 托管注入前用它挡一道：平台没判定清楚就不许往对局里塞帧。
func (h *wsHub) KindFor(matchID int64) platform.Kind {
	h.mu.Lock()
	cands := make([]*wsConn, 0, len(h.conns))
	for c := range h.conns {
		cands = append(cands, c)
	}
	h.mu.Unlock()

	var best *wsConn
	var bestSeen time.Time
	for _, c := range cands {
		mid, seen, closed := c.matchIDAndSeen()
		if mid == matchID && !closed {
			if best == nil || seen.After(bestSeen) {
				best = c
				bestSeen = seen
			}
		}
	}
	if best == nil {
		return platform.KindUnknown
	}
	return best.KindOf()
}

// maskedTextFrame 构造客户端→服务器方向的 WebSocket TEXT 帧（RFC6455 要求客户端帧掩码）
func maskedTextFrame(payload []byte) []byte {
	return maskedFrame(payload, wsOpcodeText)
}

// maskedBinaryFrame 构造客户端→服务器方向的 WebSocket BINARY 帧
func maskedBinaryFrame(payload []byte) []byte {
	return maskedFrame(payload, wsOpcodeBinary)
}

// maskedFrame 构造一个带掩码的客户端帧（opcode: TEXT=0x1 / BINARY=0x2）
func maskedFrame(payload []byte, opcode byte) []byte {
	var mask = [4]byte{0x3D, 0x9A, 0x17, 0xC4}
	n := len(payload)
	b0 := byte(0x80 | opcode) // FIN + opcode
	var header []byte
	switch {
	case n < 126:
		header = []byte{b0, 0x80 | byte(n)}
	case n < 65536:
		header = []byte{b0, 0x80 | 126, byte(n >> 8), byte(n)}
	default:
		header = []byte{b0, 0x80 | 127, 0, 0, 0, 0, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
	}
	frame := make([]byte, 0, len(header)+4+n)
	frame = append(frame, header...)
	frame = append(frame, mask[:]...)
	for i, b := range payload {
		frame = append(frame, b^mask[i%4])
	}
	return frame
}

// wsClientHeader 微信小程序 C→S 二进制协议头（抓包验证：走棋请求 header=0x01480100）
const wsClientHeader uint32 = 0x01480100

// buildMovePayload 构造走棋请求的 JSON 报文
func buildMovePayload(matchID int64, seat, x1, y1, x2, y2, roundtime int) []byte {
	s := fmt.Sprintf(`{"param":0,"chess_req_msg":{"matchid":%d,"chessmove_req_msg":{"beginposx":%d,"beginposy":%d,"endposx":%d,"endposy":%d,"islocal":0,"seat":%d,"roundtime":%d}}}`,
		matchID, x1, y1, x2, y2, seat, roundtime)
	return []byte(s)
}

// buildMoveFrame 构造完整的走棋请求二进制帧：
// [4字节header][4字节JSON长度(小端)][JSON] + WebSocket 掩码，
// 帧头与 JSON 格式统一由 platform.TTAdapter 提供，避免两处各写一份协议。
func buildMoveFrame(matchID int64, seat, x1, y1, x2, y2, roundtime int) []byte {
	payload, err := platform.TTAdapter{}.BuildClientMovePayload(platform.Move{
		MatchID: matchID, Seat: seat,
		BeginX: x1, BeginY: y1, EndX: x2, EndY: y2,
		RoundTime: roundtime,
	})
	if err != nil {
		log.Printf("[托管] 构造走棋帧失败，放弃本次注入: %v", err)
		return nil
	}
	return maskedBinaryFrame(payload)
}

// ---- 托管模式控制器 ----

// AutoPlay 托管模式：接收 advisor 的推荐回调，延迟后向对局注入走棋报文。
// 开启期间会屏蔽客户端手动走棋请求（见 proxy/ws.go），避免双走冲突。
type AutoPlay struct {
	mu      sync.Mutex
	enabled bool
	paused  bool // 轮间/对局间隙临时暂停（保留用户开启意愿，新一轮开始自动恢复）
	pending int  // 已经排定、尚未注入完成的走棋数量（>0 时才会拦手动走棋）
	advisor *engine.Advisor
	hub     *wsHub
	minWait time.Duration
	maxWait time.Duration
}

// NewAutoPlay 创建托管控制器。
// 延迟默认 0.15~0.45 秒：快棋/超快场每手时间很短，以前 1~3 秒的"拟人延迟"
// 加上 3 秒思考，经常把时间耗光导致超时判负，故大幅收紧。
func NewAutoPlay(advisor *engine.Advisor, hub *wsHub) *AutoPlay {
	return &AutoPlay{
		advisor: advisor,
		hub:     hub,
		minWait: 150 * time.Millisecond,
		maxWait: 450 * time.Millisecond,
	}
}

// SetEnabled 开启/关闭托管模式（用户手动操作）
func (ap *AutoPlay) SetEnabled(on bool) {
	ap.mu.Lock()
	// 无变化（开启时若未被轮间暂停）则跳过；开启时清除轮间暂停标记
	if ap.enabled == on && !(on && ap.paused) {
		ap.mu.Unlock()
		return
	}
	ap.enabled = on
	ap.paused = false
	ap.mu.Unlock()
	if ap.advisor != nil {
		ap.advisor.SetAutoPlayState(on)
	}
	state := "关闭"
	if on {
		state = "开启"
	}
	log.Printf("[托管] 托管模式已%s（引擎将自动走棋，请勿在微信内手动操作）", state)

	// 开启时立刻"补一脚"：有现成推荐就补发，没有就重算。
	// 修复：推荐在托管关闭期间被丢弃后，开启托管没有任何报文触发引擎，导致托管开着却不走棋。
	if on {
		go ap.kick()
	}
}

// kick 托管开启后立即衔接：补发已有推荐，或触发引擎重算
func (ap *AutoPlay) kick() {
	time.Sleep(50 * time.Millisecond) // 等调用方把锁释放干净
	if !ap.Enabled() || ap.advisor == nil {
		return
	}
	if uci, x1, y1, x2, y2, ok := ap.advisor.PendingRecommend(); ok {
		log.Printf("[托管] 开启时发现可用推荐 %s，立即补发", uci)
		ap.OnRecommend(uci, x1, y1, x2, y2)
		return
	}
	log.Printf("[托管] 开启时无可用推荐，触发引擎重新计算")
	ap.advisor.Refresh()
}

// Pause 对局结束/轮间等待：临时暂停托管（保留用户开启意愿），
// 避免在晋级等待、结算动画期间注入走棋。新一轮开始后由 Resume 自动恢复。
func (ap *AutoPlay) Pause() {
	ap.mu.Lock()
	if !ap.enabled {
		ap.mu.Unlock()
		return
	}
	ap.paused = true
	ap.mu.Unlock()
	if ap.advisor != nil {
		ap.advisor.SetAutoPlayState(false)
	}
	log.Printf("[托管] 对局结束，托管临时暂停（下一局开始自动恢复）")
}

// Resume 新一轮开始：恢复被 Pause 暂停的托管
func (ap *AutoPlay) Resume() {
	ap.mu.Lock()
	if !ap.enabled || !ap.paused {
		ap.mu.Unlock()
		return
	}
	ap.paused = false
	ap.mu.Unlock()
	if ap.advisor != nil {
		ap.advisor.SetAutoPlayState(true)
	}
	log.Printf("[托管] 新对局开始，托管自动恢复")
}

// Enabled 当前是否处于托管执行状态（用户开启 且 未被轮间暂停）
func (ap *AutoPlay) Enabled() bool {
	ap.mu.Lock()
	defer ap.mu.Unlock()
	return ap.enabled && !ap.paused
}

// ShouldBlockManual 只有"确实有一手棋正在排队等注入"时才屏蔽客户端手动走棋。
// 修复：以前只看 enabled，托管开着但引擎还没算完／推荐已被丢弃时也拦，结果
// 用户手动走棋被静默丢弃，客户端等不到 ack 就把棋盘锁死（最终超时判负）。
func (ap *AutoPlay) ShouldBlockManual() bool {
	ap.mu.Lock()
	defer ap.mu.Unlock()
	return ap.enabled && !ap.paused && ap.pending > 0
}

// OnRecommend advisor 推荐就绪回调：异步延迟后注入走棋报文
func (ap *AutoPlay) OnRecommend(uci string, x1, y1, x2, y2 int) {
	if !ap.Enabled() {
		return
	}
	matchID := ap.advisor.GetMatchID()
	if matchID == 0 {
		log.Printf("[托管] 无活跃对局，忽略推荐 %s", uci)
		return
	}
	seat := ap.advisor.GetMySeat()
	if seat < 0 {
		log.Printf("[托管] 我方席位未识别，忽略推荐 %s", uci)
		return
	}
	ap.mu.Lock()
	lo, hi := ap.minWait, ap.maxWait
	ap.mu.Unlock()
	delay := lo
	if hi > lo {
		delay = lo + time.Duration(rand.Int63n(int64(hi-lo)+1))
	}
	// 本回合已经用掉不少时间：不再等待，立即发出，优先避免超时判负
	if el := ap.advisor.TurnElapsedSec(); el >= 3 {
		delay = 0
	}
	ap.mu.Lock()
	ap.pending++
	ap.mu.Unlock()
	go ap.delayedMove(matchID, seat, uci, x1, y1, x2, y2, delay)
}

// decPending 减少在途计数（所有退出路径都要走）
func (ap *AutoPlay) decPending() {
	ap.mu.Lock()
	if ap.pending > 0 {
		ap.pending--
	}
	ap.mu.Unlock()
}

// delayedMove 延迟到期后校验局面未变，再注入走棋
func (ap *AutoPlay) delayedMove(matchID int64, seat int, uci string, x1, y1, x2, y2 int, delay time.Duration) {
	defer ap.decPending()
	time.Sleep(delay)

	if !ap.Enabled() {
		log.Printf("[托管] 延迟期间托管已关闭，放弃走棋 %s", uci)
		return
	}
	// 局面校验：对局未变且仍轮到我方（我方已走/对手悔棋/换局时放弃，
	// 避免把过期推荐注入到错误局面）
	if ap.advisor.GetMatchID() != matchID || !ap.advisor.IsMyTurn() {
		log.Printf("[托管] 局面已变化，放弃过期走棋 %s", uci)
		return
	}

	// 注入前第二道闸：平台必须已判定且已实现造帧。
	// 判不出来（首帧未到 / 帧头不是 0x01480100）就拒绝——错帧注入比不走更糟。
	kind := ap.hub.KindFor(matchID)
	if kind == platform.KindUnknown {
		log.Printf("[托管] 该连接平台尚未判定（首帧未到或帧头未知），拒绝注入 %s", uci)
		return
	}
	if kind != platform.KindTT {
		log.Printf("[托管] 平台 %s 尚未实现造帧（缺真实样本），拒绝注入 %s", kind, uci)
		return
	}

	// 注入前第三道闸：起点必须是我方棋子，且我方颜色已知。
	// 防止"推荐算的是对方视角"或悔棋后局面错位时，把对方的子替我走掉。
	if ap.advisor.MyColor() < 0 {
		log.Printf("[托管] 我方颜色未知，拒绝注入 %s", uci)
		return
	}
	piece := ap.advisor.PieceAt(x1, y1)
	if piece == 0 {
		log.Printf("[托管] 起点 (%d,%d) 无子，拒绝注入 %s", x1, y1, uci)
		return
	}
	isRedPiece := piece >= 'A' && piece <= 'Z'
	if isRedPiece != (ap.advisor.MyColor() == 1) {
		log.Printf("[托管] 起点 (%d,%d) 是对方棋子 %q，拒绝注入 %s", x1, y1, piece, uci)
		return
	}

	roundtime := ap.advisor.TurnElapsedSec()
	frame := buildMoveFrame(matchID, seat, x1, y1, x2, y2, roundtime)
	if frame == nil {
		return
	}
	if err := ap.hub.InjectFrame(matchID, frame); err != nil {
		log.Printf("[托管] 注入走棋 %s 失败: %v", uci, err)
		return
	}

	notation := describeMove(ap.advisor, uci, x1, y1, x2, y2)
	log.Printf("[托管] 自动走棋: %s（%s）延迟 %.1fs 已发出（roundtime=%d）",
		notation, uci, delay.Seconds(), roundtime)
}

// describeMove 生成中文记谱（如"炮二平五"），仅用于日志
func describeMove(advisor *engine.Advisor, uci string, x1, y1, x2, y2 int) string {
	piece := advisor.PieceAt(x1, y1)
	target := advisor.PieceAt(x2, y2)
	if piece == 0 {
		return uci
	}
	moverIsRed := advisor.MyColor() == 1
	return engine.ChineseMoveNotation(piece, x1, y1, x2, y2, moverIsRed, target != 0)
}
