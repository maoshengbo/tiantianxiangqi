// Package proxy - WebSocket 帧解析与双向抗包
package proxy

import (
	"chessmaster/engine"
	"chessmaster/logger"
	"chessmaster/platform"
	"chessmaster/qqproto"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ---- 象棋行棋解析 ----

type chessMoveMsg struct {
	ChessAckMsg *struct {
		MatchID int64            `json:"matchid"`
		Move    *chessMoveFields `json:"chessmove_ack_msg"`
	} `json:"chess_ack_msg"`
	ChessReqMsg *struct {
		MatchID int64            `json:"matchid"`
		Move    *chessMoveFields `json:"chessmove_req_msg"`
	} `json:"chess_req_msg"`
}

type chessMoveFields struct {
	BeginPosX int `json:"beginposx"`
	BeginPosY int `json:"beginposy"`
	EndPosX   int `json:"endposx"`
	EndPosY   int `json:"endposy"`
	Seat      int `json:"seat"`
	MoveType  int `json:"movetype"`
	NextSeat  int `json:"nextseat"`
	RoundTime int `json:"roundtime"`
}

// gameEventMsg 解析对局生命周期事件（服务器推送）
type gameEventMsg struct {
	ChessAckMsg *struct {
		MatchID  int64 `json:"matchid"`
		SetColor *struct {
			RedSeat int `json:"redseat"`
		} `json:"chesssetcolor_ack_msg"`
		GameOver *struct {
			Seat int    `json:"seat"`
			Text string `json:"text"`
		} `json:"chessgameover_ack_msg"`
		// 悔棋请求推送（seat=发起悔棋方；result=1 时视为已生效）
		Regret *struct {
			Seat   int    `json:"seat"`
			Result int    `json:"result"`
			Text   string `json:"text"`
		} `json:"chessregretex_ack_msg"`
		// 悔棋响应确认（result=1 表示对方同意，悔棋生效）
		RespondRegret *struct {
			Seat   int    `json:"seat"`
			Result int    `json:"result"`
			Text   string `json:"text"`
		} `json:"chessrespondregretex_ack_msg"`
		// 认输（seat=认输方即败者；result=1 表示认输成立）——锦标赛对局结束走此报文而非 gameover
		Surrender *struct {
			Seat   int `json:"seat"`
			Result int `json:"result"`
		} `json:"chesssurrender_ack_msg"`
		// 对局结果结算（lossseat=败者席位，type=结束方式：2认输/4超时/10退出/12断线等）
		// 普通对局与锦标赛每局结束都会推送，是权威的"本局结束"信号
		ResultEx *struct {
			LossSeat int `json:"lossseat"`
			Type     int `json:"type"`
		} `json:"chessrespondresultex_ack_msg"`
		// 求和（result=1 表示和棋直接成立；result=0 仅是对方发起求和请求，不结束对局）
		Peace *struct {
			Seat   int `json:"seat"`
			Result int `json:"result"`
		} `json:"chesspeace_ack_msg"`
		// 棋局摆盘开始（每局/锦标赛每轮必推，是新一轮棋盘重置信号）
		LayoutBegin *struct{} `json:"chesslayoutbegin_ack_msg"`
	} `json:"chess_ack_msg"`
	MatchAckMsg *struct {
		MatchID    int64 `json:"matchid"`
		EnterMatch *struct {
			MatchID   int64  `json:"matchid"`
			MatchName string `json:"matchname"`
		} `json:"entermatch_ack_msg"`
		EnterRound *struct {
			SeatOrder int `json:"seatorder"`
		} `json:"enterround_ack_msg"`
	} `json:"match_ack_msg"`
}

// clientEventMsg 客户端发起的对局事件（退出 / 认输 等）
type clientEventMsg struct {
	MatchReqMsg *struct {
		MatchID int64                  `json:"matchid"`
		Leave   map[string]interface{} `json:"leave_req_msg"`
		Exit    map[string]interface{} `json:"exitmatch_req_msg"`
	} `json:"match_req_msg"`
	ChessReqMsg *struct {
		MatchID   int64                  `json:"matchid"`
		Surrender map[string]interface{} `json:"chesssurrender_req_msg"`
	} `json:"chess_req_msg"`
}

// detectGameEvents 从服务器推送中识别对局事件并通知 advisor
func detectGameEvents(body string, advisor *engine.Advisor, autoplay *AutoPlay) {
	if advisor == nil {
		return
	}
	start := strings.Index(body, "{")
	if start < 0 {
		return
	}
	jsonStr := body[start:]
	if idx := strings.Index(jsonStr, "\n\n原始:"); idx >= 0 {
		jsonStr = strings.TrimSpace(jsonStr[:idx])
	}
	var msg gameEventMsg
	if err := json.Unmarshal([]byte(jsonStr), &msg); err != nil {
		return
	}
	if msg.MatchAckMsg != nil {
		if em := msg.MatchAckMsg.EnterMatch; em != nil {
			advisor.OnGameStart(em.MatchID, em.MatchName)
			if autoplay != nil {
				autoplay.Resume() // 新对局开始：恢复轮间暂停的托管
			}
		}
		if er := msg.MatchAckMsg.EnterRound; er != nil {
			// 锦标赛每轮开始只推 enterround（复用 matchid、无 entermatch），
			// 这里必须重置棋盘，否则上一轮棋子残留到本轮
			advisor.OnRoundStart(er.SeatOrder)
			if autoplay != nil {
				autoplay.Resume()
			}
		}
	}
	if msg.ChessAckMsg != nil {
		if sc := msg.ChessAckMsg.SetColor; sc != nil {
			advisor.SetRedSeat(sc.RedSeat)
		}
		// 棋局摆盘开始：每局/每轮必推，作为新一轮棋盘重置的兜底信号
		if msg.ChessAckMsg.LayoutBegin != nil {
			advisor.OnLayoutBegin(msg.ChessAckMsg.MatchID)
			if autoplay != nil {
				autoplay.Resume()
			}
		}
		// —— 对局结束信号（多个报文可能先后到达，advisor 内部按 curMatchID 去重） ——
		if over := msg.ChessAckMsg.GameOver; over != nil {
			// chessgameover_ack_msg.seat=胜者
			advisor.OnGameOver(over.Seat, over.Text)
			if autoplay != nil {
				autoplay.Pause()
			}
		}
		if su := msg.ChessAckMsg.Surrender; su != nil && su.Result == 1 {
			// chesssurrender_ack_msg.seat=认输方（败者），胜者=1-seat（双人局席位仅 0/1）
			reason := "对方认输"
			if advisor.GetMySeat() == su.Seat {
				reason = "你认输"
			}
			advisor.OnGameOver(1-su.Seat, reason)
			if autoplay != nil {
				autoplay.Pause()
			}
		}
		if re := msg.ChessAckMsg.ResultEx; re != nil && re.LossSeat >= 0 {
			// chessrespondresultex_ack_msg.lossseat=败者，胜者=1-lossseat；
			// 认输/超时/断线/绝杀等所有结束方式最终都会推此结算报文（权威结束信号）
			advisor.OnGameOver(1-re.LossSeat, "对局结束")
			if autoplay != nil {
				autoplay.Pause()
			}
		}
		if pk := msg.ChessAckMsg.Peace; pk != nil && pk.Result == 1 {
			// 和棋直接成立（result=1）；result=0 仅是求和请求，对局继续
			advisor.OnGameOver(-1, "和棋")
			if autoplay != nil {
				autoplay.Pause()
			}
		}
		// 悔棋生效：对方同意（respondregretex_ack result=1）或服务器直接确认（regretex_ack result=1）
		if rr := msg.ChessAckMsg.RespondRegret; rr != nil && rr.Result == 1 {
			advisor.OnUndo(rr.Seat, "对方同意悔棋")
		}
		if rg := msg.ChessAckMsg.Regret; rg != nil && rg.Result == 1 {
			advisor.OnUndo(rg.Seat, "悔棋已生效")
		}
	}
}

// detectClientEvents 从客户端发出中识别退出 / 认输 等事件
func detectClientEvents(body string, advisor *engine.Advisor, autoplay *AutoPlay) {
	if advisor == nil {
		return
	}
	start := strings.Index(body, "{")
	if start < 0 {
		return
	}
	jsonStr := body[start:]
	if idx := strings.Index(jsonStr, "\n\n原始:"); idx >= 0 {
		jsonStr = strings.TrimSpace(jsonStr[:idx])
	}
	var msg clientEventMsg
	if err := json.Unmarshal([]byte(jsonStr), &msg); err != nil {
		return
	}
	if msg.MatchReqMsg != nil {
		if msg.MatchReqMsg.Leave != nil {
			advisor.OnGameLeave(msg.MatchReqMsg.MatchID, "离开对局")
		}
		if msg.MatchReqMsg.Exit != nil {
			advisor.OnGameLeave(msg.MatchReqMsg.MatchID, "退出对局")
		}
	}
	// 我方主动认输：立即结束当前对局（认输即负，席位已知时直接判定结果；
	// 服务器随后推的 surrender_ack 结算会被 curMatchID 去重忽略）
	if msg.ChessReqMsg != nil && msg.ChessReqMsg.Surrender != nil {
		if seat := advisor.GetMySeat(); seat >= 0 {
			advisor.OnGameOver(1-seat, "你认输")
		} else {
			advisor.OnGameLeave(msg.ChessReqMsg.MatchID, "我方认输")
		}
		if autoplay != nil {
			autoplay.Pause()
		}
	}
}

// moveEvent 一次行棋解析结果（供打印日志 / 托管屏蔽手动走棋使用）
type moveEvent struct {
	matched bool  // 是否包含行棋数据
	isReq   bool  // 客户端发起的走棋请求（chess_req_msg）
	matchID int64 // 报文携带的对局 ID
}

// parseChessMove 解析字符串中的 JSON，若包含行棋信息则写入行棋日志并打印服务器确认包到终端
func parseChessMove(body, direction string, lg *logger.Logger, advisor *engine.Advisor) moveEvent {
	// 找到第一个 '{'，取子串尝试解析
	start := strings.Index(body, "{")
	if start < 0 {
		return moveEvent{}
	}
	jsonStr := body[start:]
	// 如果包含 "\n原始:" 则只取前半段
	if idx := strings.Index(jsonStr, "\n\n原始:"); idx >= 0 {
		jsonStr = strings.TrimSpace(jsonStr[:idx])
	}

	// 解析统一走 platform 包（与 platform_test 的实抓样本回归共用同一套实现，
	// 避免"生产解析"和"测试解析"两处漂移）
	rec, ok, err := platform.ParseMoveJSON([]byte(jsonStr))
	if err != nil || !ok {
		return moveEvent{}
	}
	matchID := rec.MatchID
	source := rec.Source

	// 1) 写入行棋专用日志（req 和 ack 都记，便于分析坐标系）
	if lg != nil {
		lg.AddChess(&logger.ChessRecord{
			Direction: direction,
			Source:    source,
			MatchID:   matchID,
			Seat:      rec.Seat,
			BeginPosX: rec.BeginX,
			BeginPosY: rec.BeginY,
			EndPosX:   rec.EndX,
			EndPosY:   rec.EndY,
			MoveType:  rec.MoveType,
			NextSeat:  rec.NextSeat,
			RoundTime: rec.RoundTime,
			RawJSON:   jsonStr,
		})
	}

	// 2) 只打印服务器回包到终端，避免请求和回包重复
	if !rec.IsAck {
		return moveEvent{matched: true, isReq: true, matchID: matchID}
	}

	// 3) 通知 advisor（只用服务器确认的 ack，避免棋盘状态错乱）
	if advisor != nil {
		advisor.OnMove(engine.MoveInfo{
			MatchID:  matchID,
			Seat:     rec.Seat,
			X1:       rec.BeginX,
			Y1:       rec.BeginY,
			X2:       rec.EndX,
			Y2:       rec.EndY,
			NextSeat: rec.NextSeat,
			MoveType: rec.MoveType,
		})
	}

	player := seatColorName(advisor, rec.Seat)
	action := "移动"
	if rec.MoveType == 1 {
		action = "吃子"
	}
	nextPlayer := seatColorName(advisor, rec.NextSeat)
	myColor := myColorForDisplay(advisor)
	dx1, dy1 := engine.DisplayXY(rec.BeginX, rec.BeginY, myColor)
	dx2, dy2 := engine.DisplayXY(rec.EndX, rec.EndY, myColor)
	log.Printf("[行棋] [%d] %-3s %s  (%d,%d) -> (%d,%d)  用时:%ds  下一手轮到%s",
		matchID, player, action,
		dx1, dy1, dx2, dy2,
		rec.RoundTime, nextPlayer,
	)
	return moveEvent{matched: true, isReq: false, matchID: matchID}
}

// extractMatchID 从（可能是 pretty 格式化后的）JSON 报文中提取 matchid
var matchIDRe = regexp.MustCompile(`"matchid"\s*:\s*(-?\d+)`)

func extractMatchID(body string) int64 {
	m := matchIDRe.FindStringSubmatch(body)
	if m == nil {
		return 0
	}
	v, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// myColorForDisplay 从 advisor 安全取出我方颜色（不是席位！），nil 时返回 -1
func myColorForDisplay(advisor *engine.Advisor) int {
	if advisor == nil {
		return -1
	}
	return advisor.MyColor()
}

// seatColorName 根据 advisor 的 redSeat 判断 seat 对应「红方」或「黑方」
func seatColorName(advisor *engine.Advisor, seat int) string {
	if advisor != nil {
		return advisor.SeatColorName(seat)
	}
	// nil 时回退
	if seat == 1 {
		return "红方"
	}
	return "黑方"
}

const (
	wsOpcodeContinue = 0x0
	wsOpcodeText     = 0x1
	wsOpcodeBinary   = 0x2
	wsOpcodeClose    = 0x8
	wsOpcodePing     = 0x9
	wsOpcodePong     = 0xA

	wsMaxLogPayload = 64 * 1024 // 单帧最大记录 64KB
)

type wsFrame struct {
	Fin     bool
	Opcode  byte
	Masked  bool
	Payload []byte // 已解掩码，用于日志显示
	Raw     []byte // 原始字节，用于透传
}

func opcodeStr(op byte) string {
	switch op {
	case wsOpcodeText:
		return "TEXT"
	case wsOpcodeBinary:
		return "BINARY"
	case wsOpcodeClose:
		return "CLOSE"
	case wsOpcodePing:
		return "PING"
	case wsOpcodePong:
		return "PONG"
	case wsOpcodeContinue:
		return "CONT"
	default:
		return fmt.Sprintf("0x%X", op)
	}
}

// readWSFrame 从 reader 读取一个完整的 WebSocket 帧
func readWSFrame(r io.Reader) (*wsFrame, error) {
	header := make([]byte, 2)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, err
	}

	fin := (header[0] & 0x80) != 0
	opcode := header[0] & 0x0F
	masked := (header[1] & 0x80) != 0
	payloadLen := int64(header[1] & 0x7F)

	raw := append([]byte{}, header...)

	// 扩展长度
	switch payloadLen {
	case 126:
		ext := make([]byte, 2)
		if _, err := io.ReadFull(r, ext); err != nil {
			return nil, err
		}
		payloadLen = int64(binary.BigEndian.Uint16(ext))
		raw = append(raw, ext...)
	case 127:
		ext := make([]byte, 8)
		if _, err := io.ReadFull(r, ext); err != nil {
			return nil, err
		}
		payloadLen = int64(binary.BigEndian.Uint64(ext))
		raw = append(raw, ext...)
	}

	// 掩码键
	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(r, maskKey[:]); err != nil {
			return nil, err
		}
		raw = append(raw, maskKey[:]...)
	}

	// 限制读取大小，防止内存溢出
	readLen := payloadLen
	if readLen > wsMaxLogPayload {
		readLen = wsMaxLogPayload
	}
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	raw = append(raw, payload...)

	// 解掩码（用于日志显示）
	decoded := make([]byte, len(payload))
	copy(decoded, payload)
	if masked {
		for i := range decoded {
			decoded[i] ^= maskKey[i%4]
		}
	}

	return &wsFrame{
		Fin:     fin,
		Opcode:  opcode,
		Masked:  masked,
		Payload: decoded[:readLen],
		Raw:     raw,
	}, nil
}

