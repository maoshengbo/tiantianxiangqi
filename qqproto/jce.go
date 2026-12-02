// Package qqproto 解码/编码天天象棋腾讯版（微信小程序 wx9e44d62c7ab75740）
// 的私有二进制协议。
//
// 实测口径（2026-11-30 抓帧，一整局在线对战 44 手）：
//   - WebSocket 帧载荷：[2 字节大端总长][JCE 编码的 TPackage]
//   - TPackage 的 vecMsgBody 加密由 iFlag bit0 指示；
//     密钥来自登录响应 85001 的 sSecKey + uUin（见 DeriveKey）
//   - 对局推送 86005 的 vecMsgBody：首字节为命令字，其后是
//     [cmd i8][hka i8][int16 BE][payload 长度 i32 LE][payload]
//   - 命令字 63=开局（32 个棋子坐标 + 11x12 棋盘格）
//     49=走棋（含走棋方席位、起止坐标、棋子序号）
package qqproto

import (
	"encoding/binary"
	"errors"
)

// JCE 类型（与 JS reader 的 e.ff 常量一致）
const (
	jceByte       = 0
	jceShort      = 1
	jceInt        = 2
	jceLong       = 3
	jceFloat      = 4
	jceDouble     = 5
	jceString1    = 6
	jceString4    = 7
	jceMap        = 8
	jceList       = 9
	jceStruct     = 10
	jceStructEnd  = 11
	jceZero       = 12
	jceSimpleList = 13
)

var errJCE = errors.New("qqproto: JCE 数据非法")

// jceReader 是 JCE 读取器：每个字段以 [tag<<4|type] 开头，tag>=15 时后跟一字节真实 tag。
type jceReader struct {
	b   []byte
	p   int
	err error
}

func (r *jceReader) fail() {
	if r.err == nil {
		r.err = errJCE
	}
}

func (r *jceReader) take(n int) []byte {
	if r.err != nil {
		return nil
	}
	if n < 0 || r.p+n > len(r.b) {
		r.fail()
		return nil
	}
	s := r.b[r.p : r.p+n]
	r.p += n
	return s
}

func (r *jceReader) byteVal() int {
	s := r.take(1)
	if s == nil {
		return 0
	}
	return int(s[0])
}

// header 读取字段头，返回 tag 与类型
func (r *jceReader) header() (int, int) {
	h := r.byteVal()
	if r.err != nil {
		return 0, 0
	}
	tag, typ := h>>4, h&0x0F
	if tag >= 15 {
		tag = r.byteVal()
	}
	return tag, typ
}

// length 读取“以 tag0 字段编码的长度/数量”
func (r *jceReader) length() int {
	_, typ := r.header()
	v := r.intVal(typ)
	return int(v)
}

func (r *jceReader) intVal(typ int) int64 {
	switch typ {
	case jceZero:
		return 0
	case jceByte:
		s := r.take(1)
		if s == nil {
			return 0
		}
		return int64(int8(s[0]))
	case jceShort:
		s := r.take(2)
		if s == nil {
			return 0
		}
		return int64(int16(binary.BigEndian.Uint16(s)))
	case jceInt:
		s := r.take(4)
		if s == nil {
			return 0
		}
		return int64(int32(binary.BigEndian.Uint32(s)))
	case jceLong:
		s := r.take(8)
		if s == nil {
			return 0
		}
		return int64(binary.BigEndian.Uint64(s))
	default:
		r.fail()
		return 0
	}
}

// bytesVal 读取字符串 / 字节数组（string1 / string4 / simple_list）
func (r *jceReader) bytesVal(typ int) []byte {
	switch typ {
	case jceString1:
		n := r.byteVal()
		return append([]byte(nil), r.take(n)...)
	case jceString4:
		n := int(r.intVal(jceInt))
		return append([]byte(nil), r.take(n)...)
	case jceSimpleList:
		// 元素类型头 + 长度字段 + 原始字节
		r.header()
		n := r.length()
		return append([]byte(nil), r.take(n)...)
	default:
		r.fail()
		return nil
	}
}

