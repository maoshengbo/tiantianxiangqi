// qipu2book 把 qipu/ 下的实战棋谱统计成开局库候选，并与引擎开局库合并。
//
// 棋谱格式（qipu/books/*.json）：
//
//	{"games":[{"t":"标题","f":"起始FEN","m":["7747","7062",...]}]}
//
// m 里每项是 4 位数字 "x1y1x2y2"，坐标体系为：x=0..8（列）、y=0..9（行，黑方底线为 0）。
// 本程序内部（引擎/FEN/UCI）用的是红方底线 y=0，因此转换时要做 y -> 9-y 的翻转。
// 例："7747" -> 引擎坐标 (7,2)->(4,7-7=2)?? 经校验等价于 UCI h2e2，即「炮二平五」。
//
// 用法：
//
//	go run ./cmd/qipu2book -qipu qipu -base book.json -out book.json -ply 12 -top 3
//
// 生成规则：统计每个前缀局面的后继着法出现次数，按频次取前 N 个；
// 与 -base 指定的引擎库合并时，引擎候选排前面（保证棋力），棋谱候选补在后面（增加变化）。
package main

import (
	"chessmaster/engine"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 标准开局 FEN：只有从标准局面开始的棋谱才能进入开局库
const startFEN = "rnbakabnr/9/1c5c1/p1p1p1p1p/9/9/P1P1P1P1P/1C5C1/9/RNBAKABNR w - - 0 1"

type qipuBook struct {
	Games []qipuGame `json:"games"`
}

type qipuGame struct {
	Title string   `json:"t"`
	FEN   string   `json:"f"`
	Moves []string `json:"m"`
}

func main() {
	qipuDir := flag.String("qipu", "qipu", "棋谱目录（含 books/*.json）")
	basePath := flag.String("base", "book.json", "已存在的引擎开局库（空串表示不带底库）")
	outPath := flag.String("out", "book.json", "输出的开局库文件")
	maxPly := flag.Int("ply", 12, "只收录前多少手（每个前缀都要统计，12 手足够覆盖开局）")
	topN := flag.Int("top", 3, "每个局面最多保留几个棋谱候选")
	maxTotal := flag.Int("maxcand", 4, "每个局面合并后最多保留几个候选")
	flag.Parse()

	// 1. 读取底库（引擎预计算的候选）
	var base *engine.Book
	if *basePath != "" {
		b, err := engine.LoadBook(*basePath)
		if err != nil {
			log.Printf("读取底库失败（将只用棋谱生成）: %v", err)
		} else {
			base = b
			if base != nil {
				fmt.Printf("底库: %d 个局面（%s）\n", base.Size(), *basePath)
			}
		}
	}

	// 2. 遍历棋谱，统计每个前缀的后继着法频次
	counts := map[string]map[string]int{}
	games, skippedFEN, badMove := 0, 0, 0

	files, err := filepath.Glob(filepath.Join(*qipuDir, "books", "*.json"))
	if err != nil {
		log.Fatalf("扫描棋谱目录失败: %v", err)
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			log.Printf("读 %s 失败: %v", f, err)
			continue
		}
		var qb qipuBook
		if err := json.Unmarshal(data, &qb); err != nil {
			log.Printf("解析 %s 失败: %v", f, err)
			continue
		}
		for _, g := range qb.Games {
			// 只收标准开局；残局/让子/自定义局面的棋谱对开局库无意义
			if strings.TrimSpace(g.FEN) != startFEN {
				skippedFEN++
				continue
			}
			ucis, ok := convertGame(g.Moves, *maxPly)
			if !ok {
				badMove++
			}
			if len(ucis) == 0 {
				continue
			}
			games++
			prefix := ""
			for _, u := range ucis {
				m := counts[prefix]
				if m == nil {
					m = map[string]int{}
					counts[prefix] = m
				}
				m[u]++
				if prefix == "" {
					prefix = u
				} else {
					prefix = prefix + " " + u
				}
			}
		}
	}
	fmt.Printf("棋谱: %d 个文件, 采用 %d 局（跳过非标准开局 %d 局, 中途非法着法 %d 局）\n",
		len(files), games, skippedFEN, badMove)
	fmt.Printf("统计: %d 个前缀局面\n", len(counts))

	// 3. 合并：引擎候选在前，棋谱候选按频次补在后面
	lines := map[string][]string{}
	if base != nil {
		for k, v := range base.Lines {
			lines[k] = append([]string{}, v...)
		}
	}
	added, changedLines := 0, 0
	firstSame, qipuOnly, covered := 0, 0, 0
	for prefix, m := range counts {
		qCands := topMoves(m, *topN)
		if len(qCands) == 0 {
			continue
		}
		cur := lines[prefix]
		if len(cur) > 0 && cur[0] == qCands[0] {
			firstSame++
		}
		inCur := map[string]bool{}
		for _, u := range cur {
			inCur[u] = true
		}
		novel := 0
		for _, u := range qCands {
			if !inCur[u] {
				novel++
			}
		}
		if novel == 0 {
			covered++
		} else {
			qipuOnly++
		}
		// 重排策略：引擎首选排第 1（保证棋力），随后插入棋谱热门候选（增加变化），
		// 再补引擎其余候选。这样托管随机取前 3 个候选时，棋谱着法也能被选中。
		var merged []string
		seen := map[string]bool{}
		add := func(u string) {
			if u == "" || seen[u] {
				return
			}
			seen[u] = true
			merged = append(merged, u)
		}
		if len(cur) > 0 {
			add(cur[0])
		}
		for _, u := range qCands {
			add(u)
		}
		for _, u := range cur {
			add(u)
		}
		if *maxTotal > 0 && len(merged) > *maxTotal {
			merged = merged[:*maxTotal]
		}
		if len(merged) == 0 {
			continue
		}
		if len(cur) == 0 {
			added++
		} else if !equalStrings(cur, merged) {
			changedLines++
		}
		lines[prefix] = merged
	}

	// 4. 写出
	book := engine.Book{
		Meta: engine.BookMeta{
			Generated: fmt.Sprintf("qipu merge %s（棋谱 %d 局）", nowDate(), games),
			Movetime:  0,
			PV:        *maxTotal,
			MaxPly:    *maxPly,
		},
		Lines: lines,
	}
	data, err := json.MarshalIndent(book, "", " ")
	if err != nil {
		log.Fatalf("序列化失败: %v", err)
	}
	tmp := *outPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		log.Fatalf("写文件失败: %v", err)
	}
	if err := os.Rename(tmp, *outPath); err != nil {
		log.Fatalf("替换文件失败: %v", err)
	}
	fmt.Printf("覆盖: 棋谱首选与引擎首选一致 %d 个局面, 棋谱候选已全被引擎覆盖 %d 个, 引入新走法 %d 个\n",
		firstSame, covered, qipuOnly)
	fmt.Printf("完成: %d 个局面（新增 %d，被棋谱重排 %d） -> %s (%.1f MB)\n",
		len(lines), added, changedLines, *outPath, float64(len(data))/1024/1024)
}

