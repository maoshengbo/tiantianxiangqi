package qqproto

import (
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"sync"
)

// ErrNotReady 会话缺少构造上行报文所需的信息（模板/房间/密钥）
var ErrNotReady = errors.New("qqproto: 会话尚未就绪（缺模板/房间/密钥）")

// EventKind 会话解析出的事件类型
type EventKind int

const (
	EventNone      EventKind = iota
	EventLogin               // 拿到 sSecKey，后续可解密
	EventGameBegin           // 开局
	EventMove                // 一步走棋
	EventSeat                // 从客户端请求里确认了席位（gameKey 不可靠时兜底）
)

// MoveInfo 一步走棋（坐标为棋盘坐标 x=0..8 / y=0..9，红方底=0）
type MoveInfo struct {
	Seat     int
	X1, Y1   int // 引擎坐标（红方底=0）
	X2, Y2   int
	RX1, RY1 int // 原始协议坐标（1..9 / 1..10），仅用于排查
	RX2, RY2 int
	NextSeat int
	Piece    int // 协议棋子序号 0..31
	Seq      int32
}

// Update 一帧解析结果（供上层喂给 advisor）
type Update struct {
	Kind    EventKind
	MsgID   int64
	Uin     int64
	MySeat  int
	RedSeat int
	MatchID int64
	Move    MoveInfo
	GameKey string
	FEN     string
	BoardOK bool
	ErrNote string
	// RedSide 开局帧里的 iRedSide 原始值（1=我方红 0=我方黑）
	RedSide int
	// MyColor 我方颜色（1=红 0=黑 -1=未知），开局帧即可给出
	MyColor int
	// GameBeginDiag 开局帧末尾若干未知 i32 的原始值（判色实验用）
	GameBeginDiag []int
}

// Session 保存一条 WS 连接上的登录密钥、棋盘与席位信息。
// 两个方向（C→S / S→C）可并发调用 HandleFrame。
type Session struct {
	mu      sync.Mutex
	key     []byte
	uin     int64
	board   *Board
	mySeat  int
	redSeat int
	roomID  int64
	tableID int64
	matchID int64
	tmpl    *Package // 最近一条客户端报文，作为构造上行报文的模板
	warned  bool
	// seatByClient 表示席位已由客户端自己的走棋请求确认（优先于 gameKey）
	seatByClient bool
	// firstSeat 本局第一步棋的席位（先手方必为红方），用于判断红黑是否需要翻转显示
	firstSeat int
	// myColor 我方颜色：1=红 0=黑 -1=未知。由「红方序号区间」与「我方走棋序号区间」比较得出。
	myColor int
	// redAtLow 红方是否位于协议低行（由首手起点行区判定），决定坐标变换方向。
	redAtLow bool
	// redSerialLow 红方棋子序号是否在 0..15（由首手棋子序号判定）。
	redSerialLow bool
	// redSerialKnown 首手是否已解析（红方序号区间是否已知）。
	redSerialKnown bool
	// userSerialLow 我方自己走棋的棋子序号是否在 0..15（来自客户端请求，-1 未知）。
	userSerialLow int
}

// NewSession 创建空会话
func NewSession() *Session {
	return &Session{
		board:         NewBoard(),
		mySeat:        -1,
		redSeat:       -1,
		firstSeat:     -1,
		myColor:       -1,
		redAtLow:      true,
		userSerialLow: -1,
	}
}

// updateColor 判定我方红黑，并把 redSeat 校正为与之一致的席位。
// 优先用「棋子序号区间」比较（最可靠）；否则用「我方席位 == 红方席位」比较。
// 调用方需持有 s.mu。
func (s *Session) updateColor() {
	if s.mySeat < 0 {
		return
	}
	color := -1
	if s.redSerialKnown && s.userSerialLow >= 0 {
		if s.userSerialLow == boolToInt(s.redSerialLow) {
			color = 1
		} else {
			color = 0
		}
	} else if s.redSeat >= 0 {
		if s.mySeat == s.redSeat {
			color = 1
		} else {
			color = 0
		}
	}
	if color < 0 {
		return
	}
	s.myColor = color
	// 让 redSeat 与 myColor 成对一致，保证 advisor 的 (mySeat==redSeat) 判断正确。
	if color == 1 {
		s.redSeat = s.mySeat
	} else {
		s.redSeat = 1 - s.mySeat
	}
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Ready 返回是否已拿到解密密钥
func (s *Session) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.key) == 16
}

