package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/genai-io/san/internal/tool"
	"github.com/genai-io/san/internal/tool/toolresult"
	"github.com/genai-io/sdk-go/pkg/ai"
	"github.com/pion/webrtc/v4"
)

const (
	dataChannelLabel    = "omnia"
	rpcChunkSize        = 12 * 1024
	maxRPCChunks        = 65536
	maxRPCMessageBytes  = 128 << 20
	defaultToolTimeout  = 5 * time.Minute
	iceGatherTimeout    = 5 * time.Second
	dataChannelOpenWait = 20 * time.Second
	offerHTTPTimeout    = 30 * time.Second
)

// RPC message types share one chunked JSON envelope in both directions.
const (
	rpcTypeToolRequest        = "tool_request"
	rpcTypeToolResponse       = "tool_response"
	rpcTypePermissionRequest  = "permission.request"
	rpcTypePermissionResponse = "permission.response"
	rpcTypePermissionResolved = "permission.resolved"
	rpcTypeTurnStatus         = "turn.status"
	rpcTypePromptSubmit       = "prompt.submit"
)

// ToolExecutor runs a named tool with JSON-decoded params in cwd.
type ToolExecutor func(ctx context.Context, toolName string, params map[string]any, cwd string) (toolresult.ToolResult, error)

// DefaultToolExecutor runs a remote-capable tool from the process-wide tool
// registry. Session-only and interactive tools (AskUserQuestion, Agent,
// AgentStop, SendMessage, Skill, Cron) are rejected.
func DefaultToolExecutor(ctx context.Context, toolName string, params map[string]any, cwd string) (toolresult.ToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return toolresult.ToolResult{}, err
	}
	name := strings.TrimSpace(toolName)
	if name == "" {
		return toolresult.ToolResult{}, errors.New("tool name is required")
	}
	t, ok := tool.Get(name)
	if !ok {
		return toolresult.ToolResult{}, fmt.Errorf("unknown tool: %s", name)
	}
	if !tool.IsRemoteCapableTool(t.Name()) {
		return toolresult.ToolResult{}, fmt.Errorf("tool %q cannot be run remotely", t.Name())
	}
	if params == nil {
		params = map[string]any{}
	}
	return t.Execute(ctx, params, cwd), nil
}

type wireToolResult struct {
	Success  bool                      `json:"success"`
	Output   string                    `json:"output,omitempty"`
	Error    string                    `json:"error,omitempty"`
	Metadata toolresult.ResultMetadata `json:"metadata"`
	Lines    []toolresult.ContentLine  `json:"lines,omitempty"`
	Images   []ai.Image                `json:"images,omitempty"`
	Details  json.RawMessage           `json:"details,omitempty"`
}

func toWireToolResult(res toolresult.ToolResult) wireToolResult {
	wr := wireToolResult{
		Success:  res.Success,
		Output:   res.Output,
		Error:    res.Error,
		Metadata: res.Metadata,
		Lines:    res.Lines,
		Images:   res.Images,
	}
	if res.Details != nil {
		if raw, err := json.Marshal(res.Details); err == nil {
			wr.Details = raw
		}
	}
	return wr
}

func fromWireToolResult(w wireToolResult) toolresult.ToolResult {
	res := toolresult.ToolResult{
		Success:  w.Success,
		Output:   w.Output,
		Error:    w.Error,
		Metadata: w.Metadata,
		Lines:    w.Lines,
		Images:   w.Images,
	}
	if len(w.Details) > 0 {
		res.Details = json.RawMessage(append([]byte(nil), w.Details...))
	}
	return res
}

type rpcMessage struct {
	Type   string          `json:"type"` // tool_request, tool_response, or a control type
	ID     string          `json:"id"`
	Tool   string          `json:"tool,omitempty"`
	Params map[string]any  `json:"params,omitempty"`
	Result *wireToolResult `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`

	// Remote-control fields. They reuse the same envelope and paired token.
	Summary  string         `json:"summary,omitempty"`
	Args     map[string]any `json:"args,omitempty"`
	Expires  int64          `json:"expires,omitempty"`
	Decision string         `json:"decision,omitempty"`
	Note     string         `json:"note,omitempty"`
	State    string         `json:"state,omitempty"`
	Text     string         `json:"text,omitempty"`
}

