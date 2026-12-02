package proxy

import (
	"chessmaster/engine"
	"chessmaster/qqproto"
	"log"
)

// qqColorName 按我方/红方席位推断我方颜色，仅用于日志
// colorNameOf 把颜色整数（1=红 0=黑 -1=未知）转成中文。
func colorNameOf(color int) string {
	switch color {
	case 1:
		return "红方"
	case 0:
		return "黑方"
	}
	return "未知"
}

func qqColorName(mySeat, redSeat int) string {
	if mySeat < 0 || redSeat < 0 {
		return "未知"
	}
	if mySeat == redSeat {
		return "红方"
	}
	return "黑方"
}

// onQQUpdate 处理天天象棋腾讯版（qqproto）解析出的事件。
// 只负责把事件翻译成 advisor 调用与日志，不改动帧转发。
// 注意：一律写入独立的 qqAdvisor，与 JJ 象棋使用的 advisor 完全隔离。
//
// 日志约定：每帧都打印足够的排查信息（席位/颜色/原始协议坐标/引擎坐标/FEN），
// 便于事后仅凭一次对局日志定位问题，无需反复重下。
func (p *Proxy) onQQUpdate(u *qqproto.Update) {
	if u == nil {
		return
	}
	adv := p.qqAdvisor // 可为 nil：未注入时仅打日志，不接入推荐
	switch u.Kind {
	case qqproto.EventLogin:
		log.Printf("[qq] 登录密钥已就绪（uin=%d），后续对局帧可解密", u.Uin)

	case qqproto.EventGameBegin:
		log.Println("==================================================")
		log.Printf("[qq] 对局开始 matchid=%d", u.MatchID)
		log.Printf("[qq] 席位: 我方=%d 红方=%d | 开局判色(我方)=%s",
			u.MySeat, u.RedSeat, colorNameOf(u.MyColor))
		log.Printf("[qq] gameKey=%q", u.GameKey)
		log.Printf("[qq] 开局帧判色字段: iRedSide=%d diag=%v", u.RedSide, u.GameBeginDiag)
		log.Printf("[qq] 开局 FEN: %s", u.FEN)
		if adv == nil {
			log.Printf("[qq] 提示：未启用 QQ 推荐器（qqAdvisor=nil），本局不会有推荐")
		} else {
			canFirst := u.MyColor == 1
			log.Printf("[qq] 首手推荐: 我方颜色=%s 可触发=%v（需执红）",
				qqColorName(u.MySeat, u.RedSeat), canFirst)
		}
		log.Println("==================================================")
		if adv == nil {
			return
		}
		adv.OnGameStart(u.MatchID, "天天象棋(腾讯版)")
		// 先锁颜色：开局帧 iRedSide 已给出我方红黑，避免首手前按错误席位翻转。
		if u.MyColor >= 0 {
			adv.SetMyColor(u.MyColor)
		}
		if u.RedSeat >= 0 {
			adv.SetRedSeat(u.RedSeat)
		}
		if u.MySeat >= 0 {
			adv.SetMySeatOrder(u.MySeat)
		}

	case qqproto.EventSeat:
		// 客户端自己的走棋请求里确认到的席位（gameKey 不可靠时兜底）。
		log.Printf("[qq] 客户端请求确认席位: 我方=%d 红方=%d → 颜色=%s",
			u.MySeat, u.RedSeat, qqColorName(u.MySeat, u.RedSeat))
		if adv == nil {
			return
		}
		if u.RedSeat >= 0 {
			adv.SetRedSeat(u.RedSeat)
		}
		if u.MySeat >= 0 {
			adv.SetMySeatOrder(u.MySeat)
		}
		if u.MyColor >= 0 {
			adv.SetMyColor(u.MyColor)
		}

	case qqproto.EventMove:
		m := u.Move
		uci := engine.XYToUCI(m.X1, m.Y1, m.X2, m.Y2)
		piece := qqproto.PieceChar(m.Piece)
		pieceStr := "?"
		if piece != 0 {
			pieceStr = string(piece)
		}
		myTurn := u.MySeat >= 0 && m.NextSeat == u.MySeat
		log.Printf("[qq] 走棋: %s | 棋子序号=%d(%s) | 席位=%d | 协议(%d,%d)→(%d,%d) | 引擎(%d,%d)→(%d,%d)=%s | 我方=%d 红方=%d 颜色=%s | 下一步席位=%d 是否我方=%v",
			engine.SeatName(m.Seat), m.Piece, pieceStr, m.Seat,
			m.RX1, m.RY1, m.RX2, m.RY2,
			m.X1+1, m.Y1+1, m.X2+1, m.Y2+1, uci,
			u.MySeat, u.RedSeat, qqColorName(u.MySeat, u.RedSeat),
			m.NextSeat, myTurn)
		if !u.BoardOK {
			log.Printf("[qq] 警告: 引擎棋盘起点为空（可能丢帧/坐标错位），当前 FEN=%s", u.FEN)
		} else {
			log.Printf("[qq] 走后 FEN: %s", u.FEN)
		}
		if adv == nil {
			return
		}
		// 把最新的红方/我方席位同步给推荐器，避免颜色判断滞后。
		if u.RedSeat >= 0 {
			adv.SetRedSeat(u.RedSeat)
		}
		if u.MySeat >= 0 {
			adv.SetMySeatOrder(u.MySeat)
		}
		if u.MyColor >= 0 {
			adv.SetMyColor(u.MyColor) // 首手后用真实颜色校正（覆盖开局 hint）
		}
		adv.OnMove(engine.MoveInfo{
			MatchID:  u.MatchID,
			Seat:     m.Seat,
			X1:       m.X1,
			Y1:       m.Y1,
			X2:       m.X2,
			Y2:       m.Y2,
			NextSeat: m.NextSeat,
		})
	}
}
