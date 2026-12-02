// Package platform 抽象"对局报文来源"的平台差异。
//
// 背景（2026-11-28 实抓样本确认）：
//   - 天天象棋（微信小游戏 appid=wx0c852640e4324692，Unity 工程名 chinachess）
//     的对局长连接是 wss://wxminigame.srv.jjmatch.cn:443，
//     推送长连接是 msgdx.srv.jj.cn，资源 CDN 是 chinachess-m.cache.jj.cn。
//     也就是说天天象棋用的就是 JJ 的后台，走的是微信进程 + 系统代理。
//   - 两端共用的报文格式（S→C 与 C→S 都是）：
//     [4 字节 header][4 字节 JSON 长度，小端][JSON]
//     其中走棋/轮次字段是 chessmove_ack_msg / chessmove_req_msg：
//     matchid、seat、beginposx、beginposy、endposx、endposy、movetype、nextseat、roundtime
//     坐标系与 engine/coord.go 完全一致（x 0..8 列，y 0..9 行，红方底线 y=0）。
//
// 因此"兼容天天象棋和 JJ 象棋"并不需要写两套逻辑：
//   - 共用：报文解包（DecodeEnvelope）、走棋解析（ParseMoveJSON）、
//     轮次校验（ValidateTurnChain）、局面/引擎/开局库（engine 包）。
//   - 差异：只在"客户端上行帧头 + 登录握手 + 客户端是否走系统代理"，
//     由各 Adapter 的 BuildClientMovePayload 体现。
//
// 命名约定：
//
//	Family   —— 目标域名族（jjmatch / jj），决定该不该解密，与客户端无关。
//	Kind     —— 客户端平台（tt 微信小游戏 / jj 独立客户端），决定上行帧怎么造。
//	Kind 无法只靠域名判定（两端可能连同一个 srv 服），所以用首帧 header 判定，
//	判不出来时保持 KindUnknown，绝不猜——猜错就会把错误帧注入对局里。
package platform