// skip 跳过一个字段值
func (r *jceReader) skip(typ int) {
	switch typ {
	case jceZero:
	case jceByte:
		r.take(1)
	case jceShort:
		r.take(2)
	case jceInt, jceFloat:
		r.take(4)
	case jceLong, jceDouble:
		r.take(8)
	case jceString1:
		r.take(r.byteVal())
	case jceString4:
		r.take(int(r.intVal(jceInt)))
	case jceStruct:
		r.skipStruct()
	case jceList:
		n := r.length()
		for i := 0; i < n && r.err == nil; i++ {
			_, t := r.header()
			r.skip(t)
		}
	case jceMap:
		n := r.length()
		for i := 0; i < n && r.err == nil; i++ {
			_, kt := r.header()
			r.skip(kt)
			_, vt := r.header()
			r.skip(vt)
		}
	case jceSimpleList:
		r.header()
		r.take(r.length())
	default:
		r.fail()
	}
}

func (r *jceReader) skipStruct() {
	for r.err == nil && r.p < len(r.b) {
		_, typ := r.header()
		if r.err != nil || typ == jceStructEnd {
			return
		}
		r.skip(typ)
	}
}

// fields 遍历一个结构体的全部字段；fn 必须自行消费字段值。
func (r *jceReader) fields(fn func(tag, typ int) error) error {
	for r.err == nil && r.p < len(r.b) {
		tag, typ := r.header()
		if r.err != nil {
			break
		}
		if typ == jceStructEnd {
			return nil
		}
		if err := fn(tag, typ); err != nil {
			return err
		}
	}
	return r.err
}

// ---- 写入器（构造上行报文用，字段顺序与客户端一致） ----

type jceWriter struct{ b []byte }

func (w *jceWriter) header(tag, typ int) {
	if tag < 15 {
		w.b = append(w.b, byte(tag<<4|typ))
		return
	}
	w.b = append(w.b, byte(0xF0|typ), byte(tag))
}

func (w *jceWriter) intRaw(typ int, v int64) {
	switch typ {
	case jceByte:
		w.b = append(w.b, byte(v))
	case jceShort:
		var s [2]byte
		binary.BigEndian.PutUint16(s[:], uint16(v))
		w.b = append(w.b, s[:]...)
	case jceInt:
		var s [4]byte
		binary.BigEndian.PutUint32(s[:], uint32(v))
		w.b = append(w.b, s[:]...)
	case jceLong:
		var s [8]byte
		binary.BigEndian.PutUint64(s[:], uint64(v))
		w.b = append(w.b, s[:]...)
	}
}

// intField 按最小类型写入整数字段（0 只用类型 12，不占值字节）
func (w *jceWriter) intField(tag int, v int64) {
	switch {
	case v == 0:
		w.header(tag, jceZero)
	case v >= -128 && v <= 127:
		w.header(tag, jceByte)
		w.intRaw(jceByte, v)
	case v >= -32768 && v <= 32767:
		w.header(tag, jceShort)
		w.intRaw(jceShort, v)
	default:
		w.header(tag, jceInt)
		w.intRaw(jceInt, v)
	}
}

// lenField 写入 tag0 的长度（列表/字节数组长度）
func (w *jceWriter) lenField(n int) {
	w.intField(0, int64(n))
}

func (w *jceWriter) bytesField(tag int, b []byte) {
	if len(b) == 0 {
		// 空数组仍写成 simple_list，保持与客户端一致（vecMsgBody 等）
		w.header(tag, jceSimpleList)
		w.header(0, jceByte)
		w.lenField(0)
		return
	}
	w.header(tag, jceSimpleList)
	w.header(0, jceByte)
	w.lenField(len(b))
	w.b = append(w.b, b...)
}

func (w *jceWriter) strField(tag int, s []byte) {
	if len(s) > 255 {
		w.header(tag, jceString4)
		w.intRaw(jceInt, int64(len(s)))
	} else {
		w.header(tag, jceString1)
		w.b = append(w.b, byte(len(s)))
	}
	w.b = append(w.b, s...)
}

// structField 写入嵌套结构（自动补 11 结束符）
func (w *jceWriter) structField(tag int, fn func(*jceWriter)) {
	w.header(tag, jceStruct)
	fn(w)
	w.header(0, jceStructEnd)
}
