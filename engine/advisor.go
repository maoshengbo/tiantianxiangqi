package engine

import (
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// MoveInfo 一次行棋数据（来自服务器 ack 包）
type MoveInfo struct {
	MatchID  int64
	Seat     int // 0=黑 1=红
	X1, Y1   int
	X2, Y2   int
	NextSeat int
	MoveType int
}

// HistoryEntry 一条棋步历史记录
type HistoryEntry struct {
	Index   int    `json:"index"`
	Seat    int    `json:"seat"`
	Color   string `json:"color"`   // "红方" / "黑方"
	Piece   string `json:"piece"`   // 中文名（带色，如"红马"）
	Display string `json:"display"` // 中文记谱（如"马2进3吃"）
	UCI     string `json:"uci"`
	FromX   int    `json:"fromX"`
	FromY   int    `json:"fromY"`
	ToX     int    `json:"toX"`
	ToY     int    `json:"toY"`
	Capture bool   `json:"capture"`
	Time    int64  `json:"time"`
}

// MoveMark 棋盘上需高亮的一步
type MoveMark struct {
	FromX int    `json:"fromX"`
	FromY int    `json:"fromY"`
	ToX   int    `json:"toX"`
	ToY   int    `json:"toY"`
	Piece string `json:"piece"`
	UCI   string `json:"uci"`
}

// 对局结果类型
const (
	ResultNone    = 0 // 无（对局进行中 / 未开始）
	ResultWin     = 1 // 我方胜
	ResultLose    = 2 // 我方负
	ResultDraw    = 3 // 和棋
	ResultUnknown = 4 // 有结束但胜负未知（我方席位未识别）
)

// Snapshot 供前端渲染的整局快照
type Snapshot struct {
	Active     bool           `json:"active"`
	Platform   string         `json:"platform"` // 来源平台 "jj" / "qq"（由 webui 填充，engine 不感知）
	MatchID    int64          `json:"matchID"`
	MatchName  string         `json:"matchName"`
	Cells      [10][9]string  `json:"cells"`   // FEN 单字符（"R"/"r"/""等）
	MyColor    int            `json:"myColor"` // 1=红 0=黑 -1=未识别
	MySeat     int            `json:"mySeat"`
	RedSeat    int            `json:"redSeat"`
	CurSide    int            `json:"curSide"` // 1=红 0=黑
	LastMove   *MoveMark      `json:"lastMove,omitempty"`
	Recommend  *MoveMark      `json:"recommend,omitempty"`
	History    []HistoryEntry `json:"history"`
	Thinking   bool           `json:"thinking"`
	AutoPlay   bool           `json:"autoPlay"` // 托管模式开关（仅展示，决策在 proxy 层）
	FEN        string         `json:"fen"`
	Result     string         `json:"result,omitempty"` // 对局结果描述（如"你获胜 · 对方认输"），结束后保留
	ResultType int            `json:"resultType"`       // ResultWin/ResultLose/ResultDraw/ResultUnknown
	Updated    int64          `json:"updated"`
}

// Advisor 持有引擎与棋盘，根据行棋数据自动推荐着法
type Advisor struct {
	mu         sync.Mutex
	engine     *Engine
	mySeat     int    // 我方席位 0=黑 1=红，-1=未识别
	redSeat    int    // 红方席位（来自 chesssetcolor_ack_msg），-1=未知
	movetimeMs int    // 引擎思考时长
	board      *Board // 当前棋盘（按 ack 顺序累积）
	curMatchID int64  // 当前对局 ID
	matchName  string // 当前对局名称
	thinking   bool   // 引擎正在思考时跳过新请求
	pendingAsk bool   // thinking 期间又有推荐请求：排队等当前思考结束后用最新局面重试

	// fenVersion 局面版本号：任何棋盘变更（应用棋步/自愈回退/重置）+1。
	// 引擎异步推荐返回时若版本不一致，说明局面已变，丢弃该推荐。
	fenVersion int

	// 上一次给出的推荐着法（UCI 格式），用于对比我方实际走法
	lastBest      string
	lastBestPiece byte // 推荐时起点棋子
	lastBestVer   int  // 推荐对应的 fenVersion，用于判断推荐是否已过期

	colorFixed int // 我方颜色锁定：1=红 0=黑 -1=按席位推导（开局面板帧可直接给色）

	// 对局结果（结束后保留至下一局开始，供前端显示横幅）
	result     string
	resultType int

	// Web/可视化需要的开拓信息
	history  []HistoryEntry
	lastMove *MoveMark
	book     *Book  // 开局库（命中则免思考直接走子）
	watcher  func() // 状态变更后回调（在锁外异步调用）

	// 托管模式支持
	turnStart   time.Time                            // 轮到我方的时刻（用于 roundtime 估算）
	autoPlay    bool                                 // 托管开关状态（仅 UI 展示，决策在 proxy.AutoPlay）
	onRecommend func(uci string, x1, y1, x2, y2 int) // 推荐就绪回调（托管模式注入走棋用）
	onResult    func(resultType int)                 // 对局结束回调（播报结果音效用）
}

// NewAdvisor 创建一个推荐器
//
//	mySeat: 0=黑 1=红，-1=自动识别
//	movetimeMs: 每步思考时长（毫秒）
func NewAdvisor(eng *Engine, mySeat, movetimeMs int) *Advisor {
	return &Advisor{
		engine:     eng,
		mySeat:     mySeat,
		redSeat:    -1,
		colorFixed: -1,
		movetimeMs: movetimeMs,
		board:      InitStandard(),
	}
}

// GetMySeat 返回我方席位编号（0 或 1，-1=未识别，不是颜色！）
func (a *Advisor) GetMySeat() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mySeat
}