// TakeNoKeyWarning 返回是否应当提示“缺密钥”（同一会话只提示一次）
func (s *Session) TakeNoKeyWarning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.warned {
		return false
	}
	s.warned = true
	return true
}

// Board 返回当前棋盘（只读用途；调用方自行保证并发语义）
func (s *Session) Board() *Board {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.board
}

// MySeat / RedSeat 查询席位
func (s *Session) MySeat() int  { s.mu.Lock(); defer s.mu.Unlock(); return s.mySeat }
func (s *Session) RedSeat() int { s.mu.Lock(); defer s.mu.Unlock(); return s.redSeat }

// ColorInverted 旧版本用于“我方永远在下方”导致的红黑翻转。
// 现在棋盘已在 SetFromGrid/Apply 里旋转 180° 并按真实棋色映射，
// 引擎棋盘就是标准红底视角，不再需要前端换色。
func (s *Session) ColorInverted() bool {
	return false
}

// MatchID 返回当前对局 ID（0=未知）。托管注入时用它关联 WS 连接。
func (s *Session) MatchID() int64 { s.mu.Lock(); defer s.mu.Unlock(); return s.matchID }

// PieceIndexAt 返回引擎坐标 (x=0..8, y=0..9，红方底=0) 处棋子的协议序号，
// 空位或越界返回 -1。上行走棋报文需要的是协议序号而不是 FEN 字符。
func (s *Session) PieceIndexAt(x, y int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.board == nil || x < 0 || x > 8 || y < 0 || y > 9 {
		return -1
	}
	return s.board.Index[y][x]
}

// HandleFrame 处理一帧 WebSocket 载荷。
// fromClient 为 true 表示 C→S（用于记录构造上行报文的模板，不更新棋盘）。
func (s *Session) HandleFrame(payload []byte, fromClient bool) (*Update, error) {
	pkg, err := DecodePackage(payload)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if pkg.UUin != 0 {
		s.uin = pkg.UUin
	}
	if fromClient {
		if s.matchID == 0 {
			s.matchID = pkg.IRoomID
		}
		s.tmpl = pkg
		return s.confirmSeatFromClient(pkg), nil
	}
	if pkg.MsgID == MsgLogin {
		return s.onLogin(pkg)
	}
	if !pkg.HasMsgBody || len(pkg.MsgBody) == 0 {
		return nil, nil
	}
	body := pkg.MsgBody
	if pkg.Encrypted() {
		if len(s.key) != 16 {
			return nil, ErrNoKey
		}
		dec, derr := ZSaDecrypt(body, s.key, len(body))
		if derr != nil {
			return nil, derr
		}
		body = dec
	}
	if pkg.MsgID != MsgRoomEvent {
		return nil, nil
	}
	return s.onRoomEvent(body)
}

// confirmSeatFromClient 从客户端自己的走棋请求（TRequestPlay, cmd=17）读取 seatID。
// 部分对局的 gameKey 席位字段不可靠（两段都是 0），客户端请求里的席位才是真实席位。
// 调用方需持有 s.mu。
func (s *Session) confirmSeatFromClient(pkg *Package) *Update {
	if pkg.MsgID != MsgPlayReq || !pkg.HasMsgBody || len(s.key) != 16 {
		return nil
	}
	body := pkg.MsgBody
	if pkg.Encrypted() {
		dec, err := ZSaDecrypt(body, s.key, len(body))
		if err != nil {
			return nil
		}
		body = dec
	}
	seat := -1
	var inner []byte
	r := &jceReader{b: body}
	_ = r.fields(func(tag, typ int) error {
		switch tag {
		case 3:
			seat = int(r.intVal(typ))
		case 4:
			inner = r.bytesVal(typ)
		default:
			r.skip(typ)
		}
		return nil
	})
	// 只在“走棋”请求（内层 cmd=17）上采信，避免其它 86004 请求误判
	if len(inner) == 0 || inner[0] != 17 {
		return nil
	}
	if seat != 0 && seat != 1 {
		return nil
	}
	if s.seatByClient && s.mySeat == seat {
		return nil
	}
	s.mySeat = seat
	s.seatByClient = true
	// 记录「我方自己走棋」的棋子序号区间（内层 cmd=17 后第 10 字节为棋子序号）。
	if len(inner) > 10 {
		if int(inner[10]) < 16 {
			s.userSerialLow = 1
		} else {
			s.userSerialLow = 0
		}
		s.updateColor()
	}
	return &Update{
		Kind:    EventSeat,
		MsgID:   pkg.MsgID,
		Uin:     s.uin,
		MySeat:  s.mySeat,
		RedSeat: s.redSeat,
		MyColor: s.myColor,
		MatchID: s.matchID,
	}
}

