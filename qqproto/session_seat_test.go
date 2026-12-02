package qqproto

import "testing"

// TestClientSeatOverridesGameKey 客户端走棋请求里的 seatID 优先于 gameKey。
// 实测部分对局 gameKey 两段席位都是 0，会把执红误判为执黑，导致棋盘上下翻转。
func TestClientSeatOverridesGameKey(t *testing.T) {
	sess := NewSession()
	sess.key = make([]byte, 16)
	for i := range sess.key {
		sess.key[i] = byte(i + 1)
	}

	plain := BuildRequestPlay(123, 456, 1, BuildMoveCmd(9, 2, 8, 5, 8))
	enc := Encrypt(plain, sess.key)
	frame := EncodePackage(&Package{
		MsgID:      MsgPlayReq,
		MsgBody:    enc,
		HasMsgBody: true,
		IFlag:      1,
		ISequence:  1,
	})

	upd, err := sess.HandleFrame(frame, true)
	if err != nil {
		t.Fatalf("解析客户端请求失败: %v", err)
	}
	if upd == nil || upd.Kind != EventSeat {
		t.Fatalf("期望 EventSeat，实际: %+v", upd)
	}
	if upd.MySeat != 1 {
		t.Fatalf("期望席位 1（红方），实际 %d", upd.MySeat)
	}

	// 之后再收到 gameKey 席位为 0 的开局，也不能覆盖已确认的席位
	sess.parseSeat("405603398_0_702896662_0_1796052850")
	if got := sess.MySeat(); got != 1 {
		t.Fatalf("gameKey 覆盖了客户端确认的席位，得到 %d", got)
	}
}

// 新一局不能沿用上一局由客户端确认的席位；gameKey 席位明确时应立即重新判色。
func TestResetForGameDoesNotReusePreviousClientSeat(t *testing.T) {
	sess := NewSession()
	sess.uin = 140650228
	sess.mySeat = 1
	sess.redSeat = 1
	sess.myColor = 1
	sess.seatByClient = true

	sess.resetForGame("140650228_0_1652429918_1_1796223193", 1)
	if sess.mySeat != 0 || sess.redSeat != 1 || sess.myColor != 0 {
		t.Fatalf("新局席位/颜色错误: my=%d red=%d color=%d", sess.mySeat, sess.redSeat, sess.myColor)
	}
	if sess.seatByClient {
		t.Fatal("新局不应保留上一局的客户端席位确认标记")
	}
}

// gameKey 两段席位相同则无法判断我方席位，不得把上一局颜色带入新局。
func TestResetForGameAmbiguousGameKey(t *testing.T) {
	sess := NewSession()
	sess.uin = 140650228
	sess.mySeat = 1
	sess.redSeat = 1
	sess.myColor = 1
	sess.seatByClient = true

	sess.resetForGame("140650228_0_700974661_0_1796223906", 1)
	if sess.mySeat != -1 || sess.redSeat != 1 || sess.myColor != -1 {
		t.Fatalf("歧义 gameKey 不应猜颜色: my=%d red=%d color=%d", sess.mySeat, sess.redSeat, sess.myColor)
	}
}

// 歧义开局后，若未先收到我方走棋请求，首手就是对手走红，可据此判定我方执黑。
func TestFirstMoveInfersBlackWhenSeatUnknown(t *testing.T) {
	sess := NewSession()
	sess.uin = 140650228
	sess.resetForGame("140650228_0_700974661_0_1796223906", 1)
	payload := []byte{
		CmdMoveResult, 1, 0, 0, 0, 0, 0, 0,
		95, 0, 8, 3, 5, 3, 26, 0, 1, 0, 0, 0,
	}
	upd, err := sess.onMoveResult(payload)
	if err != nil {
		t.Fatalf("解析首手失败: %v", err)
	}
	if upd == nil || upd.MySeat != 0 || upd.RedSeat != 1 || upd.MyColor != 0 {
		t.Fatalf("首手后应判定我方执黑: %+v", upd)
	}
}
