package engine

import (
	"path/filepath"
	"testing"
	"time"
)

// TestAutoPlayAdvisorChain 用真实 Pikafish 引擎复现 2026-08-27 02:54 对局的完整报文序列，
// 验证"对方走完 → 轮到我 → 引擎推荐 → onRecommend 回调"链路是否打通。
// 该测试用于排查"开启托管后无反应"问题（注入帧数为 0 的断点定位）。
func TestAutoPlayAdvisorChain(t *testing.T) {
	exe := filepath.Join("..", "pikafish", "pikafish-avx2.exe")
	eng, err := Start(Options{ExePath: exe, Threads: 2, Hash: 64})
	if err != nil {
		t.Skipf("引擎无法启动，跳过: %v", err)
	}
	defer eng.Stop()

	advisor := NewAdvisor(eng, -1, 150) // 150ms 思考，加速测试

	// 订阅 onRecommend
	recCh := make(chan string, 1)
	advisor.SetOnRecommend(func(uci string, x1, y1, x2, y2 int) {
		recCh <- uci
	})

	// 复现真实对局（matchid=370564822）：
	// 02:54:21 enterround_ack seatorder=1 → 我方席位=1
	// 02:54:23 setcolor_ack redseat=1 → 红方席位=1（我执红）
	advisor.OnGameStart(370564822, "象棋人机对战")
	advisor.SetMySeatOrder(1)
	advisor.SetRedSeat(1)

	// 02:54:36 红 h2e2 ack（我方已走）
	advisor.OnMove(MoveInfo{MatchID: 370564822, Seat: 1, X1: 7, Y1: 2, X2: 4, Y2: 2, NextSeat: 0})
	// 02:54:39 黑 (7,9)->(6,7) ack，nextseat=1 → 轮到我方
	advisor.OnMove(MoveInfo{MatchID: 370564822, Seat: 0, X1: 7, Y1: 9, X2: 6, Y2: 7, NextSeat: 1})

	if !advisor.IsMyTurn() {
		t.Fatal("IsMyTurn 应为 true（轮到我方）")
	}
	if advisor.MyColor() != 1 {
		t.Fatalf("MyColor = %d, 期望 1（我执红）", advisor.MyColor())
	}

	select {
	case uci := <-recCh:
		t.Logf("✓ onRecommend 触发，推荐: %s", uci)
		snap := advisor.Snapshot()
		if snap.Recommend == nil {
			t.Fatal("Snapshot.Recommend 应为非空")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("✗ onRecommend 未触发 —— advisor 链路断开！")
	}
}

// TestAutoPlayFirstMove 我执红先行（开局无对手 ack），颜色识别后应主动触发推荐
func TestAutoPlayFirstMove(t *testing.T) {
	exe := filepath.Join("..", "pikafish", "pikafish-avx2.exe")
	eng, err := Start(Options{ExePath: exe, Threads: 2, Hash: 64})
	if err != nil {
		t.Skipf("引擎无法启动，跳过: %v", err)
	}
	defer eng.Stop()

	advisor := NewAdvisor(eng, -1, 150)
	recCh := make(chan string, 1)
	advisor.SetOnRecommend(func(uci string, x1, y1, x2, y2 int) {
		recCh <- uci
	})

	advisor.OnGameStart(999, "测试开局")
	advisor.SetMySeatOrder(1) // 我方=seat1
	advisor.SetRedSeat(1)     // 红方=seat1 → 我执红

	select {
	case uci := <-recCh:
		t.Logf("✓ 首手推荐触发: %s", uci)
	case <-time.After(5 * time.Second):
		t.Fatal("✗ 首手推荐未触发（我执红先行）")
	}
}