// payloadStr 将帧 payload 转为可读字符串，自动尝试解析二进制协议
func payloadStr(f *wsFrame) string {
	switch f.Opcode {
	case wsOpcodeText:
		s := string(f.Payload)
		if !utf8.ValidString(s) {
			return fmt.Sprintf("[invalid utf8, %d bytes]", len(f.Payload))
		}
		return prettyJSON(s)
	case wsOpcodeBinary:
		return decodeBinaryFrame(f.Payload)
	case wsOpcodeClose:
		if len(f.Payload) >= 2 {
			code := binary.BigEndian.Uint16(f.Payload[:2])
			reason := ""
			if len(f.Payload) > 2 {
				reason = string(f.Payload[2:])
			}
			return fmt.Sprintf("[CLOSE code=%d reason=%q]", code, reason)
		}
		return "[CLOSE]"
	case wsOpcodePing:
		return "[PING]"
	case wsOpcodePong:
		return "[PONG]"
	default:
		return fmt.Sprintf("[opcode=%s %d bytes]", opcodeStr(f.Opcode), len(f.Payload))
	}
}

// decodeBinaryFrame 尝试解析二进制帧
// 支持协议格式：[4字节标志][4字节JSON长度(小端)][JSON]
func decodeBinaryFrame(data []byte) string {
	if len(data) < 8 {
		return fmt.Sprintf("[binary %d bytes] %X", len(data), data)
	}

	// 尝试 [4字节标志 + 4字节小端长度 + JSON] 格式
	jsonLen := int(binary.LittleEndian.Uint32(data[4:8]))
	if jsonLen > 0 && 8+jsonLen <= len(data) {
		jsonBytes := data[8 : 8+jsonLen]
		if looksLikeJSON(jsonBytes) {
			header := data[:4]
			parsed := prettyJSON(string(jsonBytes))
			chessMoves := extractChessMoves(string(jsonBytes))
			result := fmt.Sprintf("[二进制协议] header=%X len=%d\n%s", header, jsonLen, parsed)
			if chessMoves != "" {
				result = "🎯 行棋数据!\n" + chessMoves + "\n\n原始:\n" + result
			}
			return result
		}
	}

	// 尝试 [4字节大端长度 + JSON] 格式
	if len(data) >= 4 {
		jsonLen2 := int(binary.BigEndian.Uint32(data[0:4]))
		if jsonLen2 > 0 && 4+jsonLen2 <= len(data) {
			jsonBytes := data[4 : 4+jsonLen2]
			if looksLikeJSON(jsonBytes) {
				parsed := prettyJSON(string(jsonBytes))
				chessMoves := extractChessMoves(string(jsonBytes))
				result := fmt.Sprintf("[二进制协议] len=%d\n%s", jsonLen2, parsed)
				if chessMoves != "" {
					result = "🎯 行棋数据!\n" + chessMoves + "\n\n原始:\n" + result
				}
				return result
			}
		}
	}

	// 尝试整体是 JSON（有时二进制帧也直接包含 JSON）
	if looksLikeJSON(data) {
		parsed := prettyJSON(string(data))
		chessMoves := extractChessMoves(string(data))
		if chessMoves != "" {
			return "🎯 行棋数据!\n" + chessMoves + "\n\n原始:\n" + parsed
		}
		return parsed
	}

	// 无法解析，显示十六进制
	if len(data) <= 256 {
		return fmt.Sprintf("[binary %d bytes]\n%s", len(data), hexDump(data))
	}
	return fmt.Sprintf("[binary %d bytes]\n%s\n...", len(data), hexDump(data[:128]))
}

