// JJ象棋（桌面 / 手机客户端）平台占位实现。
//
// 现状（2026-11-28）：只有"天天象棋（微信小游戏）"的真实样本。
// JJ 客户端和微信小程序连的是同一个后台（*.srv.jjmatch.cn / *.srv.jj.cn），
// 所以 chess_ack_msg 的字段（seat/nextseat/beginposx...）可以直接复用；
// 但下面三处目前是未知量，不允许凭猜实现，否则会把错误帧注入真实对局：
//
//  1. 客户端上行二进制帧头：小程序是 0x01480100，JJ 客户端很可能不同；
//  2. 走棋 payload 的字段集合：小程序带 islocal/roundtime/param，客户端可能多/少字段，
//     甚至多一个签名或 token 字段；
//  3. 传输路径：JJ 客户端是否走系统代理（它不像微信那样统一走 WinINet 设置），
//     很可能需要进程级抓包（如给客户端单独设代理或用 WinDivert）。
//
// 要补齐这三项，抓一份真实样本即可（一局，走 2~3 步就够）：
//   - 用现成的 proxy 白名单跑一次（*.srv.jjmatch.cn / *.srv.jj.cn 已经覆盖）；
//   - 看 logs/ws_*.jsonl 里 C→S 的第一帧 hexdump，读 header 与 payload 字段；
//   - 把样本放进 platform/testdata/jj_*.jsonl，再实现 BuildClientMovePayload。
//
// 在补齐之前，JJ 平台在 UI 上应当显示"看棋/提示可用，托管不可用"，
// 而不是让用户以为能自动走。
package platform

import "fmt"

// BuildClientMovePayload JJ 客户端上行帧（未实现）
func (JJAdapter) BuildClientMovePayload(m Move) ([]byte, error) {
	return nil, fmt.Errorf("%w: 需要 jjmatch 客户端首帧样本（header + payload 字段）", ErrNeedSample)
}
