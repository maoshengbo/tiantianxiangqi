package proxy

import (
	"chessmaster/engine"
	"testing"
)

// TestDetectGameEvents_Regret 用真实抓包报文（logs/ws_2026-08-27.jsonl）验证
// 悔棋协议解析 → advisor.OnUndo 回退的完整链路：
//
//	chessrespondregretex_ack_msg {seat:1, result:1}  → 黑(seat=1)悔棋生效
func TestDetectGameEvents_Regret(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10) // mySeat=-1：不触发引擎推荐，仅更新棋盘
	a.SetRedSeat(0)                     // 真实日志：红=seat0，黑=seat1
	a.OnGameStart(367733342, "测试对局")

	// 走棋（坐标取自真实日志）：红炮 h2e2 → 黑炮 b7e7 → 红帅进一 e0e1
	a.OnMove(engine.MoveInfo{MatchID: 367733342, Seat: 0, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 1})
	a.OnMove(engine.MoveInfo{MatchID: 367733342, Seat: 1, X1: 1, Y1: 7, X2: 4, Y2: 7, NextSeat: 0})
	a.OnMove(engine.MoveInfo{MatchID: 367733342, Seat: 0, X1: 4, Y1: 0, X2: 4, Y2: 1, NextSeat: 1})

	// 悔棋前快照
	before := a.Snapshot()
	if len(before.History) != 3 {
		t.Fatalf("悔棋前 history 长度 = %d, 期望 3", len(before.History))
	}

	// 服务器确认悔棋（黑 seat=1 发起，我方 result=1 同意，真实报文结构）
	regretBody := `{
  "chess_ack_msg": {
    "matchid": 367733342,
    "chessrespondregretex_ack_msg": {
      "seat": 1,
      "result": 1,
      "text": "",
      "pay": [0, 0]
    }
  }
}`
	detectGameEvents(regretBody, a, nil)

	after := a.Snapshot()
	if len(after.History) != 1 {
		t.Fatalf("悔棋后 history 长度 = %d, 期望 1（黑炮+红帅应被撤销）", len(after.History))
	}
	if after.History[0].UCI != "h2e2" {
		t.Fatalf("悔棋后 history[0] = %s, 期望 h2e2", after.History[0].UCI)
	}
	// 黑炮回原位 (1,7)、红帅回原位 (4,0)
	if after.Cells[7][1] != "c" {
		t.Fatalf("黑炮应回 (1,7), got %q", after.Cells[7][1])
	}
	if after.Cells[0][4] != "K" {
		t.Fatalf("红帅应回 (4,0), got %q", after.Cells[0][4])
	}
	// 轮到黑走（CurSide 0=黑）
	if after.CurSide != 0 {
		t.Fatalf("悔棋后 CurSide = %d, 期望 0（轮到黑）", after.CurSide)
	}
}

// TestDetectGameEvents_RegretRejected 悔棋被拒绝（result=0）不应回退
func TestDetectGameEvents_RegretRejected(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	a.SetRedSeat(0)
	a.OnGameStart(367733342, "测试对局")

	a.OnMove(engine.MoveInfo{MatchID: 367733342, Seat: 0, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 1})
	a.OnMove(engine.MoveInfo{MatchID: 367733342, Seat: 1, X1: 1, Y1: 7, X2: 4, Y2: 7, NextSeat: 0})

	// 悔棋请求推送（result=0，等待响应，不生效）
	reqBody := `{"chess_ack_msg":{"matchid":367733342,"chessregretex_ack_msg":{"seat":1,"result":0,"text":""}}}`
	detectGameEvents(reqBody, a, nil)

	snap := a.Snapshot()
	if len(snap.History) != 2 {
		t.Fatalf("请求中不应回退, history 长度 = %d, 期望 2", len(snap.History))
	}
}

// ============ 锦标赛对局生命周期（logs/ws_2026-08-29.jsonl 真实报文） ============
// 锦标赛全程复用同一 matchid，结束不走 chessgameover 而是 surrender + resultex，
// 新一轮开始只推 enterround + layoutbegin（无 entermatch）。