// looksLikeJSON 简单判断是否像 JSON
func looksLikeJSON(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	first := b[0]
	return (first == '{' || first == '[') && utf8.Valid(b)
}

// prettyJSON 格式化 JSON 字符串
func prettyJSON(s string) string {
	var buf strings.Builder
	indent := 0
	inString := false
	esc := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			buf.WriteByte(c)
			esc = false
			continue
		}
		if c == '\\' && inString {
			buf.WriteByte(c)
			esc = true
			continue
		}
		if c == '"' {
			inString = !inString
			buf.WriteByte(c)
			continue
		}
		if inString {
			buf.WriteByte(c)
			continue
		}
		switch c {
		case '{':
			buf.WriteByte(c)
			buf.WriteByte('\n')
			indent++
			buf.WriteString(strings.Repeat("  ", indent))
		case '}':
			buf.WriteByte('\n')
			indent--
			if indent < 0 {
				indent = 0
			}
			buf.WriteString(strings.Repeat("  ", indent))
			buf.WriteByte(c)
		case '[':
			buf.WriteByte(c)
			buf.WriteByte('\n')
			indent++
			buf.WriteString(strings.Repeat("  ", indent))
		case ']':
			buf.WriteByte('\n')
			indent--
			if indent < 0 {
				indent = 0
			}
			buf.WriteString(strings.Repeat("  ", indent))
			buf.WriteByte(c)
		case ',':
			buf.WriteByte(c)
			buf.WriteByte('\n')
			buf.WriteString(strings.Repeat("  ", indent))
		case ':':
			buf.WriteByte(c)
			buf.WriteByte(' ')
		default:
			buf.WriteByte(c)
		}
	}
	return buf.String()
}

