package engine

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ProcessProbeCommand 采样进程列表，由调用方限制输出字节数并按需排序（兼容 Linux procps 与 BSD/macOS ps）。
const ProcessProbeCommand = `(ps -eo pid,user,pcpu,pmem,args --sort=-pcpu 2>/dev/null || ps -axo pid,user,pcpu,pmem,command 2>/dev/null)`

// ListenPortsProbeCommand 探测本机 TCP 监听端口（优先 ss，回退 netstat）。
const ListenPortsProbeCommand = `ss -tlnp 2>/dev/null || netstat -tlnp 2>/dev/null`

// SystemdUnitsProbeCommand 列出已加载的 Systemd 服务单元。
const SystemdUnitsProbeCommand = `systemctl list-units --type=service --all --no-pager --no-legend --plain 2>/dev/null`

// ProcessInfo 描述一条远程进程快照。
type ProcessInfo struct {
	PID     int
	User    string
	CPUPct  float32
	MemPct  float32
	Command string
}

// ListenPort 描述一条远程 TCP 监听端口。
type ListenPort struct {
	ListenAddr string // 原始监听地址，用于展示和区分相同端口的不同绑定。
	LocalAddr  string // 保留原有的转发目标地址。
	Port       int
	Process    string
	PID        int
}

// ServiceUnit 描述一条远程 Systemd 服务单元。
type ServiceUnit struct {
	Name        string
	Load        string
	Active      string
	Sub         string
	Description string
}

var (
	reSSProcess      = regexp.MustCompile(`"([^"]+)"`)
	reSSPID          = regexp.MustCompile(`pid=(\d+)`)
	reNetstatPIDProg = regexp.MustCompile(`^(\d+)/(\S+)$`)
	reSystemdUnit    = regexp.MustCompile(`^[A-Za-z0-9@._:-]+$`)

	ErrInvalidSystemdUnit = errors.New("engine: 无效的 Systemd 服务名")
)

// ParseProcessList 解析 `ps -eo pid,user,pcpu,pmem,args` 输出并按 CPU% 降序排列。
func ParseProcessList(raw string) []ProcessInfo {
	var out []ProcessInfo
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(nil, 512<<10)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "PID ") || strings.HasPrefix(line, "pid ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		cpu, _ := strconv.ParseFloat(fields[2], 32)
		mem, _ := strconv.ParseFloat(fields[3], 32)
		// 保留命令行原始空格关系：定位第 4 个字段结束位置。
		cmd := extractRemainingField(line, 4)
		out = append(out, ProcessInfo{
			PID:     pid,
			User:    fields[1],
			CPUPct:  float32(cpu),
			MemPct:  float32(mem),
			Command: cmd,
		})
	}
	slices.SortStableFunc(out, func(a, b ProcessInfo) int {
		if c := cmp.Compare(b.CPUPct, a.CPUPct); c != 0 {
			return c
		}
		return cmp.Compare(b.MemPct, a.MemPct)
	})
	return out
}

func extractRemainingField(line string, skip int) string {
	idx := 0
	n := len(line)
	for i := 0; i < skip; i++ {
		for idx < n && (line[idx] == ' ' || line[idx] == '\t') {
			idx++
		}
		for idx < n && line[idx] != ' ' && line[idx] != '\t' {
			idx++
		}
	}
	return strings.TrimSpace(line[idx:])
}

// DisplayAddress 兼容只有转发目标的旧调用方。
func (p ListenPort) DisplayAddress() string {
	if p.ListenAddr != "" {
		return p.ListenAddr
	}
	return p.LocalAddr
}

