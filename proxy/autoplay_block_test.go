package proxy

import "testing"

// TestShouldBlockManualOnlyWhenPending 托管只有在"确有一手棋排队待注入"时才拦手动走棋。
// 回归：以前只看 enabled，托管开着但推荐被丢弃/尚未算出时也拦，
// 用户手动走棋被静默吞掉，客户端等不到 ack 棋盘锁死（日志 17:51:39 那次的死局）。
func TestShouldBlockManualOnlyWhenPending(t *testing.T) {
	cases := []struct {
		name    string
		enabled bool
		paused  bool
		pending int
		want    bool
	}{
		{"托管关闭", false, false, 0, false},
		{"托管开启但无待注入（关键修复点）", true, false, 0, false},
		{"托管开启且有待注入", true, false, 1, true},
		{"轮间暂停（即使有待注入也不拦）", true, true, 1, false},
	}
	for _, c := range cases {
		ap := &AutoPlay{enabled: c.enabled, paused: c.paused, pending: c.pending}
		if got := ap.ShouldBlockManual(); got != c.want {
			t.Errorf("%s: 期望 %v，实际 %v", c.name, c.want, got)
		}
	}
}

// TestPendingCounter 在途计数必须能正确归零，否则会导致永久拦截
func TestPendingCounter(t *testing.T) {
	ap := &AutoPlay{}
	ap.pending = 2
	ap.decPending()
	ap.decPending()
	ap.decPending() // 多减一次不应变负数
	if ap.pending != 0 {
		t.Errorf("pending 应归零，实际 %d", ap.pending)
	}
	if ap.ShouldBlockManual() {
		t.Errorf("pending=0 且未开启时不应拦截")
	}
}