// TestTournament_FirstRoundSurrender 锦标赛第一局：对手认输 → 对局结束、我方胜、棋盘清空
func TestTournament_FirstRoundSurrender(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	// 第一轮：entermatch → enterround(seatorder=0) → layoutbegin → setcolor(redseat=0)
	a.OnGameStart(361653997, "象棋锦标赛")
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":0}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	// 走几步（坐标取自真实日志）
	a.OnMove(engine.MoveInfo{MatchID: 361653997, Seat: 0, X1: 1, Y1: 2, X2: 4, Y2: 2, NextSeat: 1})
	a.OnMove(engine.MoveInfo{MatchID: 361653997, Seat: 1, X1: 7, Y1: 7, X2: 4, Y2: 7, NextSeat: 0})
	if n := len(a.Snapshot().History); n != 2 {
		t.Fatalf("走棋后 history = %d, 期望 2", n)
	}

	// 第一局结束：对方认输（seat=1=认输方/败者，我方 seat=0 → 我胜）
	surrenderBody := `{
  "chess_ack_msg": {
    "matchid": 361653997,
    "chesssurrender_ack_msg": {"seat": 1, "result": 1}
  }
}`
	detectGameEvents(surrenderBody, a, nil)

	snap := a.Snapshot()
	if snap.Active {
		t.Fatalf("认输后对局应结束, active=true")
	}
	if snap.ResultType != engine.ResultWin {
		t.Fatalf("我方应获胜, resultType=%d 结果=%q", snap.ResultType, snap.Result)
	}
	if snap.Result != "你获胜 · 对方认输" {
		t.Fatalf("结果文本 = %q, 期望 %q", snap.Result, "你获胜 · 对方认输")
	}
	// 棋盘应清空（结束即清空）
	for y := 0; y < 10; y++ {
		for x := 0; x < 9; x++ {
			if snap.Cells[y][x] != "" {
				t.Fatalf("结束后棋盘应清空, cells[%d][%d]=%q", y, x, snap.Cells[y][x])
			}
		}
	}
	if len(snap.History) != 0 {
		t.Fatalf("结束后 history 应清空, len=%d", len(snap.History))
	}
}

// TestTournament_ResultExLate 结果结算报文（resultex）兜底结束：
// 即使 surrender 未识别，resultex 的 lossseat 也应触发结束
func TestTournament_ResultExLate(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	a.OnGameStart(361653997, "象棋锦标赛")
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":0}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	// 只来 resultex（lossseat=1=对方败，我方 seat=0 胜）
	resultexBody := `{
  "chess_ack_msg": {
    "matchid": 361653997,
    "chessrespondresultex_ack_msg": {
      "lossseat": 1, "type": 2, "desc": ""
    }
  }
}`
	detectGameEvents(resultexBody, a, nil)

	snap := a.Snapshot()
	if snap.Active {
		t.Fatalf("resultex 后对局应结束, active=true")
	}
	if snap.ResultType != engine.ResultWin {
		t.Fatalf("我方应获胜, resultType=%d", snap.ResultType)
	}
	// 重复的结束报文应被去重（再推一次 surrender 不应报错/改变结果）
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssurrender_ack_msg":{"seat":1,"result":1}}}`, a, nil)
	if s2 := a.Snapshot(); s2.ResultType != engine.ResultWin {
		t.Fatalf("重复结束报文后结果被改变: %d", s2.ResultType)
	}
}

// TestTournament_SecondRoundReset 锦标赛第二轮：enterround+layoutbegin 必须重置棋盘，
// 上一轮棋子/历史不能残留；mySeat 更新为新一轮席位
func TestTournament_SecondRoundReset(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	// 第一轮（我方 seat=0，执红）
	a.OnGameStart(361653997, "象棋锦标赛")
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":0}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)
	a.OnMove(engine.MoveInfo{MatchID: 361653997, Seat: 0, X1: 1, Y1: 2, X2: 4, Y2: 2, NextSeat: 1})
	a.OnMove(engine.MoveInfo{MatchID: 361653997, Seat: 1, X1: 7, Y1: 7, X2: 4, Y2: 7, NextSeat: 0})
	// 第一局结束
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssurrender_ack_msg":{"seat":1,"result":1}}}`, a, nil)

	// 第二轮开始：enterround(seatorder=1) → layoutbegin → setcolor(redseat=0)，无 entermatch
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":1}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	snap := a.Snapshot()
	if !snap.Active {
		t.Fatalf("第二轮应处于对局中, active=false")
	}
	if snap.MySeat != 1 {
		t.Fatalf("第二轮我方席位 = %d, 期望 1", snap.MySeat)
	}
	if snap.RedSeat != 0 {
		t.Fatalf("第二轮红方席位 = %d, 期望 0", snap.RedSeat)
	}
	if snap.MyColor != 0 {
		t.Fatalf("第二轮我应执黑, myColor=%d", snap.MyColor)
	}
	if len(snap.History) != 0 {
		t.Fatalf("第二轮 history 应清空, len=%d", len(snap.History))
	}
	if snap.Result != "" || snap.ResultType != engine.ResultNone {
		t.Fatalf("第二轮结果应清空, result=%q type=%d", snap.Result, snap.ResultType)
	}
	// 棋盘应为初始局面：红帅 (4,0)，黑将 (4,9)
	if snap.Cells[0][4] != "K" || snap.Cells[9][4] != "k" {
		t.Fatalf("第二轮棋盘应重置为初始局面, K=%q k=%q", snap.Cells[0][4], snap.Cells[9][4])
	}
}