// MyColor 返回我方颜色（1=红方 0=黑方 -1=未识别）
func (a *Advisor) MyColor() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.myColorLocked()
}

// myColorLocked 需持有 a.mu 锁调用
func (a *Advisor) myColorLocked() int {
	if a.colorFixed >= 0 {
		return a.colorFixed
	}
	if a.mySeat < 0 || a.redSeat < 0 {
		return -1
	}
	if a.mySeat == a.redSeat {
		return 1 // 我方席位就是红方席位
	}
	return 0
}

// SeatColorName 根据 redSeat 动态判断某席位是红是黑
func (a *Advisor) SeatColorName(seat int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.redSeat >= 0 && seat >= 0 {
		if seat == a.redSeat {
			return "红方"
		}
		return "黑方"
	}
	// 未知时回退到以前的写死逻辑
	if seat == 1 {
		return "红方"
	}
	return "黑方"
}

// SetMySeatOrder 由 enterround_ack_msg 调用，告知我方席位编号
func (a *Advisor) SetMySeatOrder(seatOrder int) {
	a.mu.Lock()
	if a.mySeat == seatOrder {
		a.mu.Unlock()
		return
	}
	a.mySeat = seatOrder
	a.tryAnnounceColor()
	a.maybeFirstMoveLocked()
	a.mu.Unlock()
	a.notify()
}

// SetRedSeat 由 chesssetcolor_ack_msg 调用，告知红方席位编号
func (a *Advisor) SetRedSeat(redSeat int) {
	a.mu.Lock()
	if a.redSeat == redSeat {
		a.mu.Unlock()
		return
	}
	a.redSeat = redSeat
	a.tryAnnounceColor()
	a.maybeFirstMoveLocked()
	a.mu.Unlock()
	a.notify()
}

// SetMyColor 直接锁定我方颜色（1=红 0=黑 -1=按席位推导）。
// 用于开局帧即可判色的场景（如天天象棋的 iRedSide），避免首手前颜色未知导致面板翻转。
func (a *Advisor) SetMyColor(color int) {
	a.mu.Lock()
	if a.colorFixed == color {
		a.mu.Unlock()
		return
	}
	a.colorFixed = color
	a.tryAnnounceColor()
	a.maybeFirstMoveLocked()
	a.mu.Unlock()
	a.notify()
}

// maybeFirstMoveLocked 开局场景：我执红且红方先走时，没有任何对手走棋 ack 可触发推荐，
// 在席位/颜色识别完成后主动发起第一手思考。需持锁调用；thinking 标志防重复触发。
func (a *Advisor) maybeFirstMoveLocked() {
	if a.thinking || a.engine == nil {
		return
	}
	if a.mySeat < 0 || a.redSeat < 0 || a.curMatchID == 0 {
		return
	}
	if a.myColorLocked() != 1 || !a.board.SideRed {
		return
	}
	a.triggerAskLocked()
}

