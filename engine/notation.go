package engine

import "fmt"

// ChineseMoveNotation 将一步棋转为中文记谱（阿拉伯数字版）。
//
// 参数：
//
//	piece:      起点棋子字符（FEN 风格，如 'R'/'n'，0 视为无效返回 "?"）
//	fromX..toY: 内部坐标（x: 0..8 列，y: 0..9 行，红方底 y=0）
//	moverIsRed: 走棋方是否为红方
//	capture:    是否吃子
//
// 规则（中谱标准，按走棋方视角计算）：
//
//	列号：红方 9..1 从右到左，黑方 1..9 从左到右
//	行号：双方均以自己底线为 1
//	同一横排（fromY==toY）：<起点列>平<终点列>
//	跨行（fromY!=toY，含斜线走法的马/相/仕）：进<目标行> / 退<目标行>
//	吃子：末尾追加「吃」
//
// 示例：红马 (7,0)->(6,2) => "马2进3"；红炮 (7,2)->(4,2) => "炮2平5"；
//
//	黑炮 (1,7)->(1,5) => "炮2进5吃"
func ChineseMoveNotation(piece byte, fromX, fromY, toX, toY int, moverIsRed, capture bool) string {
	name := pieceCharName(piece)
	if name == "?" {
		return "?"
	}

	// 列号：内部 x=0..8 → 走棋方视角 1..9
	fromCol := fromX + 1
	toCol := toX + 1
	if moverIsRed {
		// 红方视角：右=内部 x=8 → 列 1
		fromCol = 9 - fromX
		toCol = 9 - toX
	}

	var s string
	if fromY == toY {
		// 同一横排：平
		s = fmt.Sprintf("%s%d平%d", name, fromCol, toCol)
	} else {
		// 跨行：进/退，数字为目标行（双方均以自己底线为 1）
		destRow := toY + 1
		if !moverIsRed {
			// 黑方视角：内部 y=9（黑底）→ 行 1
			destRow = 10 - toY
		}
		action := "进"
		if moverIsRed {
			// 红方前进 = y 增大（朝向黑方）
			if toY < fromY {
				action = "退"
			}
		} else {
			// 黑方前进 = y 减小（朝向红方）
			if toY > fromY {
				action = "退"
			}
		}
		s = fmt.Sprintf("%s%d%s%d", name, fromCol, action, destRow)
	}

	if capture {
		s += "吃"
	}
	return s
}

// pieceCharName 返回棋子的单字中文名（不带颜色前缀）。
// 遵循中谱用字：红方 帅仕相马车炮兵，黑方 将士象马车炮卒。
// 与 PieceName 不同：PieceName 返回带色的"红马/黑马"，这里用于记谱只需单字。
func pieceCharName(p byte) string {
	switch p {
	case 'K':
		return "帅"
	case 'A':
		return "仕"
	case 'B':
		return "相"
	case 'N':
		return "马"
	case 'R':
		return "车"
	case 'C':
		return "炮"
	case 'P':
		return "兵"
	case 'k':
		return "将"
	case 'a':
		return "士"
	case 'b':
		return "象"
	case 'n':
		return "马"
	case 'r':
		return "车"
	case 'c':
		return "炮"
	case 'p':
		return "卒"
	}
	return "?"
}
