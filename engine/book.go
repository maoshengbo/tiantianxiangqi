// 开局库：把引擎在常见开局局面下的最优着法预计算并落盘，
// 对局时命中则直接使用（省掉开局思考时间，同时保证开局质量）。
//
// 文件格式（book.json）：
//
//	{
//	  "meta": {"generated": "2026-11-15", "movetime": 1500, "pv": 3},
//	  "lines": {
//	    "": ["h2e2", "h0g2", "b2e2"],                    // 开局第一步（红）
//	    "h2e2": ["h9g7", "b9c7"],                        // 红走后黑应
//	    "h2e2 h9g7": ["h0g2", "i0h0"]                    // 两回合后红方
//	  }
//	}
//
// key 是"从开局起的历史着法"（UCI，空格分隔），value 是按引擎评估排序的候选着法。
package engine

import (
	"encoding/json"
	"os"
	"strings"
)

// Book 开局库
type Book struct {
	Meta  BookMeta            `json:"meta"`
	Lines map[string][]string `json:"lines"`
}

// BookMeta 生成信息（便于日后重新生成时对比）
type BookMeta struct {
	Generated string `json:"generated"`
	Movetime  int    `json:"movetime"`
	PV        int    `json:"pv"`
	MaxPly    int    `json:"maxPly"`
}

// LoadBook 从文件加载开局库；文件不存在时返回 nil（不视为错误）
func LoadBook(path string) (*Book, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var b Book
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, err
	}
	if b.Lines == nil {
		b.Lines = map[string][]string{}
	}
	return &b, nil
}

// Lookup 按历史着法前缀查库，返回候选着法（无命中返回 nil）
func (b *Book) Lookup(prefix string) []string {
	if b == nil {
		return nil
	}
	return b.Lines[strings.TrimSpace(prefix)]
}

// Size 库内局面数（用于启动日志）
func (b *Book) Size() int {
	if b == nil {
		return 0
	}
	return len(b.Lines)
}