type wireChunk struct {
	ID    string `json:"id"`
	Seq   int    `json:"seq"`
	Total int    `json:"total"`
	Data  string `json:"data"` // base64 of the raw JSON slice
}

type rpcAssembly struct {
	total    int
	parts    [][]byte
	seen     []bool
	received int
	bytes    int
}

// peerConn wraps an open (or opening) WebRTC data channel with chunked JSON
// messaging and tool-call RPC handling.
type peerConn struct {
	pc          *webrtc.PeerConnection
	dc          *webrtc.DataChannel
	execCwd     string
	executor    ToolExecutor
	toolTimeout time.Duration
	onControl   func(*peerConn, rpcMessage)
	onOpen      func(*peerConn)
	onClose     func(*peerConn)

	ctx    context.Context
	cancel context.CancelFunc

	opened    chan struct{}
	openOnce  sync.Once
	closed    chan struct{}
	closeOnce sync.Once

	writeMu sync.Mutex

	recvMu     sync.Mutex
	assemblies map[string]*rpcAssembly

	pendingMu sync.Mutex
	pending   map[string]chan rpcMessage
	nextID    atomic.Uint64
}

func newPeerConn(pc *webrtc.PeerConnection, dc *webrtc.DataChannel, execCwd string, executor ToolExecutor, toolTimeout time.Duration, onControl func(*peerConn, rpcMessage), onOpen, onClose func(*peerConn)) *peerConn {
	ctx, cancel := context.WithCancel(context.Background())
	if executor == nil {
		executor = DefaultToolExecutor
	}
	if toolTimeout <= 0 {
		toolTimeout = defaultToolTimeout
	}
	p := &peerConn{
		pc:          pc,
		dc:          dc,
		execCwd:     execCwd,
		executor:    executor,
		toolTimeout: toolTimeout,
		onControl:   onControl,
		onOpen:      onOpen,
		onClose:     onClose,
		ctx:         ctx,
		cancel:      cancel,
		opened:      make(chan struct{}),
		closed:      make(chan struct{}),
		assemblies:  make(map[string]*rpcAssembly),
		pending:     make(map[string]chan rpcMessage),
	}
	dc.OnOpen(func() {
		p.openOnce.Do(func() {
			close(p.opened)
			if p.onOpen != nil {
				p.onOpen(p)
			}
		})
	})
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		p.handleFrame(msg.Data)
	})
	dc.OnClose(func() { p.close() })
	dc.OnError(func(error) { p.close() })
	return p
}

func (p *peerConn) close() {
	p.closeOnce.Do(func() {
		p.cancel()
		close(p.closed)
		dc, pc := p.dc, p.pc
		// Close underlying transport asynchronously so callbacks fired from
		// pion goroutines cannot deadlock against closeOnce.
		go func() {
			if dc != nil {
				_ = dc.Close()
			}
			if pc != nil {
				_ = pc.Close()
			}
		}()
		if p.onClose != nil {
			p.onClose(p)
		}
		p.pendingMu.Lock()
		p.pending = make(map[string]chan rpcMessage)
		p.pendingMu.Unlock()
		p.recvMu.Lock()
		p.assemblies = make(map[string]*rpcAssembly)
		p.recvMu.Unlock()
	})
}

func (p *peerConn) sendMessage(msg rpcMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("encode remote message: %w", err)
	}
	id := msg.ID
	if id == "" {
		id = strconv.FormatUint(p.nextID.Add(1), 10)
	}
	return p.sendPayload(id, payload)
}

