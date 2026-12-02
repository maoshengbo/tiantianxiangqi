package sound

import (
	"os"
	"testing"
	"time"
)

// 真实播放验证：设置 CM_SOUND_FILE 指向一个 wav 即可听到声音
// 例如：CM_SOUND_FILE=sounds/win.wav go test ./sound -run TestPlayFile -v
func TestPlayFile(t *testing.T) {
	p := os.Getenv("CM_SOUND_FILE")
	if p == "" {
		t.Skip("未设置 CM_SOUND_FILE，跳过真实播放")
	}
	if err := PlayFile(p); err != nil {
		t.Fatalf("播放失败: %v", err)
	}
	if LastPlayed() == "" {
		t.Fatal("LastPlayed 应记录最近播放路径")
	}
	time.Sleep(3 * time.Second) // 等待异步播放结束，便于人耳确认
}