// onLogin 解析 85001 响应：uUin / sSecKey → 报文密钥
func (s *Session) onLogin(pkg *Package) (*Update, error) {
	var uin int64
	var sec []byte
	r := &jceReader{b: pkg.MsgBody}
	_ = r.fields(func(tag, typ int) error {
		switch tag {
		case 1:
			uin = r.intVal(typ)
		case 10:
			sec = r.bytesVal(typ)
		default:
			r.skip(typ)
		}
		return nil
	})
	if uin != 0 {
		s.uin = uin
	}
	if len(sec) == 0 {
		return nil, nil // 不是登录成功包
	}
	key, err := DeriveKey(sec, s.uin)
	if err != nil {
		return nil, err
	}
	s.key = key
	return &Update{Kind: EventLogin, MsgID: pkg.MsgID, Uin: s.uin}, nil
}

// onRoomEvent 解析 86005：信封 + 事件负载
func (s *Session) onRoomEvent(body []byte) (*Update, error) {
	var payload []byte
	r := &jceReader{b: body}
	_ = r.fields(func(tag, typ int) error {
		switch tag {
		case 0:
			r.intVal(typ)
		case 1:
			if v := r.intVal(typ); v != 0 {
				s.roomID = v
			}
		case 2:
			if v := r.intVal(typ); v != 0 {
				s.tableID = v
			}
		case 4:
			payload = r.bytesVal(typ)
		default:
			r.skip(typ)
		}
		return nil
	})
	if s.matchID == 0 {
		if s.tableID != 0 {
			s.matchID = s.tableID
		} else {
			s.matchID = s.roomID
		}
	}
	if len(payload) < 8 {
		return nil, nil
	}
	switch int(payload[0]) {
	case CmdGameBegin:
		return s.onGameBegin(payload)
	case CmdMoveResult:
		return s.onMoveResult(payload)
	}
	return nil, nil
}

// binReader 读取事件负载里的定长小端字段
type binReader struct {
	b []byte
	p int
}

func (r *binReader) i8() int {
	if r.p >= len(r.b) {
		return 0
	}
	v := int(int8(r.b[r.p]))
	r.p++
	return v
}

func (r *binReader) u8() int {
	if r.p >= len(r.b) {
		return 0
	}
	v := int(r.b[r.p])
	r.p++
	return v
}

func (r *binReader) i16be() int {
	if r.p+2 > len(r.b) {
		return 0
	}
	v := int(int16(binary.BigEndian.Uint16(r.b[r.p:])))
	r.p += 2
	return v
}

func (r *binReader) i32le() int32 {
	if r.p+4 > len(r.b) {
		return 0
	}
	v := int32(binary.LittleEndian.Uint32(r.b[r.p:]))
	r.p += 4
	return v
}

func (r *binReader) skip(n int) {
	if r.p+n <= len(r.b) {
		r.p += n
	} else {
		r.p = len(r.b)
	}
}

func (r *binReader) fixed(n int) []byte {
	if r.p+n > len(r.b) {
		n = len(r.b) - r.p
	}
	s := r.b[r.p : r.p+n]
	r.p += n
	return s
}

func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

