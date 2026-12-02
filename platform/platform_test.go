package platform

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sampleRecord 对应 logs/chess_*.jsonl 里的一行（logger 的记录结构）
type sampleRecord struct {
	Direction string `json:"direction"`
	Source    string `json:"source"`
	MatchID   int64  `json:"matchid"`
	Seat      int    `json:"seat"`
	BeginPosX int    `json:"beginposx"`
	BeginPosY int    `json:"beginposy"`
	EndPosX   int    `json:"endposx"`
	EndPosY   int    `json:"endposy"`
	MoveType  int    `json:"movetype"`
	NextSeat  int    `json:"nextseat"`
	RoundTime int    `json:"roundtime"`
	RawJSON   string `json:"raw_json"`
}

func loadSamples(t *testing.T) []sampleRecord {
	t.Helper()
	path := filepath.Join("testdata", "tt_chess_ack_20261128.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开样本失败: %v", err)
	}
	defer f.Close()

	var recs []sampleRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r sampleRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("样本行解析失败: %v", err)
		}
		recs = append(recs, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("读取样本失败: %v", err)
	}
	if len(recs) == 0 {
		t.Fatal("样本为空")
	}
	return recs
}

// TestParseMoveJSONFromRealSamples 用 2026-11-28 实抓的一整局（46 手）校验解析：
// JSON 里的每个字段都必须和 logger 记录的字段逐一对上，不能只是"解析不报错"。
func TestParseMoveJSONFromRealSamples(t *testing.T) {
	recs := loadSamples(t)
	acks := 0
	for i, r := range recs {
		mv, ok, err := ParseMoveJSON([]byte(r.RawJSON))
		if err != nil {
			t.Fatalf("第 %d 条解析出错: %v", i+1, err)
		}
		if !ok {
			t.Fatalf("第 %d 条应包含走棋信息，实际未解析到", i+1)
		}
		if mv.MatchID != r.MatchID || mv.Seat != r.Seat ||
			mv.BeginX != r.BeginPosX || mv.BeginY != r.BeginPosY ||
			mv.EndX != r.EndPosX || mv.EndY != r.EndPosY ||
			mv.MoveType != r.MoveType || mv.NextSeat != r.NextSeat ||
			mv.RoundTime != r.RoundTime {
			t.Fatalf("第 %d 条字段不一致:\n解析=%s\n样本=%+v", i+1, mv, r)
		}
		if mv.IsAck {
			acks++
			if mv.Source != "chess_ack_msg" {
				t.Fatalf("第 %d 条 source 应为 chess_ack_msg，实际 %s", i+1, mv.Source)
			}
		}
	}
	if acks != len(recs) {
		t.Logf("样本中 ack=%d 总数=%d（本样本应全为 ack）", acks, len(recs))
	}
}

// TestValidateTurnChainRealGame 是这次重构的核心断言：
// 服务器 ack 里自带 nextseat，整局自洽 —— 也就是说"该谁走下一步"不需要靠猜。
func TestValidateTurnChainRealGame(t *testing.T) {
	recs := loadSamples(t)
	moves := make([]Move, 0, len(recs))
	for _, r := range recs {
		mv, ok, err := ParseMoveJSON([]byte(r.RawJSON))
		if err != nil || !ok {
			t.Fatalf("样本解析失败: err=%v ok=%v", err, ok)
		}
		moves = append(moves, mv)
	}
	if err := ValidateTurnChain(moves); err != nil {
		t.Fatalf("实抓整局轮次链断裂: %v", err)
	}
	if len(moves) < 40 {
		t.Fatalf("样本步数偏少（%d），不足以验证轮次链", len(moves))
	}
	t.Logf("已验证 %d 手，首手 seat=%d nextseat=%d，末手 seat=%d nextseat=%d",
		len(moves), moves[0].Seat, moves[0].NextSeat,
		moves[len(moves)-1].Seat, moves[len(moves)-1].NextSeat)
}

// TestValidateTurnChainDetectsBreak 反向用例：轮次真断了必须报错，不能静默通过
func TestValidateTurnChainDetectsBreak(t *testing.T) {
	moves := []Move{
		{Seat: 0, NextSeat: 1, BeginX: 7, BeginY: 0, EndX: 6, EndY: 2},
		{Seat: 0, NextSeat: 1, BeginX: 2, BeginY: 6, EndX: 2, EndY: 5}, // 应为 seat=1
	}
	if err := ValidateTurnChain(moves); err == nil {
		t.Fatal("轮次断裂未被发现")
	}
}

