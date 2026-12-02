package qqproto

import (
	"errors"
	"strconv"
)

// 天天象棋自定义 TEA：16 轮、8 字节块、16 字节密钥、dbl 0x9E3779B9。
// 加解密外层是“前后反馈”链：C_i = E(P_i ^ C_{i-1}) ^ L_{i-1}，
// 其中 L_i = P_i ^ C_{i-1}（即工作块）。明文头部 1 字节低 3 位存 pad 长度，
// 尾部固定 7 字节 0 校验，另夹 2 字节盐。
const (
	teaRounds = 16
	teaDelta  = uint32(0x9E3779B9)
	teaMW     = 2
	teaPW     = 7
)

var (
	// ErrBadCipher 密文长度/对齐非法，或链校验失败
	ErrBadCipher = errors.New("qqproto: 密文格式非法")
	// ErrNoKey 尚未拿到登录密钥就遇到加密帧
	ErrNoKey = errors.New("qqproto: 尚未取得登录密钥")
)

func getU32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

func putU32(b []byte, v uint32) {
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
}

func keyWords(key []byte) [4]uint32 {
	var k [4]uint32
	for i := 0; i < 4 && (i+1)*4 <= len(key); i++ {
		k[i] = getU32(key[i*4:])
	}
	return k
}

func teaEncryptBlock(src []byte, k [4]uint32) []byte {
	v0, v1 := getU32(src[0:]), getU32(src[4:])
	var sum uint32
	for i := 0; i < teaRounds; i++ {
		sum += teaDelta
		v0 += ((v1 << 4) + k[0]) ^ (v1 + sum) ^ ((v1 >> 5) + k[1])
		v1 += ((v0 << 4) + k[2]) ^ (v0 + sum) ^ ((v0 >> 5) + k[3])
	}
	out := make([]byte, 8)
	putU32(out, v0)
	putU32(out[4:], v1)
	return out
}

func teaDecryptBlock(src []byte, k [4]uint32) []byte {
	v0, v1 := getU32(src[0:]), getU32(src[4:])
	sum := teaDelta
	sum <<= 4 // 16 轮累加后的初值（uint32 内回绕）
	for i := 0; i < teaRounds; i++ {
		v1 -= ((v0 << 4) + k[2]) ^ (v0 + sum) ^ ((v0 >> 5) + k[3])
		v0 -= ((v1 << 4) + k[0]) ^ (v1 + sum) ^ ((v1 >> 5) + k[1])
		sum -= teaDelta
	}
	out := make([]byte, 8)
	putU32(out, v0)
	putU32(out[4:], v1)
	return out
}

// ZSaDecrypt 解密 vecMsgBody（对齐到 JS 的 ZSa）。
// outLen 是调用方缓冲上限（JS 传 16 表示只取前 16 字节密钥材料）。
func ZSaDecrypt(cipher, key []byte, outLen int) ([]byte, error) {
	if len(cipher) < 16 || len(cipher)%8 != 0 || len(key) < 16 {
		return nil, ErrBadCipher
	}
	k := keyWords(key)
	blocks := len(cipher) / 8
	cur := teaDecryptBlock(cipher[0:8], k)

	pad := int(cur[0] & 7)
	plen := len(cipher) - 1 - pad - teaMW - teaPW
	if plen < 0 || plen > outLen {
		return nil, ErrBadCipher
	}

	i := 0 // 当前工作块对应的密文块序号
	r := 1 + pad
	out := make([]byte, 0, plen)

	advance := func() error {
		i++
		if i >= blocks {
			return ErrBadCipher
		}
		next := cipher[i*8:]
		for x := 0; x < 8; x++ {
			cur[x] ^= next[x]
		}
		cur = teaDecryptBlock(cur, k)
		r = 0
		return nil
	}
	// 取当前块第 pos 字节对应的明文字节
	plainByte := func(pos int) byte {
		if i == 0 {
			return cur[pos]
		}
		return cur[pos] ^ cipher[(i-1)*8+pos]
	}

	for skipped := 0; skipped < teaMW; {
		if r < 8 {
			r++
			skipped++
		} else if err := advance(); err != nil {
			return nil, err
		}
	}
	for n := 0; n < plen; n++ {
		if r == 8 {
			if err := advance(); err != nil {
				return nil, err
			}
		}
		out = append(out, plainByte(r))
		r++
	}
	for n := 0; n < teaPW; n++ {
		if r == 8 {
			if err := advance(); err != nil {
				return nil, err
			}
		}
		if plainByte(r) != 0 {
			return nil, ErrBadCipher
		}
		r++
	}
	return out, nil
}

// RHbEncrypt 加密 vecMsgBody（对齐到 JS 的 RHb）。
// 头部/盐字节用固定值填充：接收端只依赖 pad 长度与尾部 7 个 0，不校验随机性。
func RHbEncrypt(plain, key []byte) []byte {
	if len(key) < 16 {
		return nil
	}
	k := keyWords(key)
	pad := (len(plain) + 1 + teaMW + teaPW) % 8
	if pad != 0 {
		pad = 8 - pad
	}
	block := make([]byte, 8)
	block[0] = 0x10 | byte(pad&7)
	n := 1
	for i := 0; i < pad && n < 8; i++ {
		block[n] = 0x20
		n++
	}

	var prevC, prevL []byte
	var out []byte
	flush := func(b []byte) {
		if prevC != nil {
			for x := 0; x < 8; x++ {
				b[x] ^= prevC[x]
			}
		}
		c := teaEncryptBlock(b, k)
		if prevL != nil {
			for x := 0; x < 8; x++ {
				c[x] ^= prevL[x]
			}
		}
		prevC = append([]byte(nil), c...)
		prevL = append([]byte(nil), b...)
		out = append(out, c...)
	}
	feed := func(v byte) {
		if n == 8 {
			flush(block)
			block = make([]byte, 8)
			n = 0
		}
		block[n] = v
		n++
		if n == 8 {
			flush(block)
			block = make([]byte, 8)
			n = 0
		}
	}
	if n == 8 {
		flush(block)
		block = make([]byte, 8)
		n = 0
	}
	for i := 0; i < teaMW; i++ {
		feed(0x30)
	}
	for _, v := range plain {
		feed(v)
	}
	for i := 0; i < teaPW; i++ {
		feed(0)
	}
	return out
}

// DeriveKey 由登录响应的 sSecKey 与 uUin 推导报文加密密钥。
//
// 客户端逻辑（G7d）：
//
//	key16 = 十进制 uin 的字符码，右补 0 到 16 字节
//	ica   = ZSa(sSecKey 字节, key16, 16)
//
// sSecKey 实测 30 字节（不是 8 的倍数），按 0 补齐到 32 再解；
// 解密结果即 16 字节 TEA 密钥。
func DeriveKey(secKey []byte, uin int64) ([]byte, error) {
	if len(secKey) == 0 {
		return nil, ErrBadCipher
	}
	key16 := make([]byte, 16)
	s := strconv.FormatInt(uin, 10)
	for i := 0; i < len(s) && i < 16; i++ {
		key16[i] = s[i]
	}
	sec := secKey
	if len(sec)%8 != 0 || len(sec) < 16 {
		n := (len(sec) + 7) / 8 * 8
		if n < 16 {
			n = 16
		}
		sec = append(append([]byte(nil), sec...), make([]byte, n-len(sec))...)
	}
	return ZSaDecrypt(sec, key16, 16)
}