// onGameBegin 解析命令字 63：32 个棋子坐标 + 11x12 棋盘格 + 对局标识
func (s *Session) onGameBegin(payload []byte) (*Update, error) {
	r := &binReader{b: payload}
	r.i8() // cmd
	r.i8() // hka
	r.i16be()
	r.i32le() // payload 长度（此处不校验）
	r.skip(4) // 未知
	r.skip(4) // N7
	r.skip(4) // iChessType
	for i := 0; i < 32; i++ {
		r.i32le() // 棋子 x
		r.i32le() // 棋子 y
	}
	var grid [11][12]int32
	for x := 0; x < 11; x++ {
		for y := 0; y < 12; y++ {
			grid[x][y] = r.i32le()
		}
	}
	redSide := int(r.i32le()) // iRedSide（语义待校准，先记录）
	r.fixed(64)
	diag := make([]int, 0, 6)
	diag = append(diag, int(r.i32le()))
	for i := 0; i < 5; i++ {
		diag = append(diag, int(r.i32le()))
	}
	gameKey := cstr(r.fixed(64))

	// 缓存网格：席位/颜色确定后（首步棋）按正确方向重建。
	s.board = NewBoard()
	s.board.SetFromGrid(grid)
	s.resetForGame(gameKey, redSide)

	return &Update{
		Kind:          EventGameBegin,
		MsgID:         MsgRoomEvent,
		Uin:           s.uin,
		MySeat:        s.mySeat,
		RedSeat:       s.redSeat,
		MatchID:       s.matchID,
		GameKey:       gameKey,
		FEN:           s.board.FEN(true),
		BoardOK:       true,
		RedSide:       redSide,
		MyColor:       s.myColor,
		GameBeginDiag: diag,
	}, nil
}

// resetForGame 清空上一局的席位/颜色状态，再用本局开局帧重新判定。
// seatByClient 也按局重置，否则上一局客户端确认的席位会让本局 gameKey 永远失效。
func (s *Session) resetForGame(gameKey string, redSide int) {
	s.mySeat = -1
	s.redSeat = -1
	s.seatByClient = false
	s.myColor = -1
	s.firstSeat = -1
	s.redAtLow = true
	s.redSerialLow = false
	s.redSerialKnown = false
	s.userSerialLow = -1

	s.parseSeat(gameKey)
	// 开局帧 iRedSide 即红方席位（0/1）；无效值不猜红方席位。
	if redSide == 0 || redSide == 1 {
		s.redSeat = redSide
	}
	if s.mySeat >= 0 && s.redSeat >= 0 {
		if s.mySeat == s.redSeat {
			s.myColor = 1
		} else {
			s.myColor = 0
		}
	}
}

// parseSeat 从 gameKey 里解析我方席位。
// 实测格式：<uin>_<seat>_<oppUin>_<oppSeat>_<时间戳>
func (s *Session) parseSeat(gameKey string) {
	if s.seatByClient {
		return // 已由客户端请求确认真实席位，gameKey 不可靠时不要覆盖
	}
	parts := strings.Split(gameKey, "_")
	if len(parts) < 4 {
		return
	}
	// 两段席位相同意味着该字段缺失或不可靠，不能据此把我方判成某一颜色。
	if parts[1] == parts[3] {
		return
	}
	uinStr := strconv.FormatInt(s.uin, 10)
	switch uinStr {
	case parts[0]:
		if v, err := strconv.Atoi(parts[1]); err == nil && (v == 0 || v == 1) {
			s.mySeat = v
		}
	case parts[2]:
		if v, err := strconv.Atoi(parts[3]); err == nil && (v == 0 || v == 1) {
			s.mySeat = v
		}
	}
}

