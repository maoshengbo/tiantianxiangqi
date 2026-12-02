package engine

import (
	"strings"
	"testing"
)

// TestBoardUndo 验证 Board 撤销能力：移动、吃子、走子方、步数都能恢复
func TestBoardUndo(t *testing.T) {
	b := InitStandard()

	// 红炮二平五 (7,2)->(4,2)
	b.ApplyMove(7, 2, 4, 2)
	if b.SideRed || b.Move != 1 {
		t.Fatalf("应用后 SideRed=%v Move=%d, 期望 false/1", b.SideRed, b.Move)
	}
	// 黑卒吃红兵？黑卒 (0,6) 不能吃 (0,3)。直接用黑马吃红兵构造吃子：黑马 (7,9)->(2,8)? 不合法。
	// 直接构造吃子：黑炮 (1,7) 吃红兵 (1,3) 不合法。为测试吃子恢复，用任意格：黑马 (7,9) 吃 (4,2) 上的红炮
	b.ApplyMove(7, 9, 4, 2) // 黑马吃红炮（无校验，仅测试 undo 恢复）
	if got := b.PieceAt(4, 2); got != 'n' {
		t.Fatalf("吃子后 (4,2) = %q, 期望 'n'", got)
	}

	// 撤销黑马吃子
	if !b.UndoMove() {
		t.Fatal("UndoMove 返回 false")
	}
	if got := b.PieceAt(4, 2); got != 'C' {
		t.Fatalf("撤销后 (4,2) = %q, 期望 'C'（红炮应恢复）", got)
	}
	if got := b.PieceAt(7, 9); got != 'n' {
		t.Fatalf("撤销后 (7,9) = %q, 期望 'n'（黑马应回原位）", got)
	}
	if b.SideRed || b.Move != 1 {
		t.Fatalf("撤销后 SideRed=%v Move=%d, 期望 false/1（回到红炮走完、该黑走）", b.SideRed, b.Move)
	}

	// 再撤销红炮二平五
	if !b.UndoMove() {
		t.Fatal("第二次 UndoMove 返回 false")
	}
	if got := b.PieceAt(7, 2); got != 'C' {
		t.Fatalf("再次撤销后 (7,2) = %q, 期望 'C'", got)
	}
	if got := b.PieceAt(4, 2); got != 0 {
		t.Fatalf("再次撤销后 (4,2) = %q, 期望空", got)
	}
	if b.UndoMove() {
		t.Fatal("空棋盘上 UndoMove 应返回 false")
	}
}

// newSelfHealTestAdvisor 构造 mySeat=1(红)、redSeat=1 的 Advisor，engine 为 nil 且 thinking=true，
// 使 OnMove 走到推荐检查处即返回，避免调用空引擎。
func newSelfHealTestAdvisor(t *testing.T) *Advisor {
	t.Helper()
	a := NewAdvisor(nil, 1, 10)
	a.SetRedSeat(1)
	a.SetMySeatOrder(1)
	a.mu.Lock()
	a.thinking = true
	a.mu.Unlock()
	return a
}

func fenSideRed(fen string) bool {
	fields := strings.Fields(fen)
	if len(fields) < 2 {
		return false
	}
	return fields[1] == "w"
}

func TestOnGameStartClearsFixedColor(t *testing.T) {
	a := NewAdvisor(nil, -1, 10)
	a.SetMyColor(1)
	a.OnGameStart(1, "天天象棋(腾讯版)")
	if got := a.MyColor(); got != -1 {
		t.Fatalf("新局仍保留上一局颜色: %d", got)
	}
}

