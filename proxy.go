package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// dialHost 连接到 host:port。proxy 为空时直连, 否则经代理建立 TCP 连接。
// 支持: socks4:// socks4a:// socks5:// socks5h://
// socks4a / socks5h 由代理解析目标主机名; socks4 / socks5 在本地解析。
func dialHost(host string, port int, proxy string, timeout time.Duration) (net.Conn, error) {
	if strings.TrimSpace(proxy) == "" {
		return net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), timeout)
	}
	u, err := url.Parse(proxy)
	if err != nil {
		return nil, fmt.Errorf("解析代理地址失败 %q: %w", redactProxy(proxy), err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "" {
		return nil, fmt.Errorf("代理地址缺少协议前缀: %q (例: socks4://192.0.2.10:1080)", redactProxy(proxy))
	}
	switch scheme {
	case "socks4", "socks4a":
		return dialSocks4(u, host, port, timeout, scheme == "socks4a")
	case "socks5", "socks5h":
		return dialSocks5(u, host, port, timeout, scheme == "socks5h")
	default:
		return nil, fmt.Errorf("不支持的代理协议 %q (支持 socks4/socks4a/socks5/socks5h)", scheme)
	}
}

// redactProxy 去掉代理 URL 里的用户名密码, 避免日志/页面泄露。
func redactProxy(proxy string) string {
	u, err := url.Parse(proxy)
	if err != nil || u.User == nil {
		return proxy
	}
	return u.Scheme + "://***@" + u.Host
}

func proxyAddr(u *url.URL, defaultPort string) string {
	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func dialSocks4(u *url.URL, host string, port int, timeout time.Duration, remoteDNS bool) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr(u, "1080"), timeout)
	if err != nil {
		return nil, fmt.Errorf("连接 SOCKS4 代理失败: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}

	userid := ""
	if u.User != nil {
		userid = u.User.Username()
	}
	req := []byte{0x04, 0x01, byte(port >> 8), byte(port)}
	ip4 := net.ParseIP(host).To4()
	if ip4 != nil && !remoteDNS {
		req = append(req, ip4...)
	} else {
		// SOCKS4a: 目标主机名交给代理解析
		req = append(req, 0x00, 0x00, 0x00, 0x01)
	}
	req = append(req, []byte(userid)...)
	req = append(req, 0x00)
	if ip4 == nil || remoteDNS {
		req = append(req, []byte(host)...)
		req = append(req, 0x00)
	}
	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("SOCKS4 握手发送失败: %w", err)
	}
	resp := make([]byte, 8)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, fmt.Errorf("SOCKS4 握手读取失败: %w", err)
	}
	if resp[1] != 0x5A {
		return nil, fmt.Errorf("SOCKS4 代理拒绝连接 (code=0x%02x)", resp[1])
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ok = true
	return conn, nil
}

func dialSocks5(u *url.URL, host string, port int, timeout time.Duration, remoteDNS bool) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", proxyAddr(u, "1080"), timeout)
	if err != nil {
		return nil, fmt.Errorf("连接 SOCKS5 代理失败: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}

	methods := []byte{0x00}
	username, password := "", ""
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
		methods = append(methods, 0x02)
	}
	if _, err := conn.Write(append([]byte{0x05, byte(len(methods))}, methods...)); err != nil {
		return nil, fmt.Errorf("SOCKS5 握手发送失败: %w", err)
	}
	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return nil, fmt.Errorf("SOCKS5 握手读取失败: %w", err)
	}
	if resp[0] != 0x05 {
		return nil, fmt.Errorf("SOCKS5 代理返回异常版本 0x%02x", resp[0])
	}
	switch resp[1] {
	case 0x00:
	case 0x02:
		if username == "" {
			return nil, errors.New("SOCKS5 代理要求用户名密码, 但代理地址未提供")
		}
		auth := []byte{0x01, byte(len(username))}
		auth = append(auth, []byte(username)...)
		auth = append(auth, byte(len(password)))
		auth = append(auth, []byte(password)...)
		if _, err := conn.Write(auth); err != nil {
			return nil, fmt.Errorf("SOCKS5 认证发送失败: %w", err)
		}
		ar := make([]byte, 2)
		if _, err := io.ReadFull(conn, ar); err != nil {
			return nil, fmt.Errorf("SOCKS5 认证读取失败: %w", err)
		}
		if ar[1] != 0x00 {
			return nil, fmt.Errorf("SOCKS5 认证失败 (code=0x%02x)", ar[1])
		}
	default:
		return nil, fmt.Errorf("SOCKS5 代理不接受认证方式 (method=0x%02x)", resp[1])
	}

	req := []byte{0x05, 0x01, 0x00}
	ip := net.ParseIP(host)
	if ip == nil && remoteDNS {
		if len(host) > 255 {
			return nil, errors.New("目标主机名过长")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, []byte(host)...)
	} else {
		if ip == nil {
			ips, err := net.LookupIP(host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("解析目标主机失败 %s: %v", host, err)
			}
			for _, x := range ips {
				if x.To4() != nil {
					ip = x
					break
				}
			}
			if ip == nil {
				ip = ips[0]
			}
		}
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	}
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("SOCKS5 请求发送失败: %w", err)
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, fmt.Errorf("SOCKS5 请求读取失败: %w", err)
	}
	if head[0] != 0x05 {
		return nil, fmt.Errorf("SOCKS5 代理返回异常版本 0x%02x", head[0])
	}
	if head[1] != 0x00 {
		return nil, fmt.Errorf("SOCKS5 代理拒绝连接 (code=0x%02x)", head[1])
	}
	switch head[3] {
	case 0x01:
		_, err = io.ReadFull(conn, make([]byte, 4+2))
	case 0x04:
		_, err = io.ReadFull(conn, make([]byte, 16+2))
	case 0x03:
		l := make([]byte, 1)
		if _, err = io.ReadFull(conn, l); err == nil {
			_, err = io.ReadFull(conn, make([]byte, int(l[0])+2))
		}
	default:
		return nil, fmt.Errorf("SOCKS5 返回未知地址类型 0x%02x", head[3])
	}
	if err != nil {
		return nil, fmt.Errorf("SOCKS5 应答读取失败: %w", err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ok = true
	return conn, nil
}