// ParseListenPorts 解析 `ss -tlnp` 或 `netstat -tlnp` 输出，按端口号升序去重。
func ParseListenPorts(raw string) []ListenPort {
	seen := map[string]bool{}
	var out []ListenPort
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "State") || strings.HasPrefix(line, "Active") || strings.HasPrefix(line, "Proto") {
			continue
		}
		fields := strings.Fields(line)
		var localCol, procCol string
		switch {
		case fields[0] == "LISTEN" && len(fields) >= 4:
			// ss -tlnp: State Recv-Q Send-Q Local:Port Peer:Port [Process]
			localCol = fields[3]
			if len(fields) >= 6 {
				procCol = strings.Join(fields[5:], " ")
			}
		case strings.HasPrefix(fields[0], "tcp") && len(fields) >= 6 && fields[5] == "LISTEN":
			// netstat -tlnp: Proto Recv-Q Send-Q Local Foreign State [PID/Program]
			localCol = fields[3]
			if len(fields) >= 7 {
				procCol = fields[6]
			}
		default:
			continue
		}
		addr, port, ok := splitListenAddrPort(localCol)
		if !ok {
			continue
		}
		listen := localCol[:strings.LastIndexByte(localCol, ':')]
		key := fmt.Sprintf("%s:%d", listen, port)
		if seen[key] {
			continue
		}
		seen[key] = true
		lp := ListenPort{ListenAddr: listen, LocalAddr: addr, Port: port}
		if procCol != "" {
			if m := reSSProcess.FindStringSubmatch(procCol); len(m) == 2 {
				lp.Process = m[1]
			}
			if m := reSSPID.FindStringSubmatch(procCol); len(m) == 2 {
				lp.PID, _ = strconv.Atoi(m[1])
			}
			if lp.Process == "" {
				if m := reNetstatPIDProg.FindStringSubmatch(procCol); len(m) == 3 {
					lp.PID, _ = strconv.Atoi(m[1])
					lp.Process = m[2]
				}
			}
		}
		out = append(out, lp)
	}
	slices.SortFunc(out, func(a, b ListenPort) int {
		if c := cmp.Compare(a.Port, b.Port); c != 0 {
			return c
		}
		return cmp.Compare(a.ListenAddr, b.ListenAddr)
	})
	return out
}

func splitListenAddrPort(s string) (addr string, port int, ok bool) {
	colon := strings.LastIndexByte(s, ':')
	if colon < 0 || colon == len(s)-1 {
		return "", 0, false
	}
	p, err := strconv.Atoi(s[colon+1:])
	if err != nil || p < 1 || p > 65535 {
		return "", 0, false
	}
	addr = strings.Trim(s[:colon], "[]")
	if zone := strings.IndexByte(addr, '%'); zone >= 0 {
		addr = addr[:zone]
	}
	if addr == "" || addr == "*" || addr == "0.0.0.0" || addr == "::" {
		addr = "127.0.0.1"
	}
	return addr, p, true
}

// ParseSystemdUnits 解析 `systemctl list-units --type=service --all --no-pager --no-legend --plain` 输出。
func ParseSystemdUnits(raw string) []ServiceUnit {
	var out []ServiceUnit
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		name := fields[0]
		if !strings.Contains(name, ".service") {
			continue
		}
		desc := ""
		if len(fields) > 4 {
			desc = extractRemainingField(line, 4)
		}
		out = append(out, ServiceUnit{
			Name:        name,
			Load:        fields[1],
			Active:      fields[2],
			Sub:         fields[3],
			Description: desc,
		})
	}
	slices.SortStableFunc(out, func(a, b ServiceUnit) int {
		rank := func(u ServiceUnit) int {
			switch u.Active {
			case "failed":
				return 0
			case "active":
				return 1
			default:
				return 2
			}
		}
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

// ValidateSystemdUnit 严格校验 Systemd 单元名，防止命令注入。
func ValidateSystemdUnit(unit string) bool {
	if unit == "" || len(unit) > 200 || strings.HasPrefix(unit, "-") {
		return false
	}
	return reSystemdUnit.MatchString(unit)
}

// BuildJournalCommand 构造读取指定 Systemd 服务最近日志的安全命令。
func BuildJournalCommand(unit string, lines int) (string, error) {
	if !ValidateSystemdUnit(unit) {
		return "", ErrInvalidSystemdUnit
	}
	if lines <= 0 {
		lines = 80
	}
	if lines > 500 {
		lines = 500
	}
	return fmt.Sprintf("journalctl -u '%s' -n %d --no-pager 2>&1", unit, lines), nil
}
