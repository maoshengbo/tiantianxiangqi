package engine

import "testing"

// 验证对局结束时 onResult 回调按胜负正确触发一次（音效播报依赖此回调）
func TestOnResultCallback(t *testing.T) {
	cases := []struct {
		name       string
		winnerSeat int
		want       int
	}{
		{"我方获胜", 1, ResultWin},
		{"我方落败", 0, ResultLose},
		{"和棋", -1, ResultDraw},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := NewAdvisor(nil, 1, 10) // 我方席位 1（红）
			got := -99
			calls := 0
			a.SetOnResult(func(rt int) {
				calls++
				got = rt
			})
			a.OnLayoutBegin(9527) // 建立当前对局
			a.OnGameOver(c.winnerSeat, c.name)
			if calls != 1 {
				t.Fatalf("回调次数应为 1，实际 %d", calls)
			}
			if got != c.want {
				t.Fatalf("resultType 应为 %d，实际 %d", c.want, got)
			}
			// 同一局重复结束报文不应再次触发
			a.OnGameOver(c.winnerSeat, c.name)
			if calls != 1 {
				t.Fatalf("重复结束报文造成了重复播报，回调次数 %d", calls)
			}
		})
	}
}