// triggerAskLocked 若轮到我方走棋则触发引擎推荐。需持锁调用。
// 已触发返回 true；无对局/未识别颜色/无引擎/非我方回合返回 false。
func (a *Advisor) triggerAskLocked() bool {
	if a.thinking || a.engine == nil {
		return false
	}
	if a.mySeat < 0 || a.redSeat < 0 || a.curMatchID == 0 {
		return false
	}
	wantRed := a.myColorLocked() == 1
	if a.board.SideRed != wantRed {
		return false
	}
	a.thinking = true
	fen := a.board.ToFEN()
	version := a.fenVersion

	// 开局库命中：直接落子，不占用引擎时间（速度快，且开局质量由引擎预计算保证）
	if a.book != nil && len(a.history) < a.book.Meta.MaxPly {
		if cands := a.book.Lookup(bookPrefix(a.history)); len(cands) > 0 {
			best := cands[0]
			if len(cands) > 1 {
				window := len(cands)
				if window > 3 {
					window = 3
				}
				best = cands[rand.Intn(window)]
			}
			go a.applyBookMove(best) // 锁由调用方释放后再执行，避免回调里重入锁
			return true
		}
	}

	go a.askEngine(fen, version)
	return true
}

// bookPrefix 把历史着法拼成开局库的 key
func bookPrefix(h []HistoryEntry) string {
	if len(h) == 0 {
		return ""
	}
	parts := make([]string, 0, len(h))
	for _, e := range h {
		if e.UCI != "" {
			parts = append(parts, e.UCI)
		}
	}
	return strings.Join(parts, " ")
}

// applyBookMove 采用开局库着法作为推荐（异步，由 goroutine 调用）
func (a *Advisor) applyBookMove(uci string) {
	a.mu.Lock()
	x1, y1, x2, y2, ok := UCIToXY(uci)
	if !ok || a.board == nil {
		a.thinking = false
		a.mu.Unlock()
		return
	}
	a.lastBest = uci
	a.lastBestPiece = a.board.PieceAt(x1, y1)
	a.thinking = false
	rec := a.onRecommend
	a.mu.Unlock()

	log.Printf("[开局库] 命中，直接采用 %s", uci)
	a.notify()
	if rec != nil {
		rec(uci, x1, y1, x2, y2)
	}
}

// tryAnnounceColor 当 mySeat 和 redSeat 都已知时，推断并打印颜色
func (a *Advisor) tryAnnounceColor() {
	if a.mySeat < 0 || a.redSeat < 0 {
		return
	}
	color := "黑方"
	if a.mySeat == a.redSeat {
		color = "红方"
	}
	log.Printf("[颜色] 我方席位=%d, 红方席位=%d => 我执%s", a.mySeat, a.redSeat, color)
}

// resetBoardLocked 重置当前对局的棋盘、历史、高亮、推荐状态。需持锁调用。
// matchID/mySeat/redSeat 请调用者自行赋值（不同路径语义不同）。
func (a *Advisor) resetBoardLocked() {
	a.board = InitStandard()
	a.history = nil
	a.lastMove = nil
	a.lastBest = ""
	a.lastBestPiece = 0
	a.fenVersion++
}

// OnGameStart 对局开始：始终重置棋盘和颜色，避免 matchID 复用的对局间状态串扰
func (a *Advisor) OnGameStart(matchID int64, matchName string) {
	a.mu.Lock()
	a.resetBoardLocked()
	a.curMatchID = matchID
	a.matchName = matchName
	a.mySeat = -1
	a.redSeat = -1
	a.colorFixed = -1
	a.result = ""
	a.resultType = ResultNone
	a.mu.Unlock()
	log.Println("==================================================")
	log.Printf("[新局] %s [matchid=%d]", matchName, matchID)
	log.Println("==================================================")
	a.notify()
}

// OnRoundStart 新一轮（锦标赛轮次）开始：enterround_ack_msg 触发。
// 锦标赛全程复用同一 matchid 且不再推送 entermatch，每轮只推 enterround + layoutbegin，
// 因此这里必须重置棋盘/历史/推荐，否则上一轮的棋子会残留到本轮。
// seatOrder 是该轮我方席位（每轮都会变），红方席位由随后到达的 chesssetcolor 重新指定。
func (a *Advisor) OnRoundStart(seatOrder int) {
	a.mu.Lock()
	a.resetBoardLocked()
	a.redSeat = -1
	if seatOrder >= 0 {
		a.mySeat = seatOrder
	}
	a.result = ""
	a.resultType = ResultNone
	a.tryAnnounceColor()
	a.maybeFirstMoveLocked()
	a.mu.Unlock()
	log.Printf("[新轮] 新一轮开始，我方席位=%d（棋盘已重置）", seatOrder)
	a.notify()
}

