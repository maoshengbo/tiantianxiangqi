package qqproto

import (
	"strconv"
	"strings"
)

// 棋子序号 → FEN 字符。
// 实测（回放首手为红方、且用了序号 9）证明序号颜色是绝对的：
//
//	序号 0..15 恒为红方（大写），16..31 恒为黑方（小写）。
//
// 棋盘/走棋坐标按固定的 180° 旋转转成引擎坐标（红方底=0）。
var (
	blackTypes = [16]byte{'k', 'a', 'a', 'b', 'b', 'n', 'n', 'r', 'r', 'c', 'c', 'p', 'p', 'p', 'p', 'p'}
	redTypes   = [16]byte{'K', 'A', 'A', 'B', 'B', 'N', 'N', 'R', 'R', 'C', 'C', 'P', 'P', 'P', 'P', 'P'}
)

// PieceChar 把协议棋子序号转成棋盘字符（0 表示空/非法）。
//
// 实测（真实对局逐步反推）：序号 0..15 为黑方、16..31 为红方，
// 且红方位于协议低行(y=1..4)、黑方位于协议高行(y=7..10)。
func PieceChar(idx int) byte {
	if idx < 0 || idx > 31 {
		return 0
	}
	if idx < 16 {
		return blackTypes[idx] // 0..15 黑
	}
	return redTypes[idx-16] // 16..31 红
}

// Board 中国象棋棋盘，坐标与 engine.Board 一致：
// x=0..8（红方左→右），y=0..9（红方底=0，黑方底=9）。
type Board struct {
	Piece [10][9]byte // FEN 字符（兼容保留，渲染以 Index 为准）
	Index [10][9]int  // 协议棋子序号 0..31，-1 为空格（按协议 x-1/y-1 存放）

	// RedLow 本局红方序号是否在 0..15（否则 16..31）。
	// RedAtLow 本局红方是否位于协议低行（决定渲染时是否需要整体 180° 校正）。
	// 二者均由 Session 在首手棋解析后设置，使日志 FEN 的朝向与棋色随对局自适应。
	RedLow   bool
	RedAtLow bool
}

// NewBoard 返回空棋盘
func NewBoard() *Board {
	b := &Board{RedAtLow: true}
	for y := 0; y < 10; y++ {
		for x := 0; x < 9; x++ {
			b.Index[y][x] = -1
		}
	}
	return b
}

// charFor 按本局红方序号区间，把协议序号转成大小写正确的 FEN 字符。
func charFor(serial int, redLow bool) byte {
	if serial < 0 || serial > 31 {
		return 0
	}
	isRed := (serial < 16) == redLow
	if isRed {
		return redTypes[serial%16]
	}
	return blackTypes[serial%16]
}

// SetFromGrid 用开局推送的 11x12 网格重建棋盘。
// 网格下标是 [x][y]（协议坐标 1..9 / 1..10，32 表示空格）。
//
// 实测：红方（序号 16..31）位于协议 y=1..4（低行），黑方（0..15）在 y=7..10；
// 红方在低频行，直接平移 (x,y)→(x-1,y-1) 即可落到引擎底部（红底=0），
// 与真实对局的每步起点/落点完全吻合（不做镜像）。
func (b *Board) SetFromGrid(grid [11][12]int32) {
	for x := 1; x <= 9; x++ {
		for y := 1; y <= 10; y++ {
			ex, ey := x-1, y-1
			v := int(grid[x][y])
			if v < 0 || v > 31 {
				b.Piece[ey][ex] = 0
				b.Index[ey][ex] = -1
				continue
			}
			b.Piece[ey][ex] = PieceChar(v)
			b.Index[ey][ex] = v
		}
	}
}

// Apply 把一步棋应用到棋盘（协议坐标 1..9 / 1..10，内部平移 (x-1,y-1)）。
// 返回起点棋子序号；起点为空时返回 -1。
func (b *Board) Apply(x1, y1, x2, y2 int) int {
	if x1 < 1 || x1 > 9 || y1 < 1 || y1 > 10 || x2 < 1 || x2 > 9 || y2 < 1 || y2 > 10 {
		return -1
	}
	ex1, ey1 := x1-1, y1-1
	ex2, ey2 := x2-1, y2-1
	from := b.Index[ey1][ex1]
	if from < 0 {
		return -1
	}
	b.Piece[ey2][ex2] = b.Piece[ey1][ex1]
	b.Index[ey2][ex2] = from
	b.Piece[ey1][ex1] = 0
	b.Index[ey1][ex1] = -1
	return from
}

// FEN 生成 FEN（sideRed 为当前轮走方）
func (b *Board) FEN(sideRed bool) string {
	var sb strings.Builder
	for y := 9; y >= 0; y-- {
		empty := 0
		for x := 0; x < 9; x++ {
			// 以标准朝向（红方底=0）输出：红方在协议低行时直接取；否则整体 180° 校正。
			rx, ry := x, y
			if !b.RedAtLow {
				rx, ry = 8-x, 9-y
			}
			c := charFor(b.Index[ry][rx], b.RedLow)
			if c == 0 {
				empty++
				continue
			}
			if empty > 0 {
				sb.WriteString(strconv.Itoa(empty))
				empty = 0
			}
			sb.WriteByte(c)
		}
		if empty > 0 {
			sb.WriteString(strconv.Itoa(empty))
		}
		if y > 0 {
			sb.WriteByte('/')
		}
	}
	sb.WriteByte(' ')
	if sideRed {
		sb.WriteByte('w')
	} else {
		sb.WriteByte('b')
	}
	sb.WriteString(" - - 0 1")
	return sb.String()
}

// Placement 只返回 FEN 的棋子摆放部分（测试/日志用）
func (b *Board) Placement() string {
	f := b.FEN(true)
	if i := strings.IndexByte(f, ' '); i >= 0 {
		return f[:i]
	}
	return f
}