// hexDump 生成 hexdump 格式
func hexDump(data []byte) string {
	var sb strings.Builder
	for i := 0; i < len(data); i += 16 {
		end := i + 16
		if end > len(data) {
			end = len(data)
		}
		fmt.Fprintf(&sb, "%04X  ", i)
		for j := i; j < end; j++ {
			fmt.Fprintf(&sb, "%02X ", data[j])
		}
		for j := end; j < i+16; j++ {
			sb.WriteString("   ")
		}
		sb.WriteString(" |")
		for j := i; j < end; j++ {
			c := data[j]
			if c >= 32 && c < 127 {
				sb.WriteByte(c)
			} else {
				sb.WriteByte('.')
			}
		}
		sb.WriteString("|\n")
	}
	return sb.String()
}

// extractChessMoves 从 JSON 中提取行棋信息，返回人类可读描述
func extractChessMoves(jsonStr string) string {
	lower := strings.ToLower(jsonStr)

	// 常见象棋行棋字段关键词
	chessMoveKeywords := []string{
		"move", "chess_move", "chessdata", "棋步", "movechess",
		"movepiece", "chessmove", "op_chess", "action_move",
		"src_pos", "dst_pos", "from_pos", "to_pos",
		"srcpos", "dstpos", "frompos", "topos",
		"step", "棋子", "走棋",
	}

	for _, kw := range chessMoveKeywords {
		if strings.Contains(lower, kw) {
			// 找到行棋相关字段，返回格式化后的 JSON 片段
			return fmt.Sprintf("[包含行棋字段: %q]\n%s", kw, prettyJSON(jsonStr))
		}
	}
	return ""
}