// OnLayoutBegin 棋局摆盘开始：chesslayoutbegin_ack_msg 触发（每局/每轮必有）。
// 与 OnRoundStart 相比仅重置棋盘/历史/推荐，保留已识别的 mySeat/redSeat，
// 因为 enterround/setcolor 可能已在本报文之前到达（第二轮先 enterround 后 layoutbegin）。
func (a *Advisor) OnLayoutBegin(matchID int64) {
	a.mu.Lock()
	a.resetBoardLocked()
	if matchID != 0 {
		a.curMatchID = matchID
	}
	a.result = ""
	a.resultType = ResultNone
	a.mu.Unlock()
	log.Printf("[开局] 棋盘摆盘开始 matchid=%d（棋盘已重置）", a.curMatchID)
	a.notify()
}

// OnGameOver 服务器宣告对局结束（绝杀 / 超时判负 / 认输 / 和棋 等）。
// winnerSeat 为胜者席位；<0 表示和棋（无胜者）。
// 注意协议差异：chessgameover_ack_msg.seat=胜者；
// chesssurrender_ack_msg.seat / chessrespondresultex_ack_msg.lossseat=败者（由调用方转换）。
func (a *Advisor) OnGameOver(winnerSeat int, text string) {
	a.mu.Lock()
	if a.curMatchID == 0 {
		a.mu.Unlock()
		return // 已经被处理过（surrender/resultex/gameover 可能先后到达多个结束报文）
	}
	winnerName := SeatName(winnerSeat)
	result, rtype := a.describeResultLocked(winnerSeat, text)
	log.Printf("[结束] matchid=%d  胜方: %s  结果: %s  原因: %s",
		a.curMatchID, winnerName, result, text)
	log.Println("==================================================")
	a.resetBoardLocked()
	a.board = InitEmpty() // 结束即清空：前端显示空棋盘 + 结果横幅
	a.mySeat = -1
	a.redSeat = -1
	a.matchName = ""
	a.curMatchID = 0
	a.result = result
	a.resultType = rtype
	onResult := a.onResult
	a.mu.Unlock()
	a.notify()
	// 播报对局结果音效（每次结束只触发一次，因为上方 curMatchID==0 已去重）
	if onResult != nil {
		onResult(rtype)
	}
}

// describeResultLocked 根据胜者席位与结束原因生成结果描述。需持锁调用。
func (a *Advisor) describeResultLocked(winnerSeat int, text string) (string, int) {
	if winnerSeat < 0 {
		return "和棋", ResultDraw
	}
	if a.mySeat < 0 {
		// 席位未识别：只报"对局结束"
		if text != "" {
			return "对局结束 · " + text, ResultUnknown
		}
		return "对局结束", ResultUnknown
	}
	if winnerSeat == a.mySeat {
		if text != "" {
			return "你获胜 · " + text, ResultWin
		}
		return "你获胜", ResultWin
	}
	if text != "" {
		return "你落败 · " + text, ResultLose
	}
	return "你落败", ResultLose
}

// OnGameLeave 客户端主动离开/退出/认负（leave_req_msg / exitmatch_req_msg）
func (a *Advisor) OnGameLeave(matchID int64, reason string) {
	a.mu.Lock()
	if a.curMatchID == 0 || a.curMatchID != matchID {
		a.mu.Unlock()
		return // 已结束 或 不匹配（避免在大厅菜单触发的离开误报）
	}
	log.Printf("[结束] matchid=%d  原因: %s（手动）", a.curMatchID, reason)
	log.Println("==================================================")
	a.resetBoardLocked()
	a.board = InitEmpty() // 离开即清空：前端显示空棋盘
	a.mySeat = -1
	a.redSeat = -1
	a.matchName = ""
	a.curMatchID = 0
	a.mu.Unlock()
	a.notify()
}

// OnUndo 悔棋生效：撤销 seat 席位最后一步及其后的所有棋步，回到该席位走棋前的局面。
// reason 用于日志（如"对方同意悔棋"/"悔棋已生效"）。
func (a *Advisor) OnUndo(seat int, reason string) {
	a.mu.Lock()
	if a.curMatchID == 0 {
		a.mu.Unlock()
		return // 无对局，忽略
	}
	rolled := a.undoToLastMoveOfSeatLocked(seat)
	if rolled > 0 {
		log.Printf("[悔棋] %s（席位 %d 发起，回退 %d 步）", reason, seat, rolled)
		a.lastBest = ""
		a.lastBestPiece = 0
		// 高亮改为回退后的最后一步
		if n := len(a.history); n > 0 {
			h := a.history[n-1]
			a.lastMove = &MoveMark{FromX: h.FromX, FromY: h.FromY, ToX: h.ToX, ToY: h.ToY, Piece: h.Piece, UCI: h.UCI}
		} else {
			a.lastMove = nil
		}
		a.fenVersion++
	}
	a.mu.Unlock()
	a.notify()
}

