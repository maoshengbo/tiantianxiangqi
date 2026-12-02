package platform

import (
	"chessmaster/engine"
	"testing"
	"unicode"
)

// TestReplayTTBoardMirror 用实抓样本做"棋盘镜像"验证：
// 从标准开局开始，按服务器 ack 的先后顺序把 46 手全部落盘，断言
//  1. 每步起点都有子（不能落空）；
//  2. 起点棋子的颜色与报文 seat 一致（红方 seat 由首手自动推断）；
//  3. 走完后棋盘上棋子数量 = 32 - 被吃数，且红黑双方都不能出现"将帅消失"以外的荒唐结果。
// 这是"数据源能替代截图识别"的核心证据：只要这套通过，局面就不再依赖 OCR。
func TestReplayTTBoardMirror(t *testing.T) {
	recs := loadSamples(t)

	board := engine.InitStandard()
	moves := make([]Move, 0, len(recs))
	for _, r := range recs {
		mv, ok, err := ParseMoveJSON([]byte(r.RawJSON))
		if err != nil || !ok || !mv.IsAck {
			t.Fatalf("样本解析失败: err=%v ok=%v ack=%v", err, ok, mv.IsAck)
		}
		moves = append(moves, mv)
	}

	// 首手起点 (7,0) 是红方右马 → seat 0 即红方
	first := moves[0]
	p0 := board.PieceAt(first.BeginX, first.BeginY)
	if p0 == 0 {
		t.Fatalf("首手起点为空: %s", first)
	}
	redSeat := first.Seat
	if !unicode.IsUpper(rune(p0)) {
		redSeat = 1 - first.Seat
	}

	captures := 0
	for i, m := range moves {
		piece := board.PieceAt(m.BeginX, m.BeginY)
		if piece == 0 {
			t.Fatalf("第 %d 手起点 (%d,%d) 是空的，棋盘镜像与报文不一致: %s\n当前棋盘:\n%s",
				i+1, m.BeginX, m.BeginY, m, board.String())
		}
		isRedPiece := unicode.IsUpper(rune(piece))
		expectRed := m.Seat == redSeat
		if isRedPiece != expectRed {
			t.Fatalf("第 %d 手走错颜色的子: seat=%d 期望%s，实际起点是 %q\n%s",
				i+1, m.Seat, colorName(expectRed), piece, board.String())
		}
		if board.PieceAt(m.EndX, m.EndY) != 0 {
			captures++
			if m.MoveType != 1 && m.MoveType != 3 {
				t.Logf("第 %d 手终点有子但 movetype=%d（可能是将军/特殊标记）: %s", i+1, m.MoveType, m)
			}
		}
		board.ApplyMove(m.BeginX, m.BeginY, m.EndX, m.EndY)
	}

	// 统计剩余棋子
	red, black := 0, 0
	for y := 0; y < 10; y++ {
		for x := 0; x < 9; x++ {
			c := board.Cells[y][x]
			if c == 0 {
				continue
			}
			if unicode.IsUpper(rune(c)) {
				red++
			} else {
				black++
			}
		}
	}
	if red+black != 32-captures {
		t.Fatalf("棋子总数不符：剩余 %d（红 %d / 黑 %d），按吃子数应为 %d",
			red+black, red, black, 32-captures)
	}
	if board.PieceAt(4, 0) == 0 && board.PieceAt(4, 0) != 'K' {
		t.Logf("注意：红帅已不在 (4,0)（被将死或已移动），需人工确认终局是否正常")
	}
	t.Logf("镜像回放成功：%d 手，吃子 %d 次，剩余红 %d 黑 %d，redSeat=%d", len(moves), captures, red, black, redSeat)
	t.Logf("\n%s", board.String())
}

func colorName(red bool) string {
	if red {
		return "红方"
	}
	return "黑方"
}
