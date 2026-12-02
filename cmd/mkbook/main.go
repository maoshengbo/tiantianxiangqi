// mkbook 用引擎（Pikafish）预计算中国象棋开局库。
//
// 用法（在项目根目录）：
//
//	go run ./cmd/mkbook -engine pikafish\pikafish-avx2.exe -ply 6 -pv 2 -mv 1200 -out book.json
//
// 生成逻辑：从开局开始按 MultiPV 取前 N 个候选着法，逐层展开成树，
// 每个局面记录其候选着法，写入 book.json 供对局时直接命中使用。
package main

import (
	"chessmaster/engine"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"time"
)

const startFEN = "rnbakabnr/9/1c5c1/p1p1p1p1p/9/9/P1P1P1P1P/1C5C1/9/RNBAKABNR w - - 0 1"

func main() {
	enginePath := flag.String("engine", `pikafish\pikafish-avx2.exe`, "引擎可执行文件路径")
	ply := flag.Int("ply", 6, "展开到第几层（1 层 = 红方第一手）")
	pv := flag.Int("pv", 2, "每个局面保留几个候选着法")
	movetime := flag.Int("mv", 1200, "每个局面思考毫秒")
	maxNodes := flag.Int("maxnodes", 120, "最多评估多少个局面（防止爆炸）")
	out := flag.String("out", "book.json", "输出文件")
	flag.Parse()

	eng, err := engine.Start(engine.Options{ExePath: *enginePath, Threads: 4, Hash: 256})
	if err != nil {
		log.Fatalf("引擎启动失败: %v", err)
	}
	defer eng.Stop()

	type node struct {
		prefix string
		depth  int
	}
	queue := []node{{prefix: "", depth: 0}}
	lines := map[string][]string{}
	evaluated := 0

	for len(queue) > 0 && evaluated < *maxNodes {
		n := queue[0]
		queue = queue[1:]

		var moves []string
		if n.prefix != "" {
			moves = splitPrefix(n.prefix)
		}
		fmt.Printf("[%d/%d] 评估 prefix=%q (第 %d 层)\n", evaluated+1, *maxNodes, n.prefix, n.depth)
		best, err := eng.MultiPV(startFEN, moves, *movetime, *pv)
		if err != nil || len(best) == 0 {
			fmt.Printf("  ! 跳过（%v）\n", err)
			evaluated++
			continue
		}
		lines[n.prefix] = best
		evaluated++

		if n.depth+1 < *ply {
			for _, m := range best {
				child := m
				if n.prefix != "" {
					child = n.prefix + " " + m
				}
				queue = append(queue, node{prefix: child, depth: n.depth + 1})
			}
		}
	}

	book := engine.Book{
		Meta: engine.BookMeta{
			Generated: time.Now().Format("2006-01-02 15:04"),
			Movetime:  *movetime,
			PV:        *pv,
			MaxPly:    *ply,
		},
		Lines: lines,
	}
	data, err := json.MarshalIndent(book, "", "  ")
	if err != nil {
		log.Fatalf("序列化失败: %v", err)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		log.Fatalf("写文件失败: %v", err)
	}
	fmt.Printf("\n完成：%d 个局面 -> %s\n", len(lines), *out)
}

func splitPrefix(s string) []string {
	var out []string
	field := ""
	for _, r := range s {
		if r == ' ' {
			if field != "" {
				out = append(out, field)
				field = ""
			}
			continue
		}
		field += string(r)
	}
	if field != "" {
		out = append(out, field)
	}
	return out
}
