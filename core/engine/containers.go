package engine

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ErrNoContainerRuntime 表示远端宿主机未检测到 docker 或 podman。
var ErrNoContainerRuntime = errors.New("containers: 未检测到 Docker 或 Podman")

var containerIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// ContainerInfo 描述远端宿主机上的一个 Docker/Podman 容器。
type ContainerInfo struct {
	Runtime string
	ID      string
	Name    string
	Image   string
	Status  string
	State   string
}

// ContainerProbeCommand 自动检测 docker / podman 并以制表符输出容器列表。
const ContainerProbeCommand = `if command -v docker >/dev/null 2>&1; then
  printf 'RUNTIME:docker\n'
  docker ps -a --format '{{.ID}}	{{.Names}}	{{.Image}}	{{.Status}}	{{.State}}'
elif command -v podman >/dev/null 2>&1; then
  printf 'RUNTIME:podman\n'
  podman ps -a --format '{{.ID}}	{{.Names}}	{{.Image}}	{{.Status}}	{{.State}}'
else
  printf 'RUNTIME:none\n'
fi`

// ValidateContainerID 严格校验容器 ID/名称，拒绝任何可能触发 shell 注入的字符。
func ValidateContainerID(id string) error {
	if !containerIDRe.MatchString(id) {
		return fmt.Errorf("containers: 非法容器标识 %q", id)
	}
	return nil
}

func validateContainerRuntime(rt string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(rt)) {
	case "docker":
		return "docker", nil
	case "podman":
		return "podman", nil
	default:
		return "", fmt.Errorf("containers: 不支持的容器运行时 %q", rt)
	}
}

// ParseContainerList 解析 ContainerProbeCommand 的输出；未安装运行时返回 ErrNoContainerRuntime。
// 运行中的容器排在前面，同组内按名称字母排序。
func ParseContainerList(stdout string) (string, []ContainerInfo, error) {
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	runtime := ""
	out := make([]ContainerInfo, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "RUNTIME:") {
			runtime = strings.TrimSpace(strings.TrimPrefix(line, "RUNTIME:"))
			continue
		}
		if runtime == "" || runtime == "none" {
			continue
		}
		parts := strings.Split(raw, "\t")
		if len(parts) < 5 {
			continue
		}
		id := strings.TrimSpace(parts[0])
		if id == "" {
			continue
		}
		out = append(out, ContainerInfo{
			Runtime: runtime,
			ID:      id,
			Name:    strings.TrimSpace(parts[1]),
			Image:   strings.TrimSpace(parts[2]),
			Status:  strings.TrimSpace(parts[3]),
			State:   strings.ToLower(strings.TrimSpace(parts[4])),
		})
	}
	if runtime == "" || runtime == "none" {
		return "", nil, ErrNoContainerRuntime
	}
	slices.SortFunc(out, func(a, b ContainerInfo) int {
		aRun := a.State == "running"
		bRun := b.State == "running"
		if aRun != bRun {
			if aRun {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return runtime, out, nil
}

// BuildContainerExecCommand 构造安全转义的交互式容器 shell 进入命令（优先 bash，回退 sh）。
func BuildContainerExecCommand(runtime, id string) (string, error) {
	rt, err := validateContainerRuntime(runtime)
	if err != nil {
		return "", err
	}
	if err := ValidateContainerID(id); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s exec -it %s sh -c 'if command -v bash >/dev/null 2>&1; then exec bash; else exec sh; fi'", rt, id), nil
}

// BuildContainerLogsCommand 构造读取容器最近日志的命令（tail 限制在 1..1000，默认 100）。
func BuildContainerLogsCommand(runtime, id string, tail int) (string, error) {
	rt, err := validateContainerRuntime(runtime)
	if err != nil {
		return "", err
	}
	if err := ValidateContainerID(id); err != nil {
		return "", err
	}
	if tail <= 0 {
		tail = 100
	}
	if tail > 1000 {
		tail = 1000
	}
	return fmt.Sprintf("%s logs --tail %d %s 2>&1", rt, tail, id), nil
}

// BuildContainerActionCommand 只接受运行时、操作白名单及合法的容器标识。
func BuildContainerActionCommand(runtime, id, action string) (string, error) {
	rt, err := validateContainerRuntime(runtime)
	if err != nil {
		return "", err
	}
	if err = ValidateContainerID(id); err != nil {
		return "", err
	}
	switch action {
	case "start", "stop", "restart":
		return rt + " " + action + " " + id, nil
	default:
		return "", errors.New("不支持的容器操作")
	}
}