// undoToLastMoveOfSeatLocked 回退历史直到 seat 席位最后一步被撤销（含），
// 即撤销 seat 的最后一步及其后的所有棋步（回到该席位走棋前）。
// history 中不存在 seat 的棋步时不做任何事，返回 0。需持锁调用。
func (a *Advisor) undoToLastMoveOfSeatLocked(seat int) int {
	found := false
	for _, h := range a.history {
		if h.Seat == seat {
			found = true
			break
		}
	}
	if !found {
		return 0
	}
	rolled := 0
	// 先撤销 seat 最后一步之后的所有棋步（通常是对方刚走的）
	for len(a.history) > 0 {
		h := a.history[len(a.history)-1]
		if h.Seat == seat {
			break
		}
		if !a.board.UndoMove() {
			break
		}
		a.history = a.history[:len(a.history)-1]
		rolled++
	}
	// 再撤销 seat 自己的最后一步
	if len(a.history) > 0 && a.history[len(a.history)-1].Seat == seat {
		if a.board.UndoMove() {
			a.history = a.history[:len(a.history)-1]
			rolled++
		}
	}
	return rolled
}

// OnMove 接收一条已确认（ack）的行棋数据，更新棋盘并按需触发引擎推荐
func (a *Advisor) OnMove(m MoveInfo) {
	a.mu.Lock()

	// 兜底：如果 advisor 还不知道当前对局（进程启动晚，或上局结束后未收到 entermatch_ack_msg）
	// 必须连同 history/lastMove 一起重置，否则新局棋盘会残留上一局的历史/高亮
	if m.MatchID != a.curMatchID {
		a.resetBoardLocked()
		a.curMatchID = m.MatchID
		a.matchName = ""
		a.result = ""
		a.resultType = ResultNone
		log.Printf("[advisor] 检测到新对局 %d（兜底重置棋盘）", m.MatchID)
	}

	// 自愈：走棋方与本地轮走方一致性校验。
	// 悔棋（对方悔棋 / 我方悔棋）后，本地棋盘比真实棋盘多应用了被撤销的棋步，
	// 导致 board.SideRed 与服务器报文的走棋方错位（后续推荐会变成"给对方的提示"）。
	// 这里在应用新步之前回退本地历史，直到轮走方与走棋方一致。
	// 仅当 redSeat 已知时才自愈，避免红黑席位未知时误判方向。
	if a.redSeat >= 0 && a.board.SideRed != a.seatIsRedLocked(m.Seat) {
		wantRed := a.seatIsRedLocked(m.Seat)
		rolled := 0
		for a.board.SideRed != wantRed && len(a.history) > 0 {
			if !a.board.UndoMove() {
				break
			}
			a.history = a.history[:len(a.history)-1]
			rolled++
		}
		if rolled > 0 {
			log.Printf("[自愈] 局面与服务器不同步（疑似悔棋），回退 %d 步后应用本步", rolled)
			a.lastBest = ""
			a.lastBestPiece = 0
			// 高亮改为回退后的最后一步
			if n := len(a.history); n > 0 {
				h := a.history[n-1]
				a.lastMove = &MoveMark{FromX: h.FromX, FromY: h.FromY, ToX: h.ToX, ToY: h.ToY, Piece: h.Piece, UCI: h.UCI}
			} else {
				a.lastMove = nil
			}
			a.fenVersion++
		}
	}

	// 应用棋步前先取起点棋子（应用后会被清空）
	piece := a.board.PieceAt(m.X1, m.Y1)
	actualUCI := XYToUCI(m.X1, m.Y1, m.X2, m.Y2)
	myColor := a.myColorLocked()
	dx1, dy1 := DisplayXY(m.X1, m.Y1, myColor)
	dx2, dy2 := DisplayXY(m.X2, m.Y2, myColor)
	isMine := a.mySeat >= 0 && m.Seat == a.mySeat

	// 我方走子：与上次推荐对比
	if isMine && a.lastBest != "" {
		if a.lastBest == actualUCI {
			log.Printf("[一致] 你走的 %s（%s）与引擎推荐完全一致", actualUCI, PieceName(piece))
		} else {
			bx1, by1, bx2, by2, _ := UCIToXY(a.lastBest)
			bdx1, bdy1 := DisplayXY(bx1, by1, myColor)
			bdx2, bdy2 := DisplayXY(bx2, by2, myColor)
			log.Printf("[偏离] 你走的 %s（%s  %d,%d->%d,%d），引擎推荐 %s（%s  %d,%d->%d,%d）",
				actualUCI, PieceName(piece), dx1, dy1, dx2, dy2,
				a.lastBest, PieceName(a.lastBestPiece), bdx1, bdy1, bdx2, bdy2)
		}
		a.lastBest = ""
		a.lastBestPiece = 0
	}

	// 应用棋步
	a.board.ApplyMove(m.X1, m.Y1, m.X2, m.Y2)
	a.fenVersion++

	// 记录历史与高亮
	a.lastMove = &MoveMark{
		FromX: m.X1, FromY: m.Y1,
		ToX: m.X2, ToY: m.Y2,
		Piece: PieceName(piece),
		UCI:   actualUCI,
	}
	isMoverRed := a.seatIsRedLocked(m.Seat)
	a.history = append(a.history, HistoryEntry{
		Index:   len(a.history) + 1,
		Seat:    m.Seat,
		Color:   a.seatColorNameLocked(m.Seat),
		Piece:   PieceName(piece),
		Display: ChineseMoveNotation(piece, m.X1, m.Y1, m.X2, m.Y2, isMoverRed, m.MoveType == 1),
		UCI:     actualUCI,
		FromX:   m.X1, FromY: m.Y1,
		ToX: m.X2, ToY: m.Y2,
		Capture: m.MoveType == 1,
		Time:    time.Now().UnixMilli(),
	})

	// mySeat 未识别时不推荐
	if a.mySeat < 0 {
		a.mu.Unlock()
		a.notify()
		return
	}

	// 是否轮到我方？
	myTurn := m.NextSeat == a.mySeat
	if !myTurn {
		a.mu.Unlock()
		a.notify()
		return
	}
	// 轮到我了：记录时刻，供托管注入估算 roundtime
	a.turnStart = time.Now()

	// 思考中：不放弃，排队等当前思考结束后用最新局面重试
	// （修复托管"无反应"：首手思考占用 thinking 期间对手走棋，推荐请求被丢弃后永远不再触发）
	if a.thinking {
		a.pendingAsk = true
		log.Printf("[advisor] 上一次思考未完成，排队等待重新推荐")
		a.mu.Unlock()
		a.notify()
		return
	}
	if !a.triggerAskLocked() {
		a.mu.Unlock()
		a.notify()
		return
	}
	a.mu.Unlock()
	a.notify()
}

