// Package sound 在 Windows 上播放对局结果提示音。
// 使用 winmm.dll 的 PlaySoundW（异步播放），不阻塞推荐/网络线程。
// 音频文件放在程序同目录的 sounds\ 下：
//
//	sounds\win.wav   我方获胜
//	sounds\lose.wav  我方落败
//	sounds\draw.wav  和棋（可选，缺失则播 win.wav 之外不做处理）
package sound

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

const (
	sndAsync     = 0x0001 // 异步播放，立即返回
	sndNoDefault = 0x0002 // 找不到文件时不放系统默认提示音
	sndFilename  = 0x00020000
)

var (
	winmmOnce  sync.Once
	winmm      *syscall.LazyDLL
	playSoundW *syscall.LazyProc

	mu       sync.Mutex
	lastFile string
)

// Dir 返回音频所在目录：优先取程序同目录下的 sounds\
func Dir() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "sounds")
	}
	return "sounds"
}

// PlayFile 异步播放一个音频文件（.wav）。失败时静默返回，不影响主流程。
func PlayFile(path string) error {
	winmmOnce.Do(func() {
		winmm = syscall.NewLazyDLL("winmm.dll")
		playSoundW = winmm.NewProc("PlaySoundW")
	})
	if _, err := os.Stat(path); err != nil {
		return err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	p, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return err
	}
	mu.Lock()
	lastFile = abs
	mu.Unlock()
	playSoundW.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(sndFilename|sndAsync|sndNoDefault))
	return nil
}

// PlayKind 播放指定类型的结果音：kind 取值 "win" / "lose" / "draw"。
// 对应的 sounds\<kind>.wav 不存在时直接返回 nil（不算错误）。
func PlayKind(kind string) error {
	name := kind + ".wav"
	return PlayFile(filepath.Join(Dir(), name))
}

// LastPlayed 返回最近一次请求播放的文件绝对路径（用于自测/日志）
func LastPlayed() string {
	mu.Lock()
	defer mu.Unlock()
	return lastFile
}