// sendControl chunks a control message under a fresh correlation ID so a
// permission ID can be reused by a request and its later resolution without
// colliding with in-flight tool calls.
func (p *peerConn) sendControl(msg rpcMessage) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("encode remote control message: %w", err)
	}
	return p.sendPayload("ctl-"+strconv.FormatUint(p.nextID.Add(1), 10), payload)
}

func (p *peerConn) sendPermissionRequest(req PermissionRequest) error {
	return p.sendControl(rpcMessage{
		Type:    rpcTypePermissionRequest,
		ID:      req.ID,
		Tool:    req.Tool,
		Summary: req.Summary,
		Args:    req.Args,
		Expires: req.Expires,
	})
}

func (p *peerConn) sendPermissionResponse(resp PermissionResponse) error {
	return p.sendControl(rpcMessage{
		Type:     rpcTypePermissionResponse,
		ID:       resp.ID,
		Decision: resp.Decision,
		Note:     resp.Note,
	})
}

func (p *peerConn) sendPermissionResolved(res PermissionResolved) error {
	return p.sendControl(rpcMessage{
		Type:     rpcTypePermissionResolved,
		ID:       res.ID,
		Decision: res.Decision,
		Note:     res.Note,
	})
}

func (p *peerConn) sendTurnStatus(status TurnStatus) error {
	return p.sendControl(rpcMessage{
		Type:    rpcTypeTurnStatus,
		State:   status.State,
		Summary: status.Summary,
	})
}

func (p *peerConn) sendPromptSubmit(text string) error {
	return p.sendControl(rpcMessage{Type: rpcTypePromptSubmit, Text: text})
}