// wsRelayWithLog 单向转发 WebSocket 帧并记录日志
// dst 为目标写入端（C→S 方向传 *wsConn 以与托管注入共享写锁；S→C 方向传普通连接）
// conn 用于关联对局 ID（matchID）并支持托管注入，可为 nil
// qqSess 天天象棋腾讯版协议会话（仅 *.qqchess.qq.com 连接非 nil）
func (p *Proxy) wsRelayWithLog(src io.Reader, dst io.Writer, conn *wsConn, wsURL, host, direction string, qqSess *qqproto.Session, done chan struct{}) {
	defer func() { done <- struct{}{} }()
	firstLogged := false // 首帧只打一次平台判定日志
	binFrames := 0       // 二进制数据帧计数（心跳日志用，便于排查"抓不到帧"）
	for {
		frame, err := readWSFrame(src)
		if err != nil {
			if !strings.Contains(err.Error(), "EOF") &&
				!strings.Contains(err.Error(), "use of closed") &&
				!strings.Contains(err.Error(), "connection reset") {
				p.logger.LogHTTPError("[WS] %s read frame error: %v", direction, err)
			}
			return
		}

		// 只记录数据帧（TEXT/BINARY），控制帧（PING/PONG/CLOSE）不记录
		if frame.Opcode == wsOpcodeText || frame.Opcode == wsOpcodeBinary {
			// 首帧平台判定：判不出来就保持未知，不做任何假设（猜错会把错误帧注入真实对局）
			if !firstLogged {
				firstLogged = true
				kind := platform.KindUnknown
				headerStr := "-"
				if frame.Opcode == wsOpcodeBinary {
					if env, derr := platform.DecodeEnvelope(frame.Payload); derr == nil {
						headerStr = fmt.Sprintf("%08X", env.Header)
					}
					if direction == "C→S" {
						kind = platform.DetectKindFromClientFrame(frame.Payload)
					}
				}
				log.Printf("[platform] 首帧 %s host=%s opcode=%s header=%s 客户端判定=%s 字节=%d",
					direction, host, opcodeStr(frame.Opcode), headerStr, kind, len(frame.Payload))
				// 判定结果落到连接上，托管注入前会读它挡一道（未判定不给注入）
				if direction == "C→S" && conn != nil && kind != platform.KindUnknown {
					conn.SetKind(kind)
					log.Printf("[platform] 已锁定该连接平台=%s（托管注入将按此格式造帧）", kind)
				}
			}
			if frame.Opcode == wsOpcodeBinary {
				binFrames++
				// 天天象棋抓帧实验：未知协议也把原始 payload 落盘（hex），
				// 供离线逆向帧头/字段；正常 JJ 流量不写这个文件。
				if platform.FamilyOf(host) == platform.FamilyQQChess {
					payload := frame.Payload
					truncated := false
					if len(payload) > 8192 {
						payload = payload[:8192]
						truncated = true
					}
					p.logger.DumpRaw("tt_frames", []byte(fmt.Sprintf("%s %s len=%d trunc=%v hex=%X\n",
						time.Now().Format("2006-01-02 15:04:05.000"), direction, len(frame.Payload), truncated, payload)))
				}
				if qqSess != nil {
					upd, qerr := qqSess.HandleFrame(frame.Payload, direction == "C→S")
					if qerr != nil {
						// 心跳等未加密帧不涉及密钥；只有已就绪但仍解不开时才值得报错
						if qqSess.Ready() && qerr != qqproto.ErrNoKey {
							log.Printf("[qq] %s 帧解析失败: %v", direction, qerr)
						} else if qerr == qqproto.ErrNoKey && direction == "S→C" && qqSess.TakeNoKeyWarning() {
							log.Printf("[qq] 收到加密对局帧但尚未取得登录密钥：请在小程序内重新登录并重进对局")
						}
					} else {
						p.onQQUpdate(upd)
					}
				}
				if binFrames%200 == 0 {
					log.Printf("[ws-hb] %s host=%s 已转发二进制帧=%d", direction, host, binFrames)
				}
			}
			body := payloadStr(frame)
			entry := &logger.Entry{
				Time:     time.Now(),
				Method:   "WS " + direction,
				URL:      wsURL,
				Host:     host,
				Protocol: "WSS",
				RespBody: body,
			}
			if direction == "C→S" {
				entry.ReqBody = body
				entry.RespBody = ""
			}
			p.logger.Add(entry)
			// 尝试解析行棋并打印终端
			ev := parseChessMove(body, direction, p.logger, p.advisor)
			// 对局生命周期事件识别
			if direction == "S→C" {
				detectGameEvents(body, p.advisor, p.autoplay)
			} else {
				detectClientEvents(body, p.advisor, p.autoplay)
			}
			// 关联对局 ID（两个方向都做，确保注入器能定位到连接）
			if conn != nil {
				if mid := extractMatchID(body); mid != 0 {
					conn.Touch(mid)
				}
			}
			// 托管模式：屏蔽客户端手动走棋请求，避免与自动走棋冲突
			if direction == "C→S" && ev.matched && ev.isReq && p.autoplay != nil && p.autoplay.ShouldBlockManual() {
				log.Printf("[托管] 拦截手动走棋请求（matchid=%d，托管模式自动走棋接管）", ev.matchID)
				continue
			}
		}

		// 透传原始帧（保持掩码不变）
		if _, err := dst.Write(frame.Raw); err != nil {
			if !strings.Contains(err.Error(), "use of closed") {
				p.logger.LogHTTPError("[WS] %s write frame error: %v", direction, err)
			}
			return
		}

		// 收到 CLOSE 帧，优雅退出
		if frame.Opcode == wsOpcodeClose {
			return
		}
	}
}
