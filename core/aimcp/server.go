// Package aimcp 提供纯 Go 标准库实现的双向 MCP (Model Context Protocol) Server 与 Client。
// 不依赖 UI，内置 Server 仅监听 127.0.0.1 并强制 Bearer Token 鉴权。
package aimcp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	maxMCPBodyBytes      = 4 << 20
	defaultMaxConcurrent = 16
)

// ToolSpec 描述对外暴露或从外部 MCP 服务发现的工具定义。
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ToolResult 表示 MCP tools/call 返回的结构化文本结果。
type ToolResult struct {
	Content           []ToolContent `json:"content"`
	StructuredContent any           `json:"structuredContent,omitempty"`
	IsError           bool          `json:"isError,omitempty"`
}

// ToolContent 表示 MCP 工具返回的单个内容块。
type ToolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolHandler 处理外部 MCP 客户端发起的单个 tools/call 请求。
type ToolHandler func(ctx context.Context, name string, args json.RawMessage) (text string, isErr bool)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Server 是仅监听本机回环地址的 JSON-RPC 2.0 MCP Server。
type Server struct {
	token   string
	tools   []ToolSpec
	handler ToolHandler
	// Version 是 serverInfo 中上报的服务端版本；为空时回退到 "1.0.0"。
	Version string
	// MaxConcurrent 限制同时处理的 JSON-RPC 请求数；<=0 时默认为 16。
	MaxConcurrent int

	mu       sync.Mutex
	listener net.Listener
	httpSrv  *http.Server
	addr     string
	sem      chan struct{}
}

// NewServer 创建一个内置 MCP Server（尚未启动监听）。
func NewServer(token string, tools []ToolSpec, handler ToolHandler) *Server {
	return &Server{
		token:   strings.TrimSpace(token),
		tools:   append([]ToolSpec(nil), tools...),
		handler: handler,
	}
}

// Start 在 127.0.0.1:<port> 上启动 MCP HTTP JSON-RPC 服务。port 为 0 时由系统分配空闲端口。
func (s *Server) Start(port int) (string, error) {
	if s.token == "" {
		return "", errors.New("aimcp: token 不能为空")
	}
	if port < 0 || port > 65535 {
		return "", fmt.Errorf("aimcp: 无效端口 %d", port)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRPC)
	mux.HandleFunc("/mcp", s.handleRPC)

	maxConc := s.MaxConcurrent
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrent
	}
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	s.mu.Lock()
	s.listener = ln
	s.httpSrv = srv
	s.addr = ln.Addr().String()
	s.sem = make(chan struct{}, maxConc)
	s.mu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
	return s.addr, nil
}

// Addr 返回当前监听地址（127.0.0.1:port）。
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Close 优雅关闭 MCP Server。
func (s *Server) Close() error {
	s.mu.Lock()
	srv := s.httpSrv
	ln := s.listener
	s.httpSrv = nil
	s.listener = nil
	s.addr = ""
	s.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (s *Server) authorize(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(auth[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func isLoopbackHostname(host string) bool {
	h := strings.TrimSpace(host)
	h = strings.Trim(h, "[]")
	if h == "" {
		return false
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func isLoopbackHost(hostPort string) bool {
	hp := strings.TrimSpace(hostPort)
	if hp == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(hp); err == nil {
		return isLoopbackHostname(h)
	}
	return isLoopbackHostname(hp)
}

func isAllowedOrigin(origin string) bool {
	o := strings.TrimSpace(origin)
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	return isLoopbackHostname(u.Hostname())
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// DNS Rebinding 防护：仅接受回环 Host 与空/回环 Origin（MCP 2025-03-26/06-18 规范）。
	if !isLoopbackHost(r.Host) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if !isAllowedOrigin(r.Header.Get("Origin")) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if !s.authorize(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	s.mu.Lock()
	sem := s.sem
	s.mu.Unlock()
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			http.Error(w, "too many concurrent requests", http.StatusTooManyRequests)
			return
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMCPBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}
	if req.Method == "notifications/initialized" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	switch req.Method {
	case "initialize":
		version := "1.0.0"
		if s.Version != "" {
			version = s.Version
		}
		// 协议版本协商：客户端请求了本服务端支持的版本时回显该版本，否则回退到基础版本。
		protocolVersion := "2024-11-05"
		var initParams struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &initParams) == nil {
			for _, supported := range []string{"2025-06-18", "2025-03-26", "2024-11-05"} {
				if initParams.ProtocolVersion == supported {
					protocolVersion = supported
					break
				}
			}
		}
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    "serval-mcp",
					"version": version,
				},
			},
		})
	case "ping":
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		})
	case "tools/list":
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": s.tools,
			},
		})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			writeRPC(w, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid params"},
			})
			return
		}
		if s.handler == nil {
			writeRPC(w, rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32603, Message: "handler unavailable"},
			})
			return
		}
		out, isErr := s.handler(r.Context(), params.Name, params.Arguments)
		// 若文本本身是 JSON 对象/数组，同步填入 structuredContent 方便客户端免解析；
		// 纯文本结果不受影响。structuredContent 在 MCP 规范中必须是 JSON 对象，
		// 部分客户端（如 OpenCode 按 record 校验）会因数组而整条拒绝工具结果，
		// 因此顶层数组包进 {"items": [...]}；文本内容保持原样，兼容按文本解析的客户端。
		var structured any
		if trimmed := strings.TrimSpace(out); strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var v any
			if json.Unmarshal([]byte(trimmed), &v) == nil {
				switch v.(type) {
				case map[string]any:
					structured = v
				case []any:
					structured = map[string]any{"items": v}
				}
			}
		}
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: ToolResult{
				Content:           []ToolContent{{Type: "text", Text: out}},
				StructuredContent: structured,
				IsError:           isErr,
			},
		})
	default:
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found"},
		})
	}
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