func (a *Advisor) askEngine(fen string, version int) {
	defer func() {
		a.mu.Lock()
		a.thinking = false
		pending := a.pendingAsk
		a.pendingAsk = false
		a.mu.Unlock()
		a.notify()
		// 思考期间又有新的推荐请求：用最新局面重试（可能递归多轮）
		if pending {
			a.mu.Lock()
			rerun := a.triggerAskLocked()
			a.mu.Unlock()
			if !rerun {
				log.Printf("[advisor] 排队重试已过期（不再轮到我方），忽略")
			}
		}
	}()

	// 按对局节奏（超快/5分钟/15分钟…）与本回合已耗时动态决定思考时长，
	// 避免固定 movetime 在快棋里把时间耗光导致超时判负
	a.mu.Lock()
	mt := a.effectiveMovetimeLocked()
	elapsed := time.Duration(0)
	if !a.turnStart.IsZero() {
		elapsed = time.Since(a.turnStart)
	}
	a.mu.Unlock()
	log.Printf("[advisor] 本步思考预算 %dms（本回合已过 %.1fs，对局=%s）", mt, elapsed.Seconds(), a.MatchName())

	best, err := a.engine.BestMove(fen, mt)
	if err != nil {
		log.Printf("[advisor] 引擎错误: %v", err)
		return
	}
	x1, y1, x2, y2, ok := UCIToXY(best)
	if !ok {
		log.Printf("[advisor] 推荐着法解析失败: %s", best)
		return
	}

	a.mu.Lock()
	if version != a.fenVersion {
		a.mu.Unlock()
		log.Printf("[advisor] 局面已变化，丢弃过期推荐 %s", best)
		return
	}
	piece := a.board.PieceAt(x1, y1)
	target := a.board.PieceAt(x2, y2)
	a.lastBest = best
	a.lastBestPiece = piece
	a.lastBestVer = version
	myColor := a.myColorLocked()
	rec := a.onRecommend
	a.mu.Unlock()

	// 通知托管模式（推荐已就绪，可注入走棋）
	if rec != nil {
		rec(best, x1, y1, x2, y2)
	}

	dx1, dy1 := DisplayXY(x1, y1, myColor)
	dx2, dy2 := DisplayXY(x2, y2, myColor)
	if target == 0 {
		log.Printf("[推荐] %s %s (%d,%d) -> (%d,%d)", PieceName(piece), best, dx1, dy1, dx2, dy2)
	} else {
		log.Printf("[推荐] %s %s (%d,%d) 吃 %s (%d,%d)",
			PieceName(piece), best, dx1, dy1, PieceName(target), dx2, dy2)
	}
}