// TestGameOver_SeatIsWinner chessgameover_ack_msg.seat=胜者（真实日志验证）：
// 15:58:23 局 mySeat=0，gameover seat=0 "对方断线超时判负" + resultex lossseat=1 → 我方胜
func TestGameOver_SeatIsWinner(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	a.OnGameStart(370564837, "测试对局")
	detectGameEvents(`{"match_ack_msg":{"matchid":370564837,"enterround_ack_msg":{"seatorder":0}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":370564837,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":370564837,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	// seat=0=胜者=我方席位 → 我方胜
	gameoverBody := `{"chess_ack_msg":{"matchid":370564837,"chessgameover_ack_msg":{"seat":0,"text":"对方断线超时，判负！"}}}`
	detectGameEvents(gameoverBody, a, nil)
	if snap := a.Snapshot(); snap.ResultType != engine.ResultWin {
		t.Fatalf("seat=胜者=我方应获胜, resultType=%d 结果=%q", snap.ResultType, snap.Result)
	}
}

// TestGameOver_SeatIsWinnerLose 我方判负场景：seat=胜者=对方席位 → 我方负
// （15:59:31 局 mySeat=0，gameover seat=1 "您走棋超时，判负！"）
func TestGameOver_SeatIsWinnerLose(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	a.OnGameStart(370564837, "测试对局")
	detectGameEvents(`{"match_ack_msg":{"matchid":370564837,"enterround_ack_msg":{"seatorder":0}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":370564837,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":370564837,"chesssetcolor_ack_msg":{"redseat":1}}}`, a, nil)

	gameoverBody := `{"chess_ack_msg":{"matchid":370564837,"chessgameover_ack_msg":{"seat":1,"text":"您走棋超时，判负！"}}}`
	detectGameEvents(gameoverBody, a, nil)
	if snap := a.Snapshot(); snap.ResultType != engine.ResultLose {
		t.Fatalf("我方超时判负, resultType=%d 结果=%q", snap.ResultType, snap.Result)
	}
}

// TestGameOver_ResultUnknown 我方席位未识别时，结束结果标记为未知而非误报胜负
func TestGameOver_ResultUnknown(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	a.OnGameStart(370564837, "测试对局")

	detectGameEvents(`{"chess_ack_msg":{"matchid":370564837,"chessgameover_ack_msg":{"seat":0,"text":"对方绝杀"}}}`, a, nil)
	snap := a.Snapshot()
	if snap.ResultType != engine.ResultUnknown {
		t.Fatalf("席位未知应显示未知, resultType=%d", snap.ResultType)
	}
}

// TestClientSurrender 我方主动认输（chesssurrender_req_msg）应结束对局
func TestClientSurrender(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	a.OnGameStart(361653997, "象棋锦标赛")
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":1}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	reqBody := `{"chess_req_msg":{"matchid":361653997,"chesssurrender_req_msg":{"seat":1}}}`
	detectClientEvents(reqBody, a, nil)

	snap := a.Snapshot()
	if snap.Active {
		t.Fatalf("主动认输后对局应结束, active=true")
	}
	if snap.ResultType != engine.ResultLose {
		t.Fatalf("主动认输应标记为负, resultType=%d 结果=%q", snap.ResultType, snap.Result)
	}
}

// TestTournament_EndToEnd 用真实抓包报文体（logs/ws_2026-08-29.jsonl）完整模拟
// 锦标赛 第一轮(32强) → 对方认输 → 晋级 → 第二轮(16强) 全流程，验证：
//  1. 第一轮结束走 surrender + resultex（无 gameover）→ 对局结束、我胜、棋盘清空
//  2. 第二轮只推 enterround + layoutbegin（无 entermatch、matchid 复用）→ 棋盘重置、席位更新
func TestTournament_EndToEnd(t *testing.T) {
	a := engine.NewAdvisor(nil, -1, 10)
	mid := int64(361653997)

	// —— 进入锦标赛 + 第一轮（真实报文：entermatch → enterround → layoutbegin → setcolor）——
	detectGameEvents(`{
  "match_ack_msg": {"matchid": 361653997, "entermatch_ack_msg": {"matchid": 361653997, "matchname": "象棋锦标赛", "totalmatchplayer": 64}}
}`, a, nil)
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":0}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	if s := a.Snapshot(); s.MySeat != 0 || s.MyColor != 1 || !s.Active {
		t.Fatalf("第一轮初始状态错误: seat=%d color=%d active=%v", s.MySeat, s.MyColor, s.Active)
	}

	// 第一轮走棋（真实坐标：红炮一平二、黑炮8平5）
	a.OnMove(engine.MoveInfo{MatchID: mid, Seat: 0, X1: 1, Y1: 2, X2: 4, Y2: 2, NextSeat: 1})
	a.OnMove(engine.MoveInfo{MatchID: mid, Seat: 1, X1: 7, Y1: 7, X2: 4, Y2: 7, NextSeat: 0})

	// —— 第一轮结束：对方求和被拒 → 对方认输 → 结算（真实报文顺序）——
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesspeace_ack_msg":{"seat":1,"result":0,"text":""}}}`, a, nil) // 求和请求（不结束）
	if s := a.Snapshot(); !s.Active {
		t.Fatalf("求和请求不应结束对局")
	}
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chessrespondpeace_ack_msg":{"seat":1,"result":0,"text":"","operate":0,"over":true}}}`, a, nil) // 和棋流程结束（不结束对局）
	if s := a.Snapshot(); !s.Active {
		t.Fatalf("和棋流程结束 over=true 不应结束对局（真实日志：之后对局继续）")
	}
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssurrender_ack_msg":{"seat":1,"result":1}}}`, a, nil) // 对方认输 → 我胜
	s := a.Snapshot()
	if s.Active || s.ResultType != engine.ResultWin {
		t.Fatalf("认输后应我胜结束: active=%v result=%q type=%d", s.Active, s.Result, s.ResultType)
	}
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chessrespondresultex_ack_msg":{"lossseat":1,"type":2,"desc":""}}}`, a, nil) // 结算报文（去重，不应改变结果）
	if s2 := a.Snapshot(); s2.ResultType != engine.ResultWin || s2.Result != "你获胜 · 对方认输" {
		t.Fatalf("结算报文后结果被改变: %q type=%d", s2.Result, s2.ResultType)
	}

	// —— 第二轮（16强）开始：仅 enterround + layoutbegin + setcolor，无 entermatch ——
	detectGameEvents(`{"match_ack_msg":{"matchid":361653997,"enterround_ack_msg":{"seatorder":1}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesslayoutbegin_ack_msg":{}}}`, a, nil)
	detectGameEvents(`{"chess_ack_msg":{"matchid":361653997,"chesssetcolor_ack_msg":{"redseat":0}}}`, a, nil)

	s = a.Snapshot()
	if !s.Active {
		t.Fatalf("第二轮应恢复对局中状态")
	}
	if s.MySeat != 1 || s.MyColor != 0 {
		t.Fatalf("第二轮席位错误: seat=%d color=%d（期望 1/黑）", s.MySeat, s.MyColor)
	}
	if s.Result != "" || s.ResultType != engine.ResultNone {
		t.Fatalf("第二轮结果未清空: %q type=%d", s.Result, s.ResultType)
	}
	if len(s.History) != 0 || s.Cells[0][4] != "K" || s.Cells[9][4] != "k" {
		t.Fatalf("第二轮棋盘未重置: history=%d K=%q k=%q", len(s.History), s.Cells[0][4], s.Cells[9][4])
	}

	// 第二轮继续走棋正常累积（红炮一平二 → 我黑炮8平5）
	a.OnMove(engine.MoveInfo{MatchID: mid, Seat: 0, X1: 1, Y1: 2, X2: 4, Y2: 2, NextSeat: 1})
	a.OnMove(engine.MoveInfo{MatchID: mid, Seat: 1, X1: 7, Y1: 7, X2: 4, Y2: 7, NextSeat: 0})
	if n := len(a.Snapshot().History); n != 2 {
		t.Fatalf("第二轮走棋 history = %d, 期望 2", n)
	}
}
