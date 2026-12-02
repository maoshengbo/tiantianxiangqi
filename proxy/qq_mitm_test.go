package proxy

import (
	"strings"
	"testing"
)

func TestShouldMITMQQChess(t *testing.T) {
	p := &Proxy{}
	if p.shouldMITM("wxlogin.qqchess.qq.com") {
		t.Fatal("默认不应解密天天象棋（需 -qqmitm 显式开启）")
	}
	p.SetQQChessMITM(true)
	if !p.shouldMITM("wxlogin.qqchess.qq.com") {
		t.Fatal("开启后应解密对局域名 wxlogin.qqchess.qq.com")
	}
	if p.shouldMITM("notify.qqchess.qq.com") {
		t.Fatal("非对局子域应保持透传，避免干扰小程序加载")
	}
	// JJ 家族不受开关影响
	if !p.shouldMITM("wxminigame.srv.jjmatch.cn") {
		t.Fatal("JJ 对局域名应始终解密")
	}
	if p.shouldMITM("image.qq.com") {
		t.Fatal("非白名单域名不应解密")
	}
}

func TestRewriteHostHeader(t *testing.T) {
	raw := []byte("GET /ws HTTP/1.1\r\nHost: wxlogin.qqchess.qq.com:443\r\nUpgrade: websocket\r\n\r\n")
	got := string(rewriteHostHeader(raw, "wxlogin.qqchess.qq.com"))
	want := "GET /ws HTTP/1.1\r\nHost: wxlogin.qqchess.qq.com\r\nUpgrade: websocket\r\n\r\n"
	if got != want {
		t.Fatalf("Host 改写结果不符\n got=%q\nwant=%q", got, want)
	}

	// 其余行必须逐字节保留（大小写、顺序、值都不变）
	raw2 := []byte("GET / HTTP/1.1\r\nUser-Agent: WeChat\r\nHost: a.b:443\r\nX-Keep: 1\r\n\r\n")
	got2 := string(rewriteHostHeader(raw2, "a.b"))
	if !strings.Contains(got2, "User-Agent: WeChat\r\n") || !strings.Contains(got2, "X-Keep: 1\r\n") {
		t.Fatalf("不应改动 Host 以外的请求头: %q", got2)
	}
}

func TestHeadRecorder(t *testing.T) {
	hr := &headRecorder{r: strings.NewReader("GET / HTTP/1.1\r\nHost: a\r\n\r\nBODY")}
	buf := make([]byte, 1024)
	if _, err := hr.Read(buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got, want := string(hr.Head()), "GET / HTTP/1.1\r\nHost: a\r\n\r\n"; got != want {
		t.Fatalf("Head 应只返回请求头\n got=%q\nwant=%q", got, want)
	}

	hr.Reset()
	if hr.Head() != nil {
		t.Fatal("Reset 后 Head 应为 nil")
	}
}
