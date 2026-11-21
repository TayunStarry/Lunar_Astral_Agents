package network

import (
	"fmt"
	"net"
	"time"
)

// ─── 通用 UDP Socket ───
// 提供给 JS 插件使用的基础 UDP 通信能力，无连接，支持任意地址收发

// UDPSocket 封装一个 UDP 连接
type UDPSocket struct {
	conn *net.UDPConn
}

// DialUDP 建立 UDP "连接"（创建已连接的 UDP socket，可使用 Send/Receive）
// host: 目标主机地址
// port: 目标端口
// timeoutSec: 连接超时（秒），0 表示默认 10 秒
func DialUDP(host string, port int, timeoutSec int) (*UDPSocket, error) {
	if timeoutSec <= 0 {
		timeoutSec = 10
	}

	// SSRF 防护：检查目标 IP 是否为内网地址
	if err := checkDangerousIP(host); err != nil {
		return nil, err
	}

	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("UDP resolve failed: %w", err)
	}
	conn, err := net.DialUDP("udp", nil, udpAddr)
	if err != nil {
		return nil, fmt.Errorf("UDP dial failed: %w", err)
	}
	return &UDPSocket{conn: conn}, nil
}

// ListenUDP 监听本地 UDP 端口（用于接收来自任意地址的数据）
// host: 本地绑定地址，"" 表示 0.0.0.0
// port: 本地端口，0 表示自动分配
func ListenUDP(host string, port int) (*UDPSocket, error) {
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, fmt.Errorf("UDP resolve failed: %w", err)
	}
	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("UDP listen failed: %w", err)
	}
	return &UDPSocket{conn: conn}, nil
}

// LocalAddr 返回本地地址
func (s *UDPSocket) LocalAddr() string {
	if s.conn == nil {
		return ""
	}
	return s.conn.LocalAddr().String()
}

// Send 发送字节数据到已连接的目标地址
func (s *UDPSocket) Send(data []byte) error {
	if s.conn == nil {
		return fmt.Errorf("socket is closed")
	}
	_, err := s.conn.Write(data)
	return err
}

// SendInts 发送整数数组到已连接的目标地址
func (s *UDPSocket) SendInts(data []int) error {
	return s.Send(IntsToBytes(data))
}

// SendString 发送字符串到已连接的目标地址
func (s *UDPSocket) SendString(data string) error {
	return s.Send([]byte(data))
}

// SendTo 发送字节数据到指定地址
func (s *UDPSocket) SendTo(data []byte, host string, port int) error {
	if s.conn == nil {
		return fmt.Errorf("socket is closed")
	}
	// SSRF 防护：检查目标地址是否为内网地址
	if err := checkDangerousIP(host); err != nil {
		return err
	}
	addr := net.JoinHostPort(host, fmt.Sprintf("%d", port))
	udpAddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return fmt.Errorf("UDP resolve target failed: %w", err)
	}
	_, err = s.conn.WriteToUDP(data, udpAddr)
	return err
}

// SendToInts 发送整数数组到指定地址
func (s *UDPSocket) SendToInts(data []int, host string, port int) error {
	return s.SendTo(IntsToBytes(data), host, port)
}

// SendToString 发送字符串到指定地址
func (s *UDPSocket) SendToString(data string, host string, port int) error {
	return s.SendTo([]byte(data), host, port)
}

// Receive 接收字节数据，阻塞直到收到数据或超时
// timeoutSec: 读取超时（秒），0 表示默认 10 秒
func (s *UDPSocket) Receive(timeoutSec int) ([]byte, error) {
	if s.conn == nil {
		return nil, fmt.Errorf("socket is closed")
	}
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	s.conn.SetReadDeadline(time.Now().Add(time.Duration(timeoutSec) * time.Second))
	buf := make([]byte, 65536)
	n, err := s.conn.Read(buf)
	if err != nil {
		return nil, fmt.Errorf("UDP read failed: %w", err)
	}
	result := make([]byte, n)
	copy(result, buf[:n])
	return result, nil
}

// ReceiveInts 接收整数数组
func (s *UDPSocket) ReceiveInts(timeoutSec int) ([]int, error) {
	data, err := s.Receive(timeoutSec)
	if err != nil {
		return nil, err
	}
	return BytesToInts(data), nil
}

// ReceiveString 接收字符串
func (s *UDPSocket) ReceiveString(timeoutSec int) (string, error) {
	data, err := s.Receive(timeoutSec)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ReceiveFrom 接收字节数据并返回发送方地址
func (s *UDPSocket) ReceiveFrom(timeoutSec int) ([]byte, string, int, error) {
	if s.conn == nil {
		return nil, "", 0, fmt.Errorf("socket is closed")
	}
	if timeoutSec <= 0 {
		timeoutSec = 10
	}
	s.conn.SetReadDeadline(time.Now().Add(time.Duration(timeoutSec) * time.Second))
	buf := make([]byte, 65536)
	n, addr, err := s.conn.ReadFromUDP(buf)
	if err != nil {
		return nil, "", 0, fmt.Errorf("UDP read failed: %w", err)
	}
	result := make([]byte, n)
	copy(result, buf[:n])
	return result, addr.IP.String(), addr.Port, nil
}

// ReceiveFromInts 接收整数数组并返回发送方地址
func (s *UDPSocket) ReceiveFromInts(timeoutSec int) ([]int, string, int, error) {
	data, host, port, err := s.ReceiveFrom(timeoutSec)
	if err != nil {
		return nil, "", 0, err
	}
	return BytesToInts(data), host, port, nil
}

// ReceiveFromString 接收字符串并返回发送方地址
func (s *UDPSocket) ReceiveFromString(timeoutSec int) (string, string, int, error) {
	data, host, port, err := s.ReceiveFrom(timeoutSec)
	if err != nil {
		return "", "", 0, err
	}
	return string(data), host, port, nil
}

// SetDeadline 设置读写截止时间
func (s *UDPSocket) SetDeadline(timeoutSec int) error {
	if s.conn == nil {
		return fmt.Errorf("socket is closed")
	}
	return s.conn.SetDeadline(time.Now().Add(time.Duration(timeoutSec) * time.Second))
}

// Close 关闭连接
func (s *UDPSocket) Close() error {
	if s.conn == nil {
		return nil
	}
	err := s.conn.Close()
	s.conn = nil
	return err
}
