package main

import (
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type SSHPool struct {
	mu      sync.Mutex
	clients map[string]*ssh.Client
}

func NewSSHPool() *SSHPool {
	return &SSHPool{
		clients: make(map[string]*ssh.Client),
	}
}

// sshError 携带语言中立的错误码 code 与完整中文错误 msg。
// code 输出到前端供 i18n 翻译,msg 仅供日志。
type sshError struct {
	code string
	msg  string
}

func (e *sshError) Error() string { return e.msg }

func newSSHError(code, msg string) *sshError {
	return &sshError{code: code, msg: msg}
}

// errorCode 从 err 中提取错误码,无法识别时返回 "unknown"。
func errorCode(err error) string {
	if e, ok := err.(*sshError); ok && e.code != "" {
		return e.code
	}
	return "unknown"
}

func poolKey(addr, proxy string) string {
	if proxy == "" {
		return addr
	}
	return addr + "|" + proxy
}

func (p *SSHPool) getClient(host string, port int, username, password, proxy string) (*ssh.Client, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	key := poolKey(addr, proxy)

	p.mu.Lock()
	if client, ok := p.clients[key]; ok {
		session, err := client.NewSession()
		if err == nil {
			session.Close()
			p.mu.Unlock()
			return client, nil
		}
		client.Close()
		delete(p.clients, key)
		log.Printf("[连接池] %s 连接断开, 准备重连", addr)
	}
	p.mu.Unlock()

	config := &ssh.ClientConfig{
		User: username,
		Auth: []ssh.AuthMethod{
			ssh.Password(password),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}

	var client *ssh.Client
	if strings.TrimSpace(proxy) != "" {
		// 经代理建立 TCP 连接后, 再在其上做 SSH 握手
		conn, err := dialHost(host, port, proxy, 10*time.Second)
		if err != nil {
			log.Printf("[连接池] %s 经代理 %s 连接失败: %v", addr, redactProxy(proxy), err)
			return nil, err
		}
		// NewClientConn 不像 ssh.Dial 那样使用 ClientConfig.Timeout, 这里自行加握手超时
		if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
			conn.Close()
			return nil, err
		}
		c, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
		if err != nil {
			conn.Close()
			log.Printf("[连接池] %s 经代理 %s SSH 握手失败: %v", addr, redactProxy(proxy), err)
			return nil, err
		}
		if err := conn.SetDeadline(time.Time{}); err != nil {
			c.Close()
			return nil, err
		}
		client = ssh.NewClient(c, chans, reqs)
	} else {
		var err error
		client, err = ssh.Dial("tcp", addr, config)
		if err != nil {
			log.Printf("[连接池] %s 创建连接失败: %v", addr, err)
			return nil, err
		}
	}

	p.mu.Lock()
	p.clients[key] = client
	p.mu.Unlock()

	log.Printf("[连接池] %s 创建连接成功", addr)
	return client, nil
}

func (p *SSHPool) ExecuteCommand(host string, port int, username, password, proxy, command string) (string, error) {
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	key := poolKey(addr, proxy)

	client, err := p.getClient(host, port, username, password, proxy)
	if err != nil {
		if strings.Contains(err.Error(), "unable to authenticate") {
			return "", newSSHError("ssh.auth", fmt.Sprintf("SSH认证失败: %v", err))
		}
		return "", newSSHError("ssh.connect", fmt.Sprintf("SSH连接失败: %v", err))
	}

	session, err := client.NewSession()
	if err != nil {
		log.Printf("[连接池] %s 会话创建失败, 清除连接并重连", addr)
		p.mu.Lock()
		if c, ok := p.clients[key]; ok {
			c.Close()
			delete(p.clients, key)
		}
		p.mu.Unlock()

		client, err = p.getClient(host, port, username, password, proxy)
		if err != nil {
			return "", newSSHError("ssh.reconnect", fmt.Sprintf("SSH重连失败: %v", err))
		}
		log.Printf("[连接池] %s 重连成功", addr)
		session, err = client.NewSession()
		if err != nil {
			return "", newSSHError("ssh.session", fmt.Sprintf("创建SSH会话失败: %v", err))
		}
	}
	defer session.Close()

	output, err := session.CombinedOutput(command)
	if err != nil {
		out := string(output)
		if strings.Contains(out, "command not found") || strings.Contains(out, "not found") {
			return "", newSSHError("nvsmi.notfound", fmt.Sprintf("nvidia-smi未安装: %s", strings.TrimSpace(out)))
		}
		if strings.Contains(out, "NVIDIA-SMI has failed") || strings.Contains(out, "Failed to initialize NVML") {
			return "", newSSHError("nvsmi.failed", fmt.Sprintf("nvidia-smi执行失败: %s", strings.TrimSpace(out)))
		}
		return "", newSSHError("cmd.failed", fmt.Sprintf("命令执行失败: %s", strings.TrimSpace(out)))
	}

	return string(output), nil
}

func (p *SSHPool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, client := range p.clients {
		client.Close()
	}
	p.clients = make(map[string]*ssh.Client)
}