import (
	"chessmaster/engine"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Family 目标域名族
type Family string

const (
	FamilyUnknown Family = "unknown"
	FamilyJJMatch Family = "jjmatch" // *.srv.jjmatch.cn：小游戏对局/大厅长连接所在
	FamilyJJ      Family = "jj"      // *.srv.jj.cn：大厅/推送长连接
	// FamilyQQChess 天天象棋腾讯版（微信小程序）：*.qqchess.qq.com
	// 实测 2026-11-29 对局链路全部落在这一族域名上，与 JJ 家族完全不同
	FamilyQQChess Family = "qqchess"
)

// Kind 客户端平台
type Kind string

const (
	KindUnknown Kind = "unknown"
	KindTT      Kind = "tt" // 天天象棋（微信小游戏）
	KindJJ      Kind = "jj" // JJ 象棋（桌面/手机客户端）
)

// FamilyOf 按目标域名判定域名族（与代理解密白名单口径一致）
func FamilyOf(host string) Family {
	h := strings.ToLower(host)
	if i := strings.LastIndex(h, ":"); i > 0 && !strings.Contains(h[i:], "]") {
		h = h[:i]
	}
	switch {
	case h == "srv.jjmatch.cn", strings.HasSuffix(h, ".srv.jjmatch.cn"):
		return FamilyJJMatch
	case h == "srv.jj.cn", strings.HasSuffix(h, ".srv.jj.cn"):
		return FamilyJJ
	case strings.HasSuffix(h, ".qqchess.qq.com"), h == "qqchess.qq.com":
		// 天天象棋腾讯版（小程序）的登录/大厅/对局链路
		return FamilyQQChess
	}
	return FamilyUnknown
}

// ---- 二进制帧解包 ----

// ErrShortFrame 帧长不足 8 字节，不可能是 [header][len][json]
var ErrShortFrame = errors.New("platform: 帧长度不足 8 字节")

// Envelope 解包后的二进制协议帧
type Envelope struct {
	Header uint32 // 前 4 字节标志
	JSON   []byte // JSON 明文（已去掉包装）
}

// JSONStr 返回 JSON 字符串
func (e *Envelope) JSONStr() string { return string(e.JSON) }

// DecodeEnvelope 按 [4 字节 header][4 字节 JSON 长度（小端）][JSON] 解包。
// 只做长度与 JSON 形状校验，不做语义解析，调用方自己决定解析什么消息。
func DecodeEnvelope(data []byte) (*Envelope, error) {
	if len(data) < 8 {
		return nil, fmt.Errorf("%w: %d", ErrShortFrame, len(data))
	}
	header := binary.LittleEndian.Uint32(data[0:4])
	jsonLen := int(binary.LittleEndian.Uint32(data[4:8]))
	if jsonLen <= 0 {
		return nil, fmt.Errorf("platform: JSON 长度非法 %d (header=%08X)", jsonLen, header)
	}
	if 8+jsonLen > len(data) {
		return nil, fmt.Errorf("platform: JSON 长度越界 %d > %d (header=%08X)", jsonLen, len(data)-8, header)
	}
	body := data[8 : 8+jsonLen]
	if !LooksLikeJSON(body) {
		return nil, fmt.Errorf("platform: 载荷不是 JSON (header=%08X, %d 字节)", header, len(body))
	}
	return &Envelope{Header: header, JSON: body}, nil
}

// LooksLikeJSON 粗略判断是否以 { 或 [ 开头的合法 UTF-8
func LooksLikeJSON(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	return (b[0] == '{' || b[0] == '[') && json.Valid(b)
}

// ---- 走棋解析（两端共用） ----

// Move 一条走棋记录（服务器确认包或客户端请求包）
type Move struct {
	MatchID   int64
	Seat      int // 走这步的席位，0/1
	BeginX    int
	BeginY    int
	EndX      int
	EndY      int
	MoveType  int
	NextSeat  int // 走完这步轮到谁（服务器权威轮次）
	RoundTime int
	Source    string // chess_ack_msg / chess_req_msg
	IsAck     bool   // true=服务器确认包（唯一可信），false=客户端请求包
}

// UCI 转成引擎可用的 UCI 走法（坐标系与 FEN/UCI 一致，无需翻转）
func (m Move) UCI() string { return engine.XYToUCI(m.BeginX, m.BeginY, m.EndX, m.EndY) }

func (m Move) String() string {
	return fmt.Sprintf("[%d] seat=%d %s (%d,%d)->(%d,%d) movetype=%d nextseat=%d %ds",
		m.MatchID, m.Seat, m.UCI(), m.BeginX, m.BeginY, m.EndX, m.EndY,
		m.MoveType, m.NextSeat, m.RoundTime)
}

type moveMessage struct {
	ChessAckMsg *struct {
		MatchID int64      `json:"matchid"`
		Move    *moveField `json:"chessmove_ack_msg"`
	} `json:"chess_ack_msg"`
	ChessReqMsg *struct {
		MatchID int64      `json:"matchid"`
		Move    *moveField `json:"chessmove_req_msg"`
	} `json:"chess_req_msg"`
}

type moveField struct {
	BeginPosX int `json:"beginposx"`
	BeginPosY int `json:"beginposy"`
	EndPosX   int `json:"endposx"`
	EndPosY   int `json:"endposy"`
	Seat      int `json:"seat"`
	MoveType  int `json:"movetype"`
	NextSeat  int `json:"nextseat"`
	RoundTime int `json:"roundtime"`
}

// ParseMoveJSON 从 JSON 报文里取走棋信息；没有走棋字段时返回 ok=false 且 err=nil
func ParseMoveJSON(jsonBytes []byte) (mv Move, ok bool, err error) {
	start := -1
	for i, c := range jsonBytes {
		if c == '{' {
			start = i
			break
		}
	}
	if start < 0 {
		return Move{}, false, nil
	}
	var msg moveMessage
	if err := json.Unmarshal(jsonBytes[start:], &msg); err != nil {
		return Move{}, false, err
	}
	var f *moveField
	switch {
	case msg.ChessAckMsg != nil && msg.ChessAckMsg.Move != nil:
		f = msg.ChessAckMsg.Move
		mv.MatchID = msg.ChessAckMsg.MatchID
		mv.Source = "chess_ack_msg"
		mv.IsAck = true
	case msg.ChessReqMsg != nil && msg.ChessReqMsg.Move != nil:
		f = msg.ChessReqMsg.Move
		mv.MatchID = msg.ChessReqMsg.MatchID
		mv.Source = "chess_req_msg"
	default:
		return Move{}, false, nil
	}
	mv.Seat = f.Seat
	mv.BeginX, mv.BeginY = f.BeginPosX, f.BeginPosY
	mv.EndX, mv.EndY = f.EndPosX, f.EndPosY
	mv.MoveType = f.MoveType
	mv.NextSeat = f.NextSeat
	mv.RoundTime = f.RoundTime
	return mv, true, nil
}

// ValidateTurnChain 校验一串服务器确认包的轮次是否自洽：
// 每条 beginpos 在棋盘内、seat 与下一条 nextseat 前后衔接。
// 这是"该谁走下一步"的权威依据——报文里带 nextseat，不需要靠猜。
func ValidateTurnChain(moves []Move) error {
	for i, m := range moves {
		if m.BeginX < 0 || m.BeginX > 8 || m.EndX < 0 || m.EndX > 8 ||
			m.BeginY < 0 || m.BeginY > 9 || m.EndY < 0 || m.EndY > 9 {
			return fmt.Errorf("第 %d 步坐标越界: %s", i+1, m)
		}
		if m.Seat != 0 && m.Seat != 1 {
			return fmt.Errorf("第 %d 步 seat 非法: %s", i+1, m)
		}
		if m.NextSeat != 0 && m.NextSeat != 1 {
			return fmt.Errorf("第 %d 步 nextseat 非法: %s", i+1, m)
		}
		if i > 0 && moves[i-1].NextSeat != m.Seat {
			return fmt.Errorf("第 %d 步轮次断裂: 上一步 nextseat=%d, 本步 seat=%d (%s)",
				i+1, moves[i-1].NextSeat, m.Seat, m)
		}
	}
	return nil
}

// ---- Adapter 接口 ----

// ErrNeedSample JJ 客户端尚未抓到真实上行样本，拒绝凭空构造帧
var ErrNeedSample = errors.New("platform: 缺少真实上行样本，拒绝构造帧（先抓一份再实现）")

// Adapter 平台适配器：只承载"差异"，共用逻辑留在本包上层的函数里
type Adapter interface {
	Kind() Kind
	Name() string
	// BuildClientMovePayload 构造 C→S 走棋 payload（不含 WebSocket 掩码，由 proxy 负责加掩码）
	BuildClientMovePayload(m Move) ([]byte, error)
	// ClientHeader 该客户端上行二进制帧头（未知返回 0）
	ClientHeader() uint32
}

// TTAdapter 天天象棋（微信小游戏）适配器
type TTAdapter struct{}

func (TTAdapter) Kind() Kind           { return KindTT }
func (TTAdapter) Name() string         { return "天天象棋（微信小游戏）" }
func (TTAdapter) ClientHeader() uint32 { return TTClientHeader }

// JJAdapter JJ 象棋（桌面/手机客户端）适配器（占位，等真实样本）
type JJAdapter struct{}

func (JJAdapter) Kind() Kind           { return KindJJ }
func (JJAdapter) Name() string         { return "JJ象棋（客户端）" }
func (JJAdapter) ClientHeader() uint32 { return 0 }

// AdapterByKind 按平台取适配器
func AdapterByKind(k Kind) Adapter {
	switch k {
	case KindTT:
		return TTAdapter{}
	case KindJJ:
		return JJAdapter{}
	}
	return nil
}
