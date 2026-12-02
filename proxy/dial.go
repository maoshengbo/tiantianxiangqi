// 上游连接拨号器：优先 IPv4。
//
// 背景（2026-11-29 实测）：本机到若干 CDN 节点的 IPv6 路径是"黑洞"，
// Go 默认双栈拨号会先挑 IPv6，于是出现
//
//	dial tcp [2404:6800:...]:443: i/o timeout（卡满 120 秒）
//
// 对局 WS 的上游也受影响：一次卡满就 502，客户端随即断开重连，
// 表现就是"对局一直断线/卡住"。
// 这里改成：先只拨 IPv4，全失败再退回 IPv6，并给每次尝试上限 8 秒。
package proxy

import (
	"context"
	"net"
	"time"
)

// upstreamCandidates 返回按"IPv4 优先"排序的候选地址列表（host:port 形式）。
// 用于 WS 多节点探测：同一域名常有多个网关，只有部分节点接受该 WS。
func upstreamCandidates(host, port string) []string {
	if ip := net.ParseIP(host); ip != nil {
		return []string{net.JoinHostPort(host, port)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return []string{net.JoinHostPort(host, port)}
	}
	var v4, v6 []string
	for _, ip := range ips {
		if ip.IP.To4() != nil {
			v4 = append(v4, net.JoinHostPort(ip.IP.String(), port))
		} else {
			v6 = append(v6, net.JoinHostPort(ip.IP.String(), port))
		}
	}
	return append(v4, v6...)
}

func dialUpstreamV4First(network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return net.DialTimeout(network, addr, 8*time.Second)
	}

	// 已经是字面 IP：直接拨
	if ip := net.ParseIP(host); ip != nil {
		return net.DialTimeout("tcp", net.JoinHostPort(host, port), 8*time.Second)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lerr != nil || len(ips) == 0 {
		return net.DialTimeout("tcp", addr, 8*time.Second)
	}

	var v4, v6 []string
	for _, ip := range ips {
		if ip.IP.To4() != nil {
			v4 = append(v4, net.JoinHostPort(ip.IP.String(), port))
		} else {
			v6 = append(v6, net.JoinHostPort(ip.IP.String(), port))
		}
	}

	for _, target := range append(v4, v6...) {
		if conn, derr := net.DialTimeout("tcp", target, 8*time.Second); derr == nil {
			return conn, nil
		}
	}
	return net.DialTimeout("tcp", addr, 8*time.Second)
}
