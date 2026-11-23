package main

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server ServerConfig `yaml:"server"`
	// Proxy 是全局默认代理, 可被每台 host 的 proxy 覆盖。
	// 支持 socks4:// socks4a:// socks5:// socks5h://
	Proxy string       `yaml:"proxy,omitempty"`
	Hosts []HostConfig `yaml:"hosts"`
}

type ServerConfig struct {
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	Refresh int    `yaml:"refresh"`
	Privacy bool   `yaml:"privacy"`
}

type HostConfig struct {
	Name     string `yaml:"name"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	// Proxy 为空时直连; 支持 socks4:// socks4a:// socks5:// socks5h://
	Proxy    string `yaml:"proxy,omitempty"`
	Provider string `yaml:"provider,omitempty"`
	Region   string `yaml:"region,omitempty"`
	Notes    string `yaml:"notes,omitempty"`
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}
	if cfg.Server.Port == 0 {
		cfg.Server.Port = 9988
	}
	if cfg.Server.Host == "" {
		cfg.Server.Host = "0.0.0.0"
	}
	if cfg.Server.Refresh == 0 {
		cfg.Server.Refresh = 3
	}
	for i := range cfg.Hosts {
		if cfg.Hosts[i].Port == 0 {
			cfg.Hosts[i].Port = 22
		}
		if cfg.Hosts[i].Name == "" {
			cfg.Hosts[i].Name = cfg.Hosts[i].Host
		}
		if cfg.Hosts[i].Proxy == "" {
			cfg.Hosts[i].Proxy = cfg.Proxy
		}
		cfg.Hosts[i].Proxy = strings.TrimSpace(cfg.Hosts[i].Proxy)
	}
	return &cfg, nil
}
