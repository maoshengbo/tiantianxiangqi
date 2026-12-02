// 天天象棋（微信小游戏）平台细节。
//
// 已抓样确认（2026-11-28，matchid 379671098 整局 46 手）：
//   - 对局长连接：wss://wxminigame.srv.jjmatch.cn:443
//   - 服务端下行帧：[4 字节 header][4 字节 JSON 长度（小端）][JSON]
//   - 客户端上行走棋帧头固定 0x01480100（buildMoveFrame 已在生产使用）
//   - 走棋 payload：{"param":0,"chess_req_msg":{"matchid":...,"chessmove_req_msg":{...}}}
//     无签名、无时间戳校验
//   - 服务端 ack 带 nextseat，是"该谁走"的唯一权威来源
package platform

import (
	"encoding/binary"
	"fmt"
)

// TTClientHeader 微信小程序 C→S 二进制帧头（抓包验证）
const TTClientHeader uint32 = 0x01480100

// BuildBinaryPayload 按 [4 字节 header][4 字节 JSON 长度（小端）][JSON] 打包
// （返回的是 payload，不含 WebSocket 掩码）
func BuildBinaryPayload(header uint32, jsonBytes []byte) []byte {
	out := make([]byte, 8+len(jsonBytes))
	binary.LittleEndian.PutUint32(out[0:4], header)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(jsonBytes)))
	copy(out[8:], jsonBytes)
	return out
}

// BuildTTMovePayload 构造天天象棋走棋 JSON 报文
func BuildTTMovePayload(m MatchPayloadArgs) []byte {
	return []byte(fmt.Sprintf(
		`{"param":0,"chess_req_msg":{"matchid":%d,"chessmove_req_msg":{"beginposx":%d,"beginposy":%d,"endposx":%d,"endposy":%d,"islocal":0,"seat":%d,"roundtime":%d}}}`,
		m.MatchID, m.X1, m.Y1, m.X2, m.Y2, m.Seat, m.RoundTime))
}

// MatchPayloadArgs 构造走棋报文所需的字段（与 proxy 侧参数一一对应）
type MatchPayloadArgs struct {
	MatchID   int64
	Seat      int
	X1, Y1    int
	X2, Y2    int
	RoundTime int
}

// BuildClientMovePayload 实现 Adapter 接口
func (TTAdapter) BuildClientMovePayload(m Move) ([]byte, error) {
	if m.MatchID == 0 {
		return nil, fmt.Errorf("platform: matchid 为 0，拒绝构造走棋帧")
	}
	if m.Seat != 0 && m.Seat != 1 {
		return nil, fmt.Errorf("platform: seat 非法 %d", m.Seat)
	}
	jsonBytes := BuildTTMovePayload(MatchPayloadArgs{
		MatchID: m.MatchID, Seat: m.Seat,
		X1: m.BeginX, Y1: m.BeginY, X2: m.EndX, Y2: m.EndY,
		RoundTime: m.RoundTime,
	})
	return BuildBinaryPayload(TTClientHeader, jsonBytes), nil
}

// DetectKindFromClientFrame 按客户端首帧 header 判定平台。
// 判不出来就返回 KindUnknown —— 宁可不动，也不猜。
func DetectKindFromClientFrame(payload []byte) Kind {
	if len(payload) < 8 {
		return KindUnknown
	}
	if binary.LittleEndian.Uint32(payload[0:4]) == TTClientHeader {
		return KindTT
	}
	return KindUnknown
}