// TestAdvisorSelfHeal_OpponentUndo 主场景：对方走一步后悔棋，再换一步重走。
// 自愈应回退对方被撤销的那步，棋盘/历史/轮走方与真实局面一致。
func TestAdvisorSelfHeal_OpponentUndo(t *testing.T) {
	a := newSelfHealTestAdvisor(t)

	// 步1：红炮二平五 h2e2
	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	// 步2：黑马8进7 h9g7
	a.OnMove(MoveInfo{MatchID: 1, Seat: 0, X1: 7, Y1: 9, X2: 6, Y2: 7, NextSeat: 1})
	// 步3：黑悔棋（JJ助手无感知）后重走车9进2 i9i7
	a.OnMove(MoveInfo{MatchID: 1, Seat: 0, X1: 8, Y1: 9, X2: 8, Y2: 7, NextSeat: 1})

	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.history) != 2 {
		t.Fatalf("history 长度 = %d, 期望 2（被悔的步2 应被回退）", len(a.history))
	}
	if a.history[0].UCI != "h2e2" || a.history[1].UCI != "i9i7" {
		t.Fatalf("history UCI 错误: %+v", a.history)
	}
	// 黑马应回到原位 (7,9)，黑车应在 (8,7)
	if got := a.board.PieceAt(7, 9); got != 'n' {
		t.Fatalf("黑马应在 (7,9) 原位, got %q", got)
	}
	if got := a.board.PieceAt(8, 7); got != 'r' {
		t.Fatalf("黑车应在 (8,7), got %q", got)
	}
	// 轮到红方（给红方/我方推荐），FEN 走子方应为 w
	if !a.board.SideRed {
		t.Fatal("SideRed 应为 true（轮到红方）")
	}
	if !fenSideRed(a.board.ToFEN()) {
		t.Fatalf("FEN 走子方应为 w, got %s", a.board.ToFEN())
	}
}

// TestAdvisorSelfHeal_MyUndo 我方走一步后立刻悔棋重走：自愈应撤销我悔掉的那步
func TestAdvisorSelfHeal_MyUndo(t *testing.T) {
	a := newSelfHealTestAdvisor(t)

	// 步1：红炮二平五 h2e2
	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	// 步2：红悔棋（无感知）后改走炮八平五 b2e2
	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 1, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})

	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.history) != 1 {
		t.Fatalf("history 长度 = %d, 期望 1", len(a.history))
	}
	if a.history[0].UCI != "b2e2" {
		t.Fatalf("history UCI = %s, 期望 b2e2", a.history[0].UCI)
	}
	if got := a.board.PieceAt(7, 2); got != 'C' {
		t.Fatalf("红炮应回到 (7,2)（悔掉的炮二平五被撤销）, got %q", got)
	}
	if got := a.board.PieceAt(1, 2); got != 0 {
		t.Fatalf("(1,2) 应为空（炮八已离开）, got %q", got)
	}
	if a.board.SideRed {
		t.Fatal("SideRed 应为 false（红走完轮到黑）")
	}
}

// TestAdvisorNormalFlow_NoSelfHeal 正常交替走棋不应触发自愈
func TestAdvisorNormalFlow_NoSelfHeal(t *testing.T) {
	a := newSelfHealTestAdvisor(t)

	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	a.OnMove(MoveInfo{MatchID: 1, Seat: 0, X1: 7, Y1: 9, X2: 6, Y2: 7, NextSeat: 1})

	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.history) != 2 {
		t.Fatalf("正常对局 history 长度 = %d, 期望 2", len(a.history))
	}
	if got := a.board.PieceAt(6, 7); got != 'n' {
		t.Fatalf("黑马应在 (6,7), got %q", got)
	}
	if !a.board.SideRed {
		t.Fatal("SideRed 应为 true（黑走完轮到红）")
	}
}

