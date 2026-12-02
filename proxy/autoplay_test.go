package proxy

import (
	"bytes"
	"chessmaster/engine"
	"chessmaster/platform"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestMaskedTextFrame 构造的客户端帧必须能被 readWSFrame 正确解析（opcode/mask/payload）
func TestMaskedTextFrame(t *testing.T) {
	payload := []byte(`{"hello":"世界","n":123}`)
	frame := maskedTextFrame(payload)

	f, err := readWSFrame(bytes.NewReader(frame))
	if err != nil {
		t.Fatalf("readWSFrame: %v", err)
	}
	if !f.Fin {
		t.Error("期望 FIN=1")
	}
	if f.Opcode != wsOpcodeText {
		t.Errorf("opcode = %d, 期望 TEXT(1)", f.Opcode)
	}
	if !f.Masked {
		t.Error("客户端帧必须带掩码")
	}
	if !bytes.Equal(f.Payload, payload) {
		t.Errorf("payload 不匹配:\n got  %q\n want %q", f.Payload, payload)
	}
}

// TestBuildMovePayload 走棋报文结构与抓包样本一致
func TestBuildMovePayload(t *testing.T) {
	raw := buildMovePayload(370564822, 0, 7, 2, 4, 2, 0)

	var msg chessMoveMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("报文不是合法 JSON: %v\n%s", err, raw)
	}
	if msg.ChessReqMsg == nil || msg.ChessReqMsg.Move == nil {
		t.Fatalf("缺少 chess_req_msg.chessmove_req_msg: %s", raw)
	}
	m := msg.ChessReqMsg.Move
	if m.BeginPosX != 7 || m.BeginPosY != 2 || m.EndPosX != 4 || m.EndPosY != 2 {
		t.Errorf("坐标错误: %+v", m)
	}
	if m.Seat != 0 || msg.ChessReqMsg.MatchID != 370564822 {
		t.Errorf("seat/matchid 错误: %+v", m)
	}
}

// TestBuildMoveFrame 走棋注入帧必须与微信小程序真实报文格式一致：
// BINARY opcode + [4字节header=0x01480100][4字节len小端][JSON]
func TestBuildMoveFrame(t *testing.T) {
	frame := buildMoveFrame(370564822, 1, 7, 2, 4, 2, 0)

	f, err := readWSFrame(bytes.NewReader(frame))
	if err != nil {
		t.Fatalf("readWSFrame: %v", err)
	}
	if f.Opcode != wsOpcodeBinary {
		t.Fatalf("opcode = %d, 期望 BINARY(2)（真实报文是二进制协议）", f.Opcode)
	}
	if !f.Masked {
		t.Fatal("客户端帧必须带掩码")
	}
	// payload = [8字节头][JSON]
	if len(f.Payload) < 8 {
		t.Fatalf("payload 过短: %d 字节", len(f.Payload))
	}
	header := binary.LittleEndian.Uint32(f.Payload[0:4])
	if header != wsClientHeader {
		t.Errorf("header = %08X, 期望 %08X", header, wsClientHeader)
	}
	jsonLen := binary.LittleEndian.Uint32(f.Payload[4:8])
	if int(jsonLen)+8 != len(f.Payload) {
		t.Errorf("JSON 长度字段 = %d, 实际 JSON = %d 字节", jsonLen, len(f.Payload)-8)
	}
	jsonBytes := f.Payload[8:]
	var msg chessMoveMsg
	if err := json.Unmarshal(jsonBytes, &msg); err != nil {
		t.Fatalf("报文不是合法 JSON: %v\n%s", err, jsonBytes)
	}
	if msg.ChessReqMsg == nil || msg.ChessReqMsg.Move == nil {
		t.Fatal("缺少 chessmove_req_msg")
	}
	m := msg.ChessReqMsg.Move
	if m.Seat != 1 || msg.ChessReqMsg.MatchID != 370564822 {
		t.Errorf("seat/matchid 错误: seat=%d matchid=%d", m.Seat, msg.ChessReqMsg.MatchID)
	}
}

// TestWSHubInject 连接注册 + matchID 关联后，注入帧定向送达
func TestWSHubInject(t *testing.T) {
	hub := NewWSHub()
	var buf bytes.Buffer
	conn := newWSConn(&buf)
	hub.Register(conn)
	defer hub.Unregister(conn)

	// 未关联对局：注入失败
	if err := hub.InjectText(42, []byte("x")); err == nil {
		t.Fatal("未关联 matchid 时注入应失败")
	}

	conn.Touch(42)
	payload := []byte(`{"matchid":42,"hi":1}`)
	if err := hub.InjectText(42, payload); err != nil {
		t.Fatalf("注入失败: %v", err)
	}

	f, err := readWSFrame(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("解析注入帧: %v", err)
	}
	if !bytes.Equal(f.Payload, payload) {
		t.Errorf("注入 payload 不匹配:\n got  %q\n want %q", f.Payload, payload)
	}

	// 其他对局 ID 不应命中
	if err := hub.InjectText(999, []byte("y")); err == nil {
		t.Error("不匹配的 matchid 注入应失败")
	}
}