// onMoveResult 解析命令字 49：走棋方席位 + 起止坐标 + 棋子序号 + 步序
func (s *Session) onMoveResult(payload []byte) (*Update, error) {
	r := &binReader{b: payload}
	cmd := r.i8()
	hka := r.i8()
	r.i16be()
	r.i32le()
	if cmd != CmdMoveResult {
		return nil, nil
	}
	seat := hka
	r.i8() // 标志位（实测 95）
	r.i8() // 位域（未使用）
	x := r.i8()
	y := r.i8()
	nx := r.i8()
	ny := r.i8()
	chess := r.i8()
	r.i8()
	seq := r.i32le()

	if x < 1 || x > 9 || y < 1 || y > 10 || nx < 1 || nx > 9 || ny < 1 || ny > 10 {
		return &Update{Kind: EventNone, MsgID: MsgRoomEvent, ErrNote: "坐标越界"}, nil
	}
	// 仅记录首手席位（先手方=红方）用于日志；红方席位已在开局固定为 0，
	// 不再用棋子序号反推颜色（一旦推错就会整盘红黑/左右翻转）。
	// 首手即红方：用首手起点的协议行判断我方颜色（协议是「我方视角」，我方棋子恒在低行）。
	//   · 首手起点在低行(1..5) → 我方棋子先走 → 我方执红
	//   · 首手起点在高行(6..10) → 对手棋子先走 → 我方执黑
	if s.firstSeat < 0 {
		// 客户端自己的走棋请求会先于服务器首手到达；若首手到来时我方席位仍未知，
		// 说明先手是对手，可据此补全我方为黑方。若随后收到客户端请求，仍以请求为准。
		if s.mySeat < 0 && (seat == 0 || seat == 1) {
			s.mySeat = 1 - seat
		}
		s.firstSeat = seat
		// 首手即红方 → 红方席位 = 首手席位（权威，替代不可靠的 gameKey 猜测）。
		s.redSeat = seat
		// 首手起点行区决定红方在协议低行还是高行（决定坐标变换方向）。
		s.redAtLow = y <= 5
		// 首手棋子序号区间即红方序号区间。
		s.redSerialLow = chess >= 0 && chess < 16
		s.redSerialKnown = true
		// 让日志 FEN 的朝向与棋色随本局自适应。
		s.board.RedAtLow = s.redAtLow
		s.board.RedLow = s.redSerialLow
		s.updateColor()
	}

	moved := s.board.Apply(x, y, nx, ny)
	nextSeat := 1 - seat
	sideRed := s.redSeat != 0
	if s.redSeat >= 0 {
		sideRed = nextSeat == s.redSeat
	}
	// 把协议坐标转到引擎坐标（红方底=0），朝向由「红方在协议哪一行区」决定：
	//   · 红方在低行 → 平移 (x-1,y-1)，红方落引擎底部
	//   · 红方在高行 → 旋转 180° (9-x,10-y)，红方落引擎底部
	var ex1, ey1, ex2, ey2 int
	if s.redAtLow {
		ex1, ey1, ex2, ey2 = x-1, y-1, nx-1, ny-1
	} else {
		ex1, ey1, ex2, ey2 = 9-x, 10-y, 9-nx, 10-ny
	}
	return &Update{
		Kind:    EventMove,
		MsgID:   MsgRoomEvent,
		Uin:     s.uin,
		MySeat:  s.mySeat,
		RedSeat: s.redSeat,
		MyColor: s.myColor,
		MatchID: s.matchID,
		Move: MoveInfo{
			Seat:     seat,
			X1:       ex1,
			Y1:       ey1,
			X2:       ex2,
			Y2:       ey2,
			RX1:      x,
			RY1:      y,
			RX2:      nx,
			RY2:      ny,
			NextSeat: nextSeat,
			Piece:    chess,
			Seq:      seq,
		},
		FEN:     s.board.FEN(sideRed),
		BoardOK: moved >= 0,
	}, nil
}

// BuildMoveRequest 用最近一条客户端报文作模板，构造加密后的走棋帧载荷。
// 入参为引擎坐标（x 0..8 / y 0..9），按我方颜色做反变换：
// 执红 (x,y)→(x+1,y+1)；执黑 (x,y)→(9-x,10-y)。
func (s *Session) BuildMoveRequest(piece, x1, y1, x2, y2 int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tmpl == nil || len(s.key) != 16 || s.tableID == 0 {
		return nil, ErrNotReady
	}
	roomID := s.tmpl.IRoomID
	if roomID == 0 {
		roomID = s.roomID
	}
	if roomID == 0 || s.mySeat < 0 {
		return nil, ErrNotReady
	}
	var px1, py1, px2, py2 int
	if s.redAtLow {
		px1, py1, px2, py2 = x1+1, y1+1, x2+1, y2+1
	} else {
		px1, py1, px2, py2 = 9-x1, 10-y1, 9-x2, 10-y2
	}
	inner := BuildMoveCmd(piece, px1, py1, px2, py2)
	plain := BuildRequestPlay(roomID, s.tableID, int64(s.mySeat), inner)
	enc, err := encryptBody(plain, s.key)
	if err != nil {
		return nil, err
	}
	t := *s.tmpl
	t.ISequence++
	t.IFlag |= 1
	t.MsgType = 0
	t.MsgID = MsgPlayReq
	t.MsgResult = 0
	t.MsgBody = enc
	t.HasMsgBody = true
	out := EncodePackage(&t)
	return out, nil
}

// encryptBody 用 RHb 加密并保证长度对齐
func encryptBody(plain, key []byte) ([]byte, error) {
	if len(key) != 16 {
		return nil, ErrNoKey
	}
	out := RHbEncrypt(plain, key)
	if out == nil {
		return nil, ErrBadCipher
	}
	return out, nil
}

// Encrypt 暴露底层加密（测试用）
func Encrypt(plain, key []byte) []byte { return RHbEncrypt(plain, key) }