// sendPayload chunks a logical JSON payload into ~12KB base64 frames and
// writes them sequentially over the data channel.
func (p *peerConn) sendPayload(msgID string, payload []byte) error {
	total := (len(payload) + rpcChunkSize - 1) / rpcChunkSize
	if total == 0 {
		total = 1
	}
	if len(payload) > maxRPCMessageBytes {
		return fmt.Errorf("remote message too large: %d bytes", len(payload))
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	select {
	case <-p.closed:
		return errors.New("remote connection closed")
	default:
	}
	for seq := 0; seq < total; seq++ {
		start := seq * rpcChunkSize
		end := start + rpcChunkSize
		if end > len(payload) {
			end = len(payload)
		}
		frame, err := json.Marshal(wireChunk{
			ID:    msgID,
			Seq:   seq,
			Total: total,
			Data:  base64.StdEncoding.EncodeToString(payload[start:end]),
		})
		if err != nil {
			return fmt.Errorf("encode remote chunk: %w", err)
		}
		if err := p.dc.SendText(string(frame)); err != nil {
			return err
		}
	}
	return nil
}

func (p *peerConn) handleFrame(data []byte) {
	select {
	case <-p.closed:
		return
	default:
	}
	var frame wireChunk
	if err := json.Unmarshal(data, &frame); err != nil {
		return
	}
	if frame.ID == "" || frame.Total <= 0 || frame.Total > maxRPCChunks || frame.Seq < 0 || frame.Seq >= frame.Total {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(frame.Data)
	if err != nil {
		return
	}
	p.recvMu.Lock()
	asm := p.assemblies[frame.ID]
	if asm == nil {
		asm = &rpcAssembly{
			total: frame.Total,
			parts: make([][]byte, frame.Total),
			seen:  make([]bool, frame.Total),
		}
		p.assemblies[frame.ID] = asm
	}
	if asm.total != frame.Total {
		delete(p.assemblies, frame.ID)
		p.recvMu.Unlock()
		return
	}
	if !asm.seen[frame.Seq] {
		asm.seen[frame.Seq] = true
		asm.parts[frame.Seq] = raw
		asm.received++
		asm.bytes += len(raw)
	}
	if asm.bytes > maxRPCMessageBytes {
		delete(p.assemblies, frame.ID)
		p.recvMu.Unlock()
		return
	}
	if asm.received < asm.total {
		p.recvMu.Unlock()
		return
	}
	payload := make([]byte, 0, asm.bytes)
	for _, part := range asm.parts {
		payload = append(payload, part...)
	}
	delete(p.assemblies, frame.ID)
	p.recvMu.Unlock()

	var msg rpcMessage
	if err := json.Unmarshal(payload, &msg); err != nil {
		return
	}
	p.handleRPC(msg)
}

func (p *peerConn) handleRPC(msg rpcMessage) {
	switch msg.Type {
	case rpcTypeToolResponse:
		p.pendingMu.Lock()
		ch := p.pending[msg.ID]
		if ch != nil {
			delete(p.pending, msg.ID)
		}
		p.pendingMu.Unlock()
		if ch != nil {
			select {
			case ch <- msg:
			default:
			}
		}
	case rpcTypeToolRequest:
		if msg.ID == "" {
			return
		}
		go p.handleToolRequest(msg)
	case rpcTypePermissionRequest, rpcTypePermissionResponse, rpcTypePermissionResolved, rpcTypeTurnStatus, rpcTypePromptSubmit:
		p.handleControl(msg)
	}
}

// handleControl forwards a remote-control message to the paired-side owner.
// The owner re-checks that this peer is still paired before acting on it.
func (p *peerConn) handleControl(msg rpcMessage) {
	select {
	case <-p.closed:
		return
	default:
	}
	if p.onControl == nil {
		return
	}
	p.onControl(p, msg)
}

func (p *peerConn) handleToolRequest(msg rpcMessage) {
	select {
	case <-p.closed:
		return
	default:
	}
	ctx, cancel := context.WithTimeout(p.ctx, p.toolTimeout)
	defer cancel()
	res, err := p.executor(ctx, msg.Tool, msg.Params, p.execCwd)
	if err != nil {
		_ = p.sendMessage(rpcMessage{Type: rpcTypeToolResponse, ID: msg.ID, Error: err.Error()})
		return
	}
	wr := toWireToolResult(res)
	_ = p.sendMessage(rpcMessage{Type: rpcTypeToolResponse, ID: msg.ID, Result: &wr})
}

func (p *peerConn) callTool(ctx context.Context, toolName string, params map[string]any) (toolresult.ToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(toolName) == "" {
		return toolresult.ToolResult{}, errors.New("tool name is required")
	}
	select {
	case <-p.closed:
		return toolresult.ToolResult{}, errors.New("remote connection closed")
	default:
	}
	id := strconv.FormatUint(p.nextID.Add(1), 10)
	ch := make(chan rpcMessage, 1)
	p.pendingMu.Lock()
	select {
	case <-p.closed:
		p.pendingMu.Unlock()
		return toolresult.ToolResult{}, errors.New("remote connection closed")
	default:
	}
	p.pending[id] = ch
	p.pendingMu.Unlock()
	defer func() {
		p.pendingMu.Lock()
		delete(p.pending, id)
		p.pendingMu.Unlock()
	}()

	callCtx := ctx
	cancel := func() {}
	if p.toolTimeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, p.toolTimeout)
	}
	defer cancel()

	payload, err := json.Marshal(rpcMessage{Type: rpcTypeToolRequest, ID: id, Tool: toolName, Params: params})
	if err != nil {
		return toolresult.ToolResult{}, fmt.Errorf("encode remote tool request: %w", err)
	}
	if err := p.sendPayload(id, payload); err != nil {
		return toolresult.ToolResult{}, fmt.Errorf("send remote tool request: %w", err)
	}
	select {
	case msg := <-ch:
		if msg.Error != "" {
			return toolresult.ToolResult{}, errors.New(msg.Error)
		}
		if msg.Result == nil {
			return toolresult.ToolResult{}, errors.New("remote tool response did not include a result")
		}
		return fromWireToolResult(*msg.Result), nil
	case <-callCtx.Done():
		return toolresult.ToolResult{}, callCtx.Err()
	case <-p.closed:
		return toolresult.ToolResult{}, errors.New("remote connection closed")
	}
}