// TestAutoPlayOnRecommend 托管开启时推荐 → 延迟后自动注入走棋报文
func TestAutoPlayOnRecommend(t *testing.T) {
	advisor := engine.NewAdvisor(nil, -1, 10)
	advisor.OnGameStart(12345, "测试对局")
	advisor.SetRedSeat(0)     // 红方席位=0
	advisor.SetMySeatOrder(0) // 我方=红（开局轮到我，IsMyTurn=true）

	hub := NewWSHub()
	var buf bytes.Buffer
	conn := newWSConn(&buf)
	conn.SetKind(platform.KindTT) // 模拟首帧已判定为天天象棋（注入闸门要求平台已知）
	hub.Register(conn)
	defer hub.Unregister(conn)
	conn.Touch(12345)

	ap := NewAutoPlay(advisor, hub)
	ap.minWait = 0
	ap.maxWait = 10 * time.Millisecond

	// 未开启：不注入
	ap.OnRecommend("h2e2", 7, 2, 4, 2)
	time.Sleep(30 * time.Millisecond)
	if buf.Len() != 0 {
		t.Fatal("托管未开启时不应注入")
	}

	// 开启托管 → 延迟后注入
	ap.SetEnabled(true)
	ap.OnRecommend("h2e2", 7, 2, 4, 2)
	time.Sleep(80 * time.Millisecond)

	if buf.Len() == 0 {
		t.Fatal("托管开启后应注入走棋报文")
	}
	f, err := readWSFrame(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("解析注入帧: %v", err)
	}
	s := string(f.Payload)
	if !strings.Contains(s, `"matchid":12345`) || !strings.Contains(s, `"beginposx":7`) ||
		!strings.Contains(s, `"endposy":2`) || !strings.Contains(s, `"seat":0`) {
		t.Errorf("注入报文缺少关键字段: %s", s)
	}
}

// TestAutoPlayExpired 已不轮到我方时（如刚走完/悔棋后）放弃注入
func TestAutoPlayExpired(t *testing.T) {
	advisor := engine.NewAdvisor(nil, -1, 10)
	advisor.OnGameStart(12345, "测试对局")
	advisor.SetRedSeat(1)     // 红方席位=1
	advisor.SetMySeatOrder(0) // 我方=黑（开局红先走，IsMyTurn=false）

	hub := NewWSHub()
	var buf bytes.Buffer
	conn := newWSConn(&buf)
	hub.Register(conn)
	defer hub.Unregister(conn)
	conn.Touch(12345)

	ap := NewAutoPlay(advisor, hub)
	ap.minWait = 0
	ap.maxWait = 10 * time.Millisecond
	ap.SetEnabled(true)

	ap.OnRecommend("h2e2", 7, 2, 4, 2)
	time.Sleep(50 * time.Millisecond)
	if buf.Len() != 0 {
		t.Fatal("非我回合时不应注入")
	}
}

// TestShouldBlockManual 托管开启本身不构成拦截条件；只有"确实有一手棋排队待注入"才拦。
// 旧实现只看 enabled：托管开着但引擎还没算完 / 推荐已被丢弃时也拦，
// 用户手动走棋被静默丢弃，客户端等不到 ack 就把棋盘锁死（最终超时判负）。
// 完整四状态组合见 autoplay_block_test.go 的 TestShouldBlockManualOnlyWhenPending。
func TestShouldBlockManual(t *testing.T) {
	advisor := engine.NewAdvisor(nil, -1, 10)
	ap := NewAutoPlay(advisor, NewWSHub())
	if ap.ShouldBlockManual() {
		t.Fatal("默认应不屏蔽")
	}
	ap.SetEnabled(true)
	if ap.ShouldBlockManual() {
		t.Fatal("仅开启托管（尚无待注入棋子）不应屏蔽手动走棋")
	}
}

// TestAutoPlayPauseResume 对局结束 Pause → 暂停执行但保留用户开启意愿；
// 新一轮 Resume → 自动恢复；用户手动关闭/重开也应正确
func TestAutoPlayPauseResume(t *testing.T) {
	advisor := engine.NewAdvisor(nil, -1, 10)
	ap := NewAutoPlay(advisor, NewWSHub())

	ap.SetEnabled(true)
	if !ap.Enabled() {
		t.Fatal("开启后应处于执行状态")
	}

	// 对局结束：暂停（用户开启意愿保留）
	ap.Pause()
	if ap.Enabled() {
		t.Fatal("Pause 后不应执行走棋")
	}
	// 暂停期间推荐应被丢弃
	hub := NewWSHub()
	var buf bytes.Buffer
	conn := newWSConn(&buf)
	hub.Register(conn)
	defer hub.Unregister(conn)
	conn.Touch(12345)
	ap2 := NewAutoPlay(advisor, hub)
	ap2.minWait = 0
	ap2.maxWait = 5 * time.Millisecond
	ap2.SetEnabled(true)
	ap2.Pause()
	ap2.OnRecommend("h2e2", 7, 2, 4, 2)
	time.Sleep(30 * time.Millisecond)
	if buf.Len() != 0 {
		t.Fatal("暂停期间不应注入走棋")
	}

	// 新一轮开始：恢复
	ap.Resume()
	if !ap.Enabled() {
		t.Fatal("Resume 后应恢复执行")
	}

	// 用户手动关闭：enabled=false
	ap.SetEnabled(false)
	if ap.Enabled() {
		t.Fatal("关闭后不应执行")
	}
	// 关闭状态下 Pause 不应重新激活
	ap.Pause()
	if ap.Enabled() {
		t.Fatal("关闭状态 Pause 后仍不应执行")
	}
	// 用户重开：即使处于暂停态也直接恢复执行
	ap.SetEnabled(true)
	ap.Pause()
	if ap.Enabled() {
		t.Fatal("重开后 Pause 应生效")
	}
	ap.SetEnabled(true)
	if !ap.Enabled() {
		t.Fatal("用户手动重开应清除暂停并恢复执行")
	}
}
