package engine

import (
	"testing"
	"time"
)

// TestEffectiveMovetime 校验按对局档位自适应思考时长（防止快棋超时判负）
func TestEffectiveMovetime(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{"超快", 500},
		{"快棋场", 800},
		{"5分钟场", 900},
		{"10分钟场", 1600},
		{"15分钟场", 2500},
		{"未知对局", 3000}, // 无档位信息时保留上限
	}
	for _, c := range cases {
		a := &Advisor{movetimeMs: 3000, matchName: c.name}
		if got := a.effectiveMovetimeLocked(); got != c.want {
		t.Errorf("%s: 期望 %dms，实际 %dms", c.name, c.want, got)
		}
	}
}

// TestEffectiveMovetimeUrgent 本回合已经拖久了，必须进一步压缩思考时间
func TestEffectiveMovetimeUrgent(t *testing.T) {
	a := &Advisor{movetimeMs: 3000, matchName: "15分钟场"}
	a.turnStart = time.Now().Add(-3 * time.Second)
	if got := a.effectiveMovetimeLocked(); got != 900 {
		t.Errorf("本回合已过 3s：期望降到 900ms，实际 %dms", got)
	}

	a.turnStart = time.Now().Add(-5 * time.Second)
	if got := a.effectiveMovetimeLocked(); got != 400 {
		t.Errorf("本回合已过 5s：期望降到 400ms，实际 %dms", got)
	}
}

// TestEffectiveMovetimeCappedByFlag 档位预算不得超过用户设置的 -movetime
func TestEffectiveMovetimeCappedByFlag(t *testing.T) {
	a := &Advisor{movetimeMs: 600, matchName: "15分钟场"}
	if got := a.effectiveMovetimeLocked(); got != 600 {
		t.Errorf("上限 600ms 时应遵守，实际 %dms", got)
	}
}

// TestBookLookup 开局库命中与未命中
func TestBookLookup(t *testing.T) {
	b := &Book{
		Meta: BookMeta{MaxPly: 6},
		Lines: map[string][]string{
			"":            {"h2e2", "h0g2"},
			"h2e2":        {"h9g7", "b9c7"},
			"h2e2 b9c7":   {"h0g2", "b0c2"},
		},
	}
	if got := b.Lookup(""); len(got) != 2 || got[0] != "h2e2" {
		t.Errorf("开局第一步命中异常: %v", got)
	}
	if got := b.Lookup("h2e2 b9c7"); len(got) != 2 || got[0] != "h0g2" {
		t.Errorf("两回合后命中异常: %v", got)
	}
	if got := b.Lookup("h2e2 h9g7 c3c4"); got != nil {
		t.Errorf("库里没有的局面应返回 nil，实际 %v", got)
	}
	// 空库 / nil 库应安全
	var nilBook *Book
	if got := nilBook.Lookup("h2e2"); got != nil {
		t.Errorf("nil 库应返回 nil，实际 %v", got)
	}
}