// equalStrings 两个候选列表是否完全一致
func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// convertGame 把一局棋谱的 4 位坐标串转成 UCI 序列，遇到非法着法就截断。
func convertGame(ms []string, maxPly int) ([]string, bool) {
	board := engine.InitStandard()
	out := make([]string, 0, maxPly)
	for i, s := range ms {
		if i >= maxPly {
			break
		}
		x1, y1, x2, y2, ok := parseQipuMove(s)
		if !ok {
			return out, false
		}
		// 合法性兜底：起点必须有子，且不能吃自己的子（防止坐标顺序搞反污染开局库）
		p := board.PieceAt(x1, y1)
		if p == 0 {
			return out, false
		}
		if t := board.PieceAt(x2, y2); t != 0 && sameSide(p, t) {
			return out, false
		}
		board.ApplyMove(x1, y1, x2, y2)
		out = append(out, engine.XYToUCI(x1, y1, x2, y2))
	}
	return out, true
}

// parseQipuMove "x1y1x2y2"（棋谱坐标：黑方底线 y=0）→ 引擎坐标（红方底线 y=0）
func parseQipuMove(s string) (int, int, int, int, bool) {
	if len(s) != 4 {
		return 0, 0, 0, 0, false
	}
	d := make([]int, 4)
	for i := 0; i < 4; i++ {
		v, err := strconv.Atoi(string(s[i]))
		if err != nil {
			return 0, 0, 0, 0, false
		}
		d[i] = v
	}
	x1, qy1, x2, qy2 := d[0], d[1], d[2], d[3]
	if x1 < 0 || x1 > 8 || x2 < 0 || x2 > 8 || qy1 < 0 || qy1 > 9 || qy2 < 0 || qy2 > 9 {
		return 0, 0, 0, 0, false
	}
	return x1, 9 - qy1, x2, 9 - qy2, true
}

// sameSide 两个棋子是否同一方（FEN 里大写为红方）
func sameSide(a, b byte) bool {
	isUpper := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	return isUpper(a) == isUpper(b)
}

// topMoves 取出现次数最多的前 n 个着法（次数相同按字典序，保证输出稳定）
func topMoves(m map[string]int, n int) []string {
	type kv struct {
		Move string
		N    int
	}
	var list []kv
	for k, v := range m {
		list = append(list, kv{k, v})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].N != list[j].N {
			return list[i].N > list[j].N
		}
		return list[i].Move < list[j].Move
	})
	if len(list) > n {
		list = list[:n]
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		out = append(out, e.Move)
	}
	return out
}

func nowDate() string {
	return time.Now().Format("2006-01-02")
}