// SetBook 注入开局库（nil 表示不使用）
func (a *Advisor) SetBook(b *Book) {
	a.mu.Lock()
	a.book = b
	a.mu.Unlock()
}

// SetWatcher 注入一个状态变更回调（例如 webui broadcast）
func (a *Advisor) SetWatcher(fn func()) {
	a.mu.Lock()
	a.watcher = fn
	a.mu.Unlock()
}

// SetOnRecommend 注入推荐就绪回调（托管模式用它自动走棋）
// fn 会在锁外被调用，携带 UCI 走法与协议坐标
func (a *Advisor) SetOnRecommend(fn func(uci string, x1, y1, x2, y2 int)) {
	a.mu.Lock()
	a.onRecommend = fn
	a.mu.Unlock()
}

// SetOnResult 注入对局结束回调（播报胜利/失败音效用）。
// fn 在锁外被调用，参数为 ResultWin / ResultLose / ResultDraw / ResultUnknown。
func (a *Advisor) SetOnResult(fn func(resultType int)) {
	a.mu.Lock()
	a.onResult = fn
	a.mu.Unlock()
}

// SetAutoPlayState 更新托管开关状态（仅用于 UI 展示）
func (a *Advisor) SetAutoPlayState(on bool) {
	a.mu.Lock()
	if a.autoPlay == on {
		a.mu.Unlock()
		return
	}
	a.autoPlay = on
	a.mu.Unlock()
	a.notify()
}

// GetMatchID 返回当前对局 ID（0 表示无对局）
func (a *Advisor) GetMatchID() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.curMatchID
}

// LastBest 返回当前推荐着法（UCI），无推荐时为空串
func (a *Advisor) LastBest() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastBest
}

// PendingRecommend 返回"当前仍然有效、可以直接落子"的推荐。
// 托管重新开启时用它补发：以前推荐在托管关闭期间被丢弃，导致开启后无棋可走。
// 有效性 = 局面版本没变 + 仍轮到我方走。
func (a *Advisor) PendingRecommend() (uci string, x1, y1, x2, y2 int, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lastBest == "" || a.board == nil || a.curMatchID == 0 || a.mySeat < 0 || a.redSeat < 0 {
		return "", 0, 0, 0, 0, false
	}
	if a.lastBestVer != a.fenVersion {
		return "", 0, 0, 0, 0, false
	}
	if a.board.SideRed != (a.myColorLocked() == 1) {
		return "", 0, 0, 0, 0, false
	}
	bx1, by1, bx2, by2, bok := UCIToXY(a.lastBest)
	if !bok {
		return "", 0, 0, 0, 0, false
	}
	return a.lastBest, bx1, by1, bx2, by2, true
}

// Refresh 主动重算一次推荐（没有新的对局报文时，也能让托管恢复走棋）。
// 已在我方走棋回合、且当前没有思考任务时才触发。
func (a *Advisor) Refresh() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.thinking || a.board == nil || a.curMatchID == 0 || a.mySeat < 0 || a.redSeat < 0 {
		return
	}
	if a.board.SideRed != (a.myColorLocked() == 1) {
		return
	}
	a.turnStart = time.Now()
	a.triggerAskLocked()
}

// IsMyTurn 当前是否轮到我方走棋（托管注入前校验用）
func (a *Advisor) IsMyTurn() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mySeat < 0 || a.redSeat < 0 || a.board == nil || a.curMatchID == 0 {
		return false
	}
	wantRed := a.myColorLocked() == 1
	return a.board.SideRed == wantRed
}

// TurnElapsedSec 返回轮到我方后已过去的秒数（用于走棋报文 roundtime）
func (a *Advisor) TurnElapsedSec() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turnStart.IsZero() {
		return 0
	}
	return int(time.Since(a.turnStart).Seconds())
}

// MatchName 返回当前对局名称（如"15分钟场"、"超快"）
func (a *Advisor) MatchName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.matchName
}