// TestDecodeEnvelopeRoundTrip 走棋帧打包与解包必须互逆
func TestDecodeEnvelopeRoundTrip(t *testing.T) {
	jsonBytes := BuildTTMovePayload(MatchPayloadArgs{
		MatchID: 379671098, Seat: 0, X1: 7, Y1: 0, X2: 6, Y2: 2, RoundTime: 1,
	})
	payload := BuildBinaryPayload(TTClientHeader, jsonBytes)

	env, err := DecodeEnvelope(payload)
	if err != nil {
		t.Fatalf("解包失败: %v", err)
	}
	if env.Header != TTClientHeader {
		t.Fatalf("header 不符: %08X != %08X", env.Header, TTClientHeader)
	}
	if string(env.JSON) != string(jsonBytes) {
		t.Fatalf("JSON 不符:\n%s\n%s", env.JSONStr(), jsonBytes)
	}
	mv, ok, err := ParseMoveJSON(env.JSON)
	if err != nil || !ok {
		t.Fatalf("打包出来的帧无法回解析: err=%v ok=%v", err, ok)
	}
	if !mv.IsAck && mv.Source != "chess_req_msg" {
		t.Fatalf("应是客户端请求包，实际 source=%s", mv.Source)
	}
	if mv.MatchID != 379671098 || mv.BeginX != 7 || mv.BeginY != 0 || mv.EndX != 6 || mv.EndY != 2 {
		t.Fatalf("回解析字段不符: %s", mv)
	}
}

// TestDecodeEnvelopeRejectsBroken 长度越界/非 JSON 必须拒绝
func TestDecodeEnvelopeRejectsBroken(t *testing.T) {
	cases := [][]byte{
		[]byte{1, 2, 3},
		{0x00, 0x48, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00},      // 长度 0
		{0x00, 0x48, 0x01, 0x01, 0xFF, 0x00, 0x00, 0x00, 'x'}, // 长度越界
		BuildBinaryPayload(TTClientHeader, []byte("hello")),   // 非 JSON
	}
	for i, c := range cases {
		if _, err := DecodeEnvelope(c); err == nil {
			t.Fatalf("用例 %d 应报错", i+1)
		}
	}
}

// TestDetectKindFromClientFrame 只有 0x01480100 才认天天象棋
func TestDetectKindFromClientFrame(t *testing.T) {
	tt := BuildBinaryPayload(TTClientHeader, []byte(`{"param":0}`))
	if k := DetectKindFromClientFrame(tt); k != KindTT {
		t.Fatalf("天天象棋首帧判定失败: %s", k)
	}
	other := BuildBinaryPayload(0x12345678, []byte(`{"param":0}`))
	if k := DetectKindFromClientFrame(other); k != KindUnknown {
		t.Fatalf("未知帧头不应被判成任何平台，实际 %s", k)
	}
	if k := DetectKindFromClientFrame(nil); k != KindUnknown {
		t.Fatalf("空帧不应被判成任何平台，实际 %s", k)
	}
}

// TestFamilyOf 域名族判定（决定该不该解密）
func TestFamilyOf(t *testing.T) {
	cases := map[string]Family{
		"wxminigame.srv.jjmatch.cn:443": FamilyJJMatch,
		"aetcollector.srv.jjmatch.cn":   FamilyJJMatch,
		"msgdx.srv.jj.cn:443":           FamilyJJ,
		"arena.srv.jj.cn":               FamilyJJ,
		"chinachess-m.cache.jj.cn":      FamilyUnknown,
		"img1.cache.jj.cn":              FamilyUnknown,
		"notify.qqchess.qq.com":         FamilyQQChess,
	}
	for host, want := range cases {
		if got := FamilyOf(host); got != want {
			t.Fatalf("%s 应为 %s，实际 %s", host, want, got)
		}
	}
}

// TestAdapters TT 能造帧，JJ 必须明确拒绝而不是乱造
func TestAdapters(t *testing.T) {
	mv := Move{MatchID: 379671098, Seat: 0, BeginX: 7, BeginY: 0, EndX: 6, EndY: 2, RoundTime: 1}
	payload, err := AdapterByKind(KindTT).BuildClientMovePayload(mv)
	if err != nil {
		t.Fatalf("TT 造帧失败: %v", err)
	}
	if len(payload) < 8 {
		t.Fatalf("TT 帧过短: %d", len(payload))
	}
	if _, err := AdapterByKind(KindJJ).BuildClientMovePayload(mv); !errors.Is(err, ErrNeedSample) {
		t.Fatalf("JJ 未实现时必须返回 ErrNeedSample，实际 %v", err)
	}
	if AdapterByKind(KindUnknown) != nil {
		t.Fatal("未知平台不应返回适配器")
	}
}

// TestParseMoveJSONNoMove 普通业务报文不应被当成走棋
func TestParseMoveJSONNoMove(t *testing.T) {
	mv, ok, err := ParseMoveJSON([]byte(`{"chess_ack_msg":{"matchid":1,"chesssetcolor_ack_msg":{"redseat":1}}}`))
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if ok {
		t.Fatalf("非走棋报文被误判为走棋: %s", mv)
	}
}
