package aimcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

// ServerConfig 描述一个外部 MCP Server 连接配置（HTTP 或 stdio）。
type ServerConfig struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Kind    string            `json:"kind"` // "http" | "stdio"
	URL     string            `json:"url,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Enabled bool              `json:"enabled"`
}

var rpcSeq atomic.Int64

func nextRPCID() json.RawMessage {
	id := rpcSeq.Add(1)
	return json.RawMessage(fmt.Sprintf("%d", id))
}

// ListTools 向外部 MCP Server 请求 tools/list。
func ListTools(ctx context.Context, cfg ServerConfig) ([]ToolSpec, error) {
	raw, err := callMethod(ctx, cfg, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []ToolSpec `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// CallTool 调用外部 MCP Server 的指定工具。
func CallTool(ctx context.Context, cfg ServerConfig, name string, args json.RawMessage) (string, bool) {
	if len(bytes.TrimSpace(args)) == 0 {
		args = json.RawMessage(`{}`)
	}
	raw, err := callMethod(ctx, cfg, "tools/call", map[string]any{
		"name":      name,
		"arguments": json.RawMessage(args),
	})
	if err != nil {
		return "外部 MCP 调用失败：" + err.Error(), true
	}
	var res ToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), false
	}
	var parts []string
	for _, c := range res.Content {
		if strings.TrimSpace(c.Text) != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n"), res.IsError
}

func callMethod(ctx context.Context, cfg ServerConfig, method string, params any) (json.RawMessage, error) {
	if strings.EqualFold(strings.TrimSpace(cfg.Kind), "stdio") {
		return callStdio(ctx, cfg, method, params)
	}
	return callHTTP(ctx, cfg, method, params)
}

func callHTTP(ctx context.Context, cfg ServerConfig, method string, params any) (json.RawMessage, error) {
	rawURL := strings.TrimSpace(cfg.URL)
	if rawURL == "" {
		return nil, errors.New("MCP URL 不能为空")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("MCP URL 仅支持合法的 http 或 https 地址")
	}
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      nextRPCID(),
		Method:  method,
		Params:  paramsRaw,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	// 禁止跨主机或 https -> http 降级重定向，防止泄露自定义请求头中的认证凭据。
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向次数过多")
			}
			prev := via[len(via)-1].URL
			if next.URL.Scheme != "http" && next.URL.Scheme != "https" {
				return errors.New("拒绝跳转到非 HTTP/HTTPS 协议")
			}
			if prev.Scheme == "https" && next.URL.Scheme == "http" {
				return errors.New("拒绝从 HTTPS 降级重定向到 HTTP")
			}
			if !strings.EqualFold(prev.Host, next.URL.Host) {
				return errors.New("拒绝跨主机重定向")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rpcResp struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, err
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("MCP 错误 (%d): %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result, nil
}

func callStdio(ctx context.Context, cfg ServerConfig, method string, params any) (json.RawMessage, error) {
	if strings.TrimSpace(cfg.Command) == "" {
		return nil, errors.New("MCP stdio 命令不能为空")
	}
	cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	initReq, _ := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      nextRPCID(),
		Method:  "initialize",
		Params:  json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"serval","version":"1.0.0"}}`),
	})
	paramsRaw, _ := json.Marshal(params)
	callID := nextRPCID()
	callReq, _ := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      callID,
		Method:  method,
		Params:  paramsRaw,
	})
	_, _ = stdin.Write(append(initReq, '\n'))
	_, _ = stdin.Write(append(callReq, '\n'))
	_ = stdin.Close()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
	targetID := strings.TrimSpace(string(callID))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var resp struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		if json.Unmarshal([]byte(line), &resp) != nil {
			continue
		}
		if strings.TrimSpace(string(resp.ID)) == targetID {
			if resp.Error != nil {
				return nil, fmt.Errorf("MCP 错误 (%d): %s", resp.Error.Code, resp.Error.Message)
			}
			return resp.Result, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("MCP stdio 未返回预期响应")
}
