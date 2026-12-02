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
