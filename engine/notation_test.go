package engine

import "testing"

// TestChineseMoveNotation 验证中文记谱（阿拉伯数字版）：
// 覆盖红/黑视角列号行号转换、进/退/平三种动作、吃子标记、不同棋子用字。
func TestChineseMoveNotation(t *testing.T) {
	cases := []struct {
		name       string
		piece      byte
		fromX, fromY, toX, toY int
		moverIsRed bool
		capture    bool
		want       string
	}{
		// —— 开局名谱（红先）——
		{"红马二进三", 'N', 7, 0, 6, 2, true, false, "马2进3"},
		{"黑马2进3(对称)", 'n', 1, 9, 2, 7, false, false, "马2进3"},
		{"红炮二平五", 'C', 7, 2, 4, 2, true, false, "炮2平5"},

		// —— 横向平 ——
		{"红车八平二", 'R', 1, 1, 7, 1, true, false, "车8平2"},
		{"黑车1平9", 'r', 0, 9, 8, 9, false, false, "车1平9"},
		{"红马2平5", 'N', 7, 2, 4, 2, true, false, "马2平5"},
		{"黑马5平8", 'n', 4, 2, 7, 2, false, false, "马5平8"},

		// —— 纵向进/退（目标行语义）——
		{"红马八进六", 'N', 1, 2, 1, 5, true, false, "马8进6"},
		{"红马八退一", 'N', 1, 2, 1, 0, true, false, "马8退1"},
		{"黑炮2进5", 'c', 1, 7, 1, 5, false, false, "炮2进5"},
		{"黑马5退5", 'n', 4, 2, 4, 5, false, false, "马5退5"},
		{"红兵九进五", 'P', 0, 3, 0, 4, true, false, "兵9进5"},
		{"黑卒1进5", 'p', 0, 6, 0, 5, false, false, "卒1进5"},

		// —— 帅/将、相/象、仕/士 用字 ——
		{"红帅五进二", 'K', 4, 0, 4, 1, true, false, "帅5进2"},
		{"黑将5进2", 'k', 4, 9, 4, 8, false, false, "将5进2"},
		{"红相七进三", 'B', 2, 0, 4, 2, true, false, "相7进3"},
		{"黑象7进3", 'b', 6, 9, 4, 7, false, false, "象7进3"},
		{"红仕六进二", 'A', 3, 0, 4, 1, true, false, "仕6进2"},
		{"黑士6进2", 'a', 5, 9, 4, 8, false, false, "士6进2"},

		// —— 吃子标记 ——
		{"红炮二平五吃", 'C', 7, 2, 4, 2, true, true, "炮2平5吃"},
		{"黑马2进3吃", 'n', 1, 9, 2, 7, false, true, "马2进3吃"},

		// —— 边界：无效棋子 ——
		{"空位棋子", 0, 0, 0, 1, 0, true, false, "?"},
		{"未知棋子", 'X', 0, 0, 1, 0, true, false, "?"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ChineseMoveNotation(c.piece, c.fromX, c.fromY, c.toX, c.toY, c.moverIsRed, c.capture)
			if got != c.want {
				t.Errorf("ChineseMoveNotation(%c, %d,%d->%d,%d, red=%v, cap=%v) = %q, want %q",
					c.piece, c.fromX, c.fromY, c.toX, c.toY, c.moverIsRed, c.capture, got, c.want)
			}
		})
	}
}

// TestChineseMoveNotationSymmetry 验证红黑对称性：
// 同一内部位移，红走/黑走应得到各自视角下语义一致的记谱（列号、目标行各自从底线算起）。
func TestChineseMoveNotationSymmetry(t *testing.T) {
	// 红马 (7,0)->(6,2) 与黑马 (1,9)->(2,7) 是棋盘上下对称的同一着法，记谱应当一致。
	if got := ChineseMoveNotation('N', 7, 0, 6, 2, true, false); got != "马2进3" {
		t.Fatalf("红方对称失败: %s", got)
	}
	if got := ChineseMoveNotation('n', 1, 9, 2, 7, false, false); got != "马2进3" {
		t.Fatalf("黑方对称失败: %s", got)
	}
	// 红炮 (7,2)->(4,2) 与黑炮 (1,7)->(4,7) 对称：炮二平五 / 炮2平5。
	if got := ChineseMoveNotation('C', 7, 2, 4, 2, true, false); got != "炮2平5" {
		t.Fatalf("红方对称失败: %s", got)
	}
	if got := ChineseMoveNotation('c', 1, 7, 4, 7, false, false); got != "炮2平5" {
		t.Fatalf("黑方对称失败: %s", got)
	}
}