// TestAdvisorOnUndo_OpponentRegret 复现真实抓包场景（logs/ws_2026-08-27.jsonl）：
// 红炮二平五 → 黑炮 (1,7)->(4,7) → 红帅进一 (4,0)->(4,1) → 黑悔棋生效
// （撤销黑炮+红帅共 2 步，回到黑走棋前）→ 黑重走马 (1,9)->(2,7)。
// 回退后棋盘与真实局面一致，轮到红（我方）。
func TestAdvisorOnUndo_OpponentRegret(t *testing.T) {
	a := newSelfHealTestAdvisor(t)

	// 步1：红炮二平五 h2e2（seat 1 = 红，redSeat=1）
	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	// 步2：黑炮 b7e7（seat 0 = 黑）
	a.OnMove(MoveInfo{MatchID: 1, Seat: 0, X1: 1, Y1: 7, X2: 4, Y2: 7, NextSeat: 1})
	// 步3：红帅进一 e0e1（seat 1 = 红）
	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 4, Y1: 0, X2: 4, Y2: 1, NextSeat: 0})
	// 黑发起悔棋（seat 0 = 黑），服务器确认生效
	a.OnUndo(0, "对方同意悔棋")

	a.mu.Lock()
	if len(a.history) != 1 {
		t.Fatalf("悔棋后 history 长度 = %d, 期望 1（黑炮+红帅应被撤销）", len(a.history))
	}
	if a.history[0].UCI != "h2e2" {
		t.Fatalf("history[0] = %s, 期望 h2e2", a.history[0].UCI)
	}
	// 被撤销的黑炮应回原位 (1,7)，红帅应回原位 (4,0)
	if got := a.board.PieceAt(1, 7); got != 'c' {
		t.Fatalf("黑炮应回 (1,7), got %q", got)
	}
	if got := a.board.PieceAt(4, 0); got != 'K' {
		t.Fatalf("红帅应回 (4,0), got %q", got)
	}
	if got := a.board.PieceAt(4, 1); got != 0 {
		t.Fatalf("(4,1) 应为空, got %q", got)
	}
	// 悔棋撤销到"黑走棋前"，轮到黑走
	if a.board.SideRed {
		t.Fatal("悔棋后 SideRed 应为 false（轮到黑）")
	}
	a.mu.Unlock()

	// 黑重走马 b9c7（seat 0）
	a.OnMove(MoveInfo{MatchID: 1, Seat: 0, X1: 1, Y1: 9, X2: 2, Y2: 7, NextSeat: 1})

	a.mu.Lock()
	if len(a.history) != 2 {
		t.Fatalf("重走后 history 长度 = %d, 期望 2", len(a.history))
	}
	if a.history[1].UCI != "b9c7" {
		t.Fatalf("history[1] = %s, 期望 b9c7", a.history[1].UCI)
	}
	if !a.board.SideRed {
		t.Fatal("重走后 SideRed 应为 true（黑走完轮到红/我方）")
	}
	a.mu.Unlock()
}

// TestAdvisorOnUndo_MyRegret 我方发起悔棋：撤销我方最后一步及其后的棋步（回到我方走棋前）
func TestAdvisorOnUndo_MyRegret(t *testing.T) {
	a := newSelfHealTestAdvisor(t)

	// 红炮二平五 → 黑马8进7 → 我方（红 seat=1）悔棋
	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	a.OnMove(MoveInfo{MatchID: 1, Seat: 0, X1: 7, Y1: 9, X2: 6, Y2: 7, NextSeat: 1})
	// 悔棋撤销到红走棋前：黑马 + 红炮 都被撤销，回到开局
	a.OnUndo(1, "悔棋已生效")

	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.history) != 0 {
		t.Fatalf("悔棋后 history 长度 = %d, 期望 0（回到开局）", len(a.history))
	}
	if got := a.board.PieceAt(7, 2); got != 'C' {
		t.Fatalf("红炮应回 (7,2), got %q", got)
	}
	if got := a.board.PieceAt(6, 7); got != 0 {
		t.Fatalf("(6,7) 应为空（黑马被撤销）, got %q", got)
	}
	if !a.board.SideRed {
		t.Fatal("回到开局后 SideRed 应为 true（红先）")
	}
}

// TestAdvisorOnUndo_NoHistoryOfSeat 请求方从未走棋时，悔棋不应撤销任何棋步
func TestAdvisorOnUndo_NoHistoryOfSeat(t *testing.T) {
	a := newSelfHealTestAdvisor(t)

	a.OnMove(MoveInfo{MatchID: 1, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	// 观战/异常情况：seat 2（从未走过）请求悔棋 → 不应撤销
	a.OnUndo(2, "异常悔棋请求")

	a.mu.Lock()
	defer a.mu.Unlock()

	if len(a.history) != 1 {
		t.Fatalf("无该席位棋步时不应回退, history 长度 = %d, 期望 1", len(a.history))
	}
	if got := a.board.PieceAt(4, 2); got != 'C' {
		t.Fatalf("红炮应保留在 (4,2), got %q", got)
	}
}
