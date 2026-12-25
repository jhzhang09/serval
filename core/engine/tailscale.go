package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

var (
	// ErrTailscaleNotInstalled 表示未在本机 PATH 或默认安装位置找到 tailscale CLI。
	ErrTailscaleNotInstalled = errors.New("tailscale: 未找到 tailscale 命令")
	// ErrTailscaleNotRunning 表示 Tailscale 守护进程未运行或尚未登录。
	ErrTailscaleNotRunning = errors.New("tailscale: 服务未运行或未登录")
)

// TailscalePeer 表示 Tailscale tailnet 中的一台设备。
type TailscalePeer struct {
	ID          string
	HostName    string
	DNSName     string
	TailscaleIP string
	OS          string
	Distro      string
	Online      bool
	IsSelf      bool
	Tags        []string
	LastSeen    time.Time
}

// TailscaleStatus 是 `tailscale status --json` 解析后的结果。
type TailscaleStatus struct {
	BackendState string
	Self         *TailscalePeer
	Peers        []TailscalePeer
}

type rawTailscaleStatus struct {
	BackendState string                      `json:"BackendState"`
	Self         *rawTailscaleNode           `json:"Self"`
	Peer         map[string]rawTailscaleNode `json:"Peer"`
}

type rawTailscaleNode struct {
	ID           string    `json:"ID"`
	HostName     string    `json:"HostName"`
	DNSName      string    `json:"DNSName"`
	TailscaleIPs []string  `json:"TailscaleIPs"`
	OS           string    `json:"OS"`
	Online       bool      `json:"Online"`
	Tags         []string  `json:"Tags"`
	LastSeen     time.Time `json:"LastSeen"`
}

// ParseTailscaleStatusJSON 解析 `tailscale status --json` 的输出。
// 节点优先选择 IPv4 地址（仅 IPv6 时回退首个地址），去掉 MagicDNS 末尾点号，
// 并排除 Self 后按在线优先、主机名不区分大小写排序。
func ParseTailscaleStatusJSON(data []byte) (TailscaleStatus, error) {
	var raw rawTailscaleStatus
	if err := json.Unmarshal(data, &raw); err != nil {
		return TailscaleStatus{}, fmt.Errorf("解析 Tailscale 状态失败: %w", err)
	}
	status := TailscaleStatus{
		BackendState: strings.TrimSpace(raw.BackendState),
	}
	var selfID string
	if raw.Self != nil {
		self := convertTailscaleNode("self", *raw.Self, true)
		selfID = self.ID
		status.Self = &self
	}
	peers := make([]TailscalePeer, 0, len(raw.Peer))
	for key, node := range raw.Peer {
		peer := convertTailscaleNode(key, node, false)
		if selfID != "" && peer.ID == selfID {
			continue
		}
		if peer.TailscaleIP == "" {
			continue
		}
		peers = append(peers, peer)
	}
	slices.SortFunc(peers, func(a, b TailscalePeer) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(strings.ToLower(a.HostName), strings.ToLower(b.HostName)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	status.Peers = peers
	return status, nil
}

func convertTailscaleNode(fallbackID string, n rawTailscaleNode, isSelf bool) TailscalePeer {
	id := strings.TrimSpace(n.ID)
	if id == "" {
		id = strings.TrimSpace(fallbackID)
	}
	dns := strings.TrimSuffix(strings.TrimSpace(n.DNSName), ".")
	hostName := strings.TrimSpace(n.HostName)
	if hostName == "" && dns != "" {
		if idx := strings.IndexByte(dns, '.'); idx > 0 {
			hostName = dns[:idx]
		} else {
			hostName = dns
		}
	}
	ip := pickPreferredTailscaleIP(n.TailscaleIPs)
	osName := strings.TrimSpace(n.OS)
	var tags []string
	if len(n.Tags) > 0 {
		tags = slices.Clone(n.Tags)
	}
	return TailscalePeer{
		ID:          id,
		HostName:    hostName,
		DNSName:     dns,
		TailscaleIP: ip,
		OS:          osName,
		Distro:      tailscaleOSToDistro(osName),
		Online:      n.Online,
		IsSelf:      isSelf,
		Tags:        tags,
		LastSeen:    n.LastSeen,
	}
}

func pickPreferredTailscaleIP(ips []string) string {
	var first string
	for _, raw := range ips {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if first == "" {
			first = s
		}
		if addr, err := netip.ParseAddr(s); err == nil && addr.Is4() {
			return s
		}
	}
	return first
}

func tailscaleOSToDistro(osName string) string {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "linux":
		return "linux"
	case "macos", "darwin":
		return "macos"
	case "windows":
		return "windows"
	case "freebsd":
		return "freebsd"
	default:
		return ""
	}
}

// FindTailscaleBinary 查找本机 tailscale CLI 路径；macOS 额外检查应用包内置路径。
func FindTailscaleBinary() (string, error) {
	if p, err := exec.LookPath("tailscale"); err == nil && p != "" {
		return p, nil
	}
	if runtime.GOOS == "darwin" {
		const macBin = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		if st, err := os.Stat(macBin); err == nil && !st.IsDir() {
			return macBin, nil
		}
	}
	if runtime.GOOS == "windows" {
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			winBin := filepath.Join(pf, "Tailscale", "tailscale.exe")
			if st, err := os.Stat(winBin); err == nil && !st.IsDir() {
				return winBin, nil
			}
		}
	}
	return "", ErrTailscaleNotInstalled
}

// RunTailscaleStatus 调用本机 `tailscale status --json` 并返回原始 JSON 输出。
func RunTailscaleStatus(ctx context.Context) ([]byte, error) {
	bin, err := FindTailscaleBinary()
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, bin, "status", "--json")
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr := strings.ToLower(string(exitErr.Stderr))
			if strings.Contains(stderr, "not running") ||
				strings.Contains(stderr, "stopped") ||
				strings.Contains(stderr, "logged out") ||
				strings.Contains(stderr, "failed to connect to local tailscaled") ||
				strings.Contains(stderr, "no state") {
				return nil, fmt.Errorf("%w: %s", ErrTailscaleNotRunning, strings.TrimSpace(string(exitErr.Stderr)))
			}
			return nil, fmt.Errorf("执行 tailscale status 失败: %s", strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("执行 tailscale status 失败: %w", err)
	}
	return out, nil
}
