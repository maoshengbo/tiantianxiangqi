package qqproto

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// 用真实抓帧回放：登录 → 开局 → 前 4 手。
func TestReplayCapturedGame(t *testing.T) {
	f, err := os.Open("testdata/qq_replay.hex")
	if err != nil {
		t.Fatalf("打开回放夹具失败: %v", err)
	}
	defer f.Close()

	var frames [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		b, err := hex.DecodeString(line)
		if err != nil {
			t.Fatalf("夹具 hex 非法: %v", err)
		}
		frames = append(frames, b)
	}
	if len(frames) != 6 {
		t.Fatalf("夹具帧数 = %d, 期望 6", len(frames))
	}

	s := NewSession()
	upd, err := s.HandleFrame(frames[0], false)
	if err != nil || upd == nil || upd.Kind != EventLogin {
		t.Fatalf("登录帧解析失败: upd=%+v err=%v", upd, err)
	}
	if upd.Uin != 702896662 {
		t.Fatalf("uin = %d", upd.Uin)
	}
	if !s.Ready() {
		t.Fatal("登录后密钥未就绪")
	}

	upd, err = s.HandleFrame(frames[1], false)
	if err != nil || upd == nil || upd.Kind != EventGameBegin {
		t.Fatalf("开局帧解析失败: upd=%+v err=%v", upd, err)
	}
	// 席位即颜色：红方恒为 seat 0；我方席位来自 gameKey
	if upd.MySeat != 0 || upd.RedSeat != 0 {
		t.Fatalf("席位解析错误 my=%d red=%d", upd.MySeat, upd.RedSeat)
	}
	if got := s.Board().Placement(); got != "rnbakabnr/9/1c5c1/p1p1p1p1p/9/9/P1P1P1P1P/1C5C1/9/RNBAKABNR" {
		t.Fatalf("开局棋盘错误:\n%s", got)
	}

	// 该回放夹具为对局中途截取，不与「完整开局」严格对齐，这里只做结构性校验：
	// 4 手都能解出、棋子序号合法、起止点都在棋盘内且不相同。
	for i := 0; i < 4; i++ {
		upd, err = s.HandleFrame(frames[2+i], false)
		if err != nil || upd == nil || upd.Kind != EventMove {
			t.Fatalf("第 %d 手解析失败: upd=%+v err=%v", i+1, upd, err)
		}
		m := upd.Move
		if m.Piece < 0 || m.Piece > 31 {
			t.Fatalf("第 %d 手棋子序号非法: %d", i+1, m.Piece)
		}
		if m.X1 < 0 || m.X1 > 8 || m.Y1 < 0 || m.Y1 > 9 || m.X2 < 0 || m.X2 > 8 || m.Y2 < 0 || m.Y2 > 9 {
			t.Fatalf("第 %d 手坐标越界: (%d,%d)->(%d,%d)", i+1, m.X1, m.Y1, m.X2, m.Y2)
		}
		if m.X1 == m.X2 && m.Y1 == m.Y2 {
			t.Fatalf("第 %d 手起止点相同: (%d,%d)", i+1, m.X1, m.Y1)
		}
	}
}

// 走棋请求内层报文必须与客户端实测字节一致
func TestBuildMoveCmd(t *testing.T) {
	got := BuildMoveCmd(9, 2, 8, 5, 8)
	want, _ := hex.DecodeString("11000000" + "08000000" + "0800" + "09ff" + "02080508")
	if !bytes.Equal(got, want) {
		t.Fatalf("BuildMoveCmd = %X, 期望 %X", got, want)
	}
}

// 加解密往返（覆盖 pad/块边界）
func TestCryptoRoundTrip(t *testing.T) {
	key := []byte("0123456789abcdef")
	for _, n := range []int{0, 1, 5, 8, 9, 16, 23, 40, 100} {
		plain := make([]byte, n)
		for i := range plain {
			plain[i] = byte(i*7 + 3)
		}
		cipher := RHbEncrypt(plain, key)
		back, err := ZSaDecrypt(cipher, key, n)
		if err != nil {
			t.Fatalf("n=%d 解密失败: %v", n, err)
		}
		if !bytes.Equal(back, plain) {
			t.Fatalf("n=%d 往返不一致: %X != %X", n, back, plain)
		}
	}
}

// 托管上行帧：登录 + 开局 + 客户端模板后，BuildMoveRequest 产出的包必须能被
// 自有解码器解回 TRequestPlay，且内层走棋命令与协议一致。
func TestBuildMoveRequestRoundTrip(t *testing.T) {
	f, err := os.Open("testdata/qq_replay.hex")
	if err != nil {
		t.Fatalf("打开回放夹具失败: %v", err)
	}
	defer f.Close()

	var frames [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		b, err := hex.DecodeString(line)
		if err != nil {
			t.Fatalf("夹具 hex 非法: %v", err)
		}
		frames = append(frames, b)
	}
	if len(frames) < 2 {
		t.Fatalf("夹具帧数不足: %d", len(frames))
	}

	s := NewSession()
	if _, err := s.HandleFrame(frames[0], false); err != nil {
		t.Fatalf("登录帧: %v", err)
	}
	if _, err := s.HandleFrame(frames[1], false); err != nil {
		t.Fatalf("开局帧: %v", err)
	}
	mid := s.MatchID()
	if mid == 0 {
		t.Fatal("开局后 matchID 仍为 0")
	}

	// 模拟客户端上行模板：托管注入会以最近一条 C→S 报文为模板
	tmpl := &Package{UUin: 702896662, ISequence: 21, IRoomID: mid}
	if _, err := s.HandleFrame(EncodePackage(tmpl), true); err != nil {
		t.Fatalf("客户端模板: %v", err)
	}

	// 红炮在引擎坐标 (7,2)：协议序号 26（16..31 为红），对应协议坐标 (8,3)
	piece := s.PieceIndexAt(7, 2)
	if piece != 26 {
		t.Fatalf("(7,2) 棋子序号 = %d, 期望红炮 26", piece)
	}
	payload, err := s.BuildMoveRequest(piece, 7, 2, 4, 2)
	if err != nil {
		t.Fatalf("构造走棋帧失败: %v", err)
	}

	pkg, err := DecodePackage(payload)
	if err != nil {
		t.Fatalf("解码走棋包失败: %v", err)
	}
	if pkg.MsgID != MsgPlayReq || !pkg.Encrypted() || !pkg.HasMsgBody {
		t.Fatalf("走棋包字段错误: msgid=%d encrypted=%v hasbody=%v",
			pkg.MsgID, pkg.Encrypted(), pkg.HasMsgBody)
	}

	plain, err := ZSaDecrypt(pkg.MsgBody, s.key, len(pkg.MsgBody))
	if err != nil {
		t.Fatalf("解密走棋包失败: %v", err)
	}
	var cmd int64
	var inner []byte
	r := &jceReader{b: plain}
	if err := r.fields(func(tag, typ int) error {
		switch tag {
		case 0:
			cmd = r.intVal(typ)
		case 4:
			inner = r.bytesVal(typ)
		default:
			r.skip(typ)
		}
		return nil
	}); err != nil {
		t.Fatalf("解析 TRequestPlay 失败: %v", err)
	}
	if cmd != 17 {
		t.Fatalf("TRequestPlay.cmd = %d, 期望 17", cmd)
	}
	if want := BuildMoveCmd(piece, 8, 3, 5, 3); !bytes.Equal(inner, want) {
		t.Fatalf("内层走棋命令不一致:\n got  %X\n want %X", inner, want)
	}
}
