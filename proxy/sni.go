// IP 直连型 CONNECT 的 SNI 嗅探工具。
//
// 背景（2026-11-29 实测）：微信小游戏的对局 socket 用 **IP 直连**发起，
// CONNECT 的目标是 183.192.196.182:443 这种字面量 IP，没有域名，
// 所以按域名匹配的 shouldMITM 永远命不中，只能被当普通隧道透传，
// 结果就是"隧道建立了、但一个对局帧都没有"。
//
// 但 TLS 的 ClientHello 是明文，里面带着 SNI（wxminigame.srv.jjmatch.cn）。
// 所以在 IP 型 CONNECT 上先读出 ClientHello、解出 SNI，再决定 MITM 还是透传。
// 该逻辑只在"目标是字面 IP"时生效，普通域名 CONNECT 的行为完全未变。
package proxy

import (
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// readTLSClientHello 读取客户端发出的第一段 TLS 记录（ClientHello），返回原始字节。
// 必须在回过 200 应答之后调用；读到的字节要原样回放给后续握手。
func readTLSClientHello(conn interface {
	Read([]byte) (int, error)
	SetReadDeadline(time.Time) error
}) ([]byte, error) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer conn.SetReadDeadline(time.Time{})

	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 1024)
	for {
		if len(buf) >= 5 {
			recLen := int(binary.BigEndian.Uint16(buf[3:5]))
			if len(buf) >= 5+recLen {
				return buf[:5+recLen], nil
			}
		}
		n, err := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			return buf, err
		}
		if len(buf) > 16*1024 {
			return buf, fmt.Errorf("ClientHello 超过 16KB")
		}
	}
}

// parseSNIFromClientHello 从 ClientHello 原始字节里解析 SNI（TLS 扩展 0x0000）
func parseSNIFromClientHello(data []byte) string {
	if len(data) < 5 || data[0] != 0x16 {
		return ""
	}
	recLen := int(binary.BigEndian.Uint16(data[3:5]))
	if len(data) < 5+recLen {
		return ""
	}
	hs := data[5 : 5+recLen]
	if len(hs) < 4 || hs[0] != 0x01 { // ClientHello
		return ""
	}
	i := 4 + 2 + 32 // 握手头 + version + random
	if len(hs) <= i {
		return ""
	}
	sidLen := int(hs[i])
	i += 1 + sidLen
	if len(hs) <= i+2 {
		return ""
	}
	csLen := int(binary.BigEndian.Uint16(hs[i : i+2]))
	i += 2 + csLen
	if len(hs) <= i+1 {
		return ""
	}
	cmLen := int(hs[i])
	i += 1 + cmLen
	if len(hs) <= i+2 {
		return ""
	}
	extLen := int(binary.BigEndian.Uint16(hs[i : i+2]))
	i += 2
	end := i + extLen
	if end > len(hs) {
		end = len(hs)
	}
	for i+4 <= end {
		extType := binary.BigEndian.Uint16(hs[i : i+2])
		extSize := int(binary.BigEndian.Uint16(hs[i+2 : i+4]))
		i += 4
		if i+extSize > end {
			break
		}
		if extType == 0x0000 { // server_name
			sn := hs[i : i+extSize]
			if len(sn) < 5 {
				return ""
			}
			nameLen := int(binary.BigEndian.Uint16(sn[3:5]))
			if 5+nameLen > len(sn) {
				return ""
			}
			return strings.ToLower(string(sn[5 : 5+nameLen]))
		}
		i += extSize
	}
	return ""
}