// effectiveMovetimeLocked 依据对局时长档位与本回合已耗时决定本次思考上限。
// 目的：固定 3 秒思考在超快/快棋里会直接把时间耗尽导致超时判负。需持锁调用。
func (a *Advisor) effectiveMovetimeLocked() int {
	base := a.movetimeMs
	if base <= 0 {
		base = 3000
	}
	mt := base
	name := a.matchName

	switch {
	// 注意顺序：长档位必须先判断，"15分钟场"里包含"5分钟"子串
	case strings.Contains(name, "超快"):
		mt = 500
	case strings.Contains(name, "快棋"):
		mt = 800
	case strings.Contains(name, "1分钟"), strings.Contains(name, "2分钟"):
		mt = 300
	case strings.Contains(name, "3分钟"):
		mt = 600
	case strings.Contains(name, "10分钟"):
		mt = 1600
	case strings.Contains(name, "15分钟"), strings.Contains(name, "20分钟"):
		mt = 2500
	case strings.Contains(name, "5分钟"):
		mt = 900
	}

	// 本回合拖得越久，思考越短：先保证不超时，再谈棋力
	if !a.turnStart.IsZero() {
		el := time.Since(a.turnStart)
		switch {
		case el > 4*time.Second:
			mt = 400
		case el > 2*time.Second && mt > 900:
			mt = 900
		}
	}

	if mt > base {
		mt = base
	}
	if mt < 300 {
		mt = 300
	}
	return mt
}

// PieceAt 返回协议坐标 (x,y) 处的棋子字符（0=空）
func (a *Advisor) PieceAt(x, y int) byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.board == nil {
		return 0
	}
	return a.board.PieceAt(x, y)
}

// notify 在锁外异步调用 watcher，避免重入锁死锁
func (a *Advisor) notify() {
	a.mu.Lock()
	w := a.watcher
	a.mu.Unlock()
	if w != nil {
		go w()
	}
}

// seatColorNameLocked 需持锁调用
func (a *Advisor) seatColorNameLocked(seat int) string {
	if a.redSeat >= 0 && seat >= 0 {
		if seat == a.redSeat {
			return "红方"
		}
		return "黑方"
	}
	if seat == 1 {
		return "红方"
	}
	return "黑方"
}

// seatIsRedLocked 判断某席位是否为红方席位；redSeat 未知时回退到 seat==1
func (a *Advisor) seatIsRedLocked(seat int) bool {
	if a.redSeat >= 0 {
		return seat == a.redSeat
	}
	return seat == 1
}

// Snapshot 返回当前状态的完整快照
func (a *Advisor) Snapshot() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()

	var cells [10][9]string
	if a.board != nil {
		for y := 0; y < 10; y++ {
			for x := 0; x < 9; x++ {
				c := a.board.Cells[y][x]
				if c == 0 {
					cells[y][x] = ""
				} else {
					cells[y][x] = string(c)
				}
			}
		}
	}

	curSide := -1
	fen := ""
	if a.board != nil {
		if a.board.SideRed {
			curSide = 1
		} else {
			curSide = 0
		}
		fen = a.board.ToFEN()
	}

	var rec *MoveMark
	if a.lastBest != "" && a.curMatchID != 0 {
		x1, y1, x2, y2, ok := UCIToXY(a.lastBest)
		if ok {
			rec = &MoveMark{
				FromX: x1, FromY: y1,
				ToX: x2, ToY: y2,
				Piece: PieceName(a.lastBestPiece),
				UCI:   a.lastBest,
			}
		}
	}

	var lastMoveCopy *MoveMark
	if a.lastMove != nil {
		lm := *a.lastMove
		lastMoveCopy = &lm
	}

	hist := make([]HistoryEntry, len(a.history))
	copy(hist, a.history)

	return Snapshot{
		Active:     a.curMatchID != 0,
		MatchID:    a.curMatchID,
		MatchName:  a.matchName,
		Cells:      cells,
		MyColor:    a.myColorLocked(),
		MySeat:     a.mySeat,
		RedSeat:    a.redSeat,
		CurSide:    curSide,
		LastMove:   lastMoveCopy,
		Recommend:  rec,
		History:    hist,
		Thinking:   a.thinking,
		AutoPlay:   a.autoPlay,
		FEN:        fen,
		Result:     a.result,
		ResultType: a.resultType,
		Updated:    time.Now().UnixMilli(),
	}
}

// Stop 停止内部引擎
func (a *Advisor) Stop() {
	if a.engine != nil {
		_ = a.engine.Stop()
	}
}
