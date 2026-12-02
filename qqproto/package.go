package qqproto

import (
	"encoding/binary"
	"errors"
)

// 消息号（实测）
const (
	MsgLogin     = 85001 // 登录响应，携带 sSecKey
	MsgPlayReq   = 86004 // TRequestPlay：走棋请求
	MsgRoomEvent = 86005 // 房间/对局事件推送
)

// 事件命令字（86005.vecMsgBody 首字节）
const (
	CmdGameBegin  = 63 // 开局：棋子坐标 + 棋盘格
	CmdMoveResult = 49 // 走棋：席位 + 起止坐标 + 棋子序号
)

// ErrShortPackage 帧太短，不是 [2 字节长度][JCE]
var ErrShortPackage = errors.New("qqproto: 帧长度不足")

// Package 天天象棋 TPackage（字段编号与协议一致，未出现的字段保持 0）
type Package struct {
	IClientVer     int64
	IOpenPlatType  int64
	IOSType        int64
	UUin           int64
	SOpenID        []byte
	IZoneID        int64
	IGameID        int64
	ISequence      int64
	IFlag          int64
	IRoomID        int64
	SSig           []byte
	SChannelID     []byte
	SClientVersion []byte
	IClientType    int64
	SEnvironmental []byte
	SOutDeviceChID []byte
	IDeviceShape   int64
	IHotUpdateVer  int64

	MsgType    int64
	MsgID      int64
	MsgResult  int64
	MSTime     int64
	IsNewRsp   int64
	MsgBody    []byte
	HasMsgBody bool
}

// Encrypted 返回 vecMsgBody 是否加密（iFlag bit0）
func (p *Package) Encrypted() bool { return p.IFlag&1 != 0 }

// DecodePackage 解析 WebSocket 帧载荷（含 2 字节大端总长前缀）
func DecodePackage(payload []byte) (*Package, error) {
	if len(payload) < 4 {
		return nil, ErrShortPackage
	}
	total := int(binary.BigEndian.Uint16(payload[:2]))
	if total <= 0 || total > len(payload) {
		total = len(payload)
	}
	r := &jceReader{b: payload[2:total]}
	p := &Package{}
	err := r.fields(func(tag, typ int) error {
		switch tag {
		case 0:
			p.IClientVer = r.intVal(typ)
		case 1:
			p.IOpenPlatType = r.intVal(typ)
		case 2:
			p.IOSType = r.intVal(typ)
		case 3:
			p.UUin = r.intVal(typ)
		case 4:
			p.SOpenID = r.bytesVal(typ)
		case 5:
			p.IZoneID = r.intVal(typ)
		case 6:
			p.IGameID = r.intVal(typ)
		case 7:
			p.ISequence = r.intVal(typ)
		case 8:
			p.IFlag = r.intVal(typ)
		case 9:
			if typ != jceStruct {
				r.skip(typ)
				return nil
			}
			if err := r.fields(func(tag2, typ2 int) error {
				switch tag2 {
				case 0:
					if typ2 != jceStruct {
						r.skip(typ2)
						return nil
					}
					return r.fields(func(tag3, typ3 int) error {
						switch tag3 {
						case 0:
							p.MsgType = r.intVal(typ3)
						case 1:
							p.MsgID = r.intVal(typ3)
						case 2:
							p.MsgResult = r.intVal(typ3)
						case 3:
							p.MSTime = r.intVal(typ3)
						case 4:
							p.IsNewRsp = r.intVal(typ3)
						default:
							r.skip(typ3)
						}
						return nil
					})
				case 1:
					p.MsgBody = r.bytesVal(typ2)
					p.HasMsgBody = true
				default:
					r.skip(typ2)
				}
				return nil
			}); err != nil {
				return err
			}
		case 10:
			p.IRoomID = r.intVal(typ)
		case 11:
			p.SSig = r.bytesVal(typ)
		case 12:
			p.SChannelID = r.bytesVal(typ)
		case 13:
			p.SClientVersion = r.bytesVal(typ)
		case 14:
			p.IClientType = r.intVal(typ)
		case 15:
			p.SEnvironmental = r.bytesVal(typ)
		case 16:
			p.SOutDeviceChID = r.bytesVal(typ)
		case 17:
			p.IDeviceShape = r.intVal(typ)
		case 18:
			p.IHotUpdateVer = r.intVal(typ)
		default:
			r.skip(typ)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// EncodePackage 生成 WebSocket 帧载荷（自动加 2 字节大端长度前缀）
func EncodePackage(p *Package) []byte {
	w := &jceWriter{}
	w.intField(0, p.IClientVer)
	w.intField(1, p.IOpenPlatType)
	w.intField(2, p.IOSType)
	w.intField(3, p.UUin)
	if len(p.SOpenID) > 0 {
		w.bytesField(4, p.SOpenID)
	}
	w.intField(5, p.IZoneID)
	w.intField(6, p.IGameID)
	w.intField(7, p.ISequence)
	w.intField(8, p.IFlag)
	w.structField(9, func(sw *jceWriter) {
		sw.structField(0, func(hw *jceWriter) {
			hw.intField(0, p.MsgType)
			hw.intField(1, p.MsgID)
			hw.intField(2, p.MsgResult)
			hw.intField(3, p.MSTime)
			hw.intField(4, p.IsNewRsp)
		})
		if p.HasMsgBody || len(p.MsgBody) > 0 {
			sw.bytesField(1, p.MsgBody)
		} else {
			sw.bytesField(1, nil)
		}
	})
	w.intField(10, p.IRoomID)
	if len(p.SSig) > 0 {
		w.bytesField(11, p.SSig)
	}
	if len(p.SChannelID) > 0 {
		w.bytesField(12, p.SChannelID)
	}
	if len(p.SClientVersion) > 0 {
		w.bytesField(13, p.SClientVersion)
	}
	w.intField(14, p.IClientType)
	if len(p.SEnvironmental) > 0 {
		w.bytesField(15, p.SEnvironmental)
	}
	if len(p.SOutDeviceChID) > 0 {
		w.bytesField(16, p.SOutDeviceChID)
	}
	w.intField(17, p.IDeviceShape)
	w.intField(18, p.IHotUpdateVer)

	body := w.b
	out := make([]byte, 2+len(body))
	binary.BigEndian.PutUint16(out[:2], uint16(2+len(body)))
	copy(out[2:], body)
	return out
}

// BuildRequestPlay 构造 TRequestPlay(86004) 的明文结构体
// （cmd 17=走棋，vecMsgBody 为 GameEventMoveReqXQ）
func BuildRequestPlay(roomID, tableID, seatID int64, inner []byte) []byte {
	w := &jceWriter{}
	w.intField(0, 17) // cmd
	w.intField(1, roomID)
	w.intField(2, tableID)
	w.intField(3, seatID)
	w.bytesField(4, inner)
	return w.b
}

// BuildMoveCmd 构造 GameEventMoveReqXQ：
// [cmd=17][0][int16 BE 0][payload 长度 i32 LE][8 i16 LE][棋子序号][0xFF][起x][起y][止x][止y]
//
// 坐标是协议坐标（1..9 列、1..10 行），棋子序号 0..31。
func BuildMoveCmd(piece, x1, y1, x2, y2 int) []byte {
	out := make([]byte, 0, 16)
	out = append(out, 17, 0, 0, 0) // cmd, hka, int16 BE
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], 8)
	out = append(out, lenBuf[:]...)
	out = append(out, 8, 0) // 固定 8（short LE）
	out = append(out, byte(piece), 0xFF, byte(x1), byte(y1), byte(x2), byte(y2))
	return out
}
