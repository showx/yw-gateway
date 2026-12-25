package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A profile is a private CODEX_HOME created solely for a channel. Codex owns
// refresh credentials. Only the native HTTP transport uses an access token
// for the current request, never the employee client or admin UI.
func profileDir(id string) (string, error) {
	if b, err := hex.DecodeString(id); err != nil || len(b) != 24 || id != strings.ToLower(id) {
		return "", errors.New("无效的授权目录")
	}
	base, err := filepath.Abs(filepath.Join(".private", "chatgpt"))
	if err != nil {
		return "", err
	}
	return filepath.Join(base, id), nil
}
func createProfile() (string, error) {
	id := hex.EncodeToString(random(24))
	dir, err := profileDir(id)
	if err != nil {
		return "", err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return "", err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	if err = os.WriteFile(filepath.Join(dir, ".yw-managed"), []byte(id), 0600); err != nil {
		return "", err
	}
	return id, nil
}
func discardProfile(id string) {
	dir, err := profileDir(id)
	if err != nil {
		return
	}
	marker, err := os.ReadFile(filepath.Join(dir, ".yw-managed"))
	if err != nil || string(marker) != id {
		return
	}
	root, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return
	}
	defer root.Close()
	for i := 0; i < 5; i++ {
		if root.RemoveAll(id) == nil {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

type rpcEvent struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}
type codexMessage struct {
	rpcEvent
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}
type codexRPC struct {
	cmd         *exec.Cmd
	input       io.WriteCloser
	scan        *bufio.Scanner
	seq         int
	queue       []rpcEvent
	clientTools bool
	closeOnce   sync.Once
	cancel      context.CancelFunc
}

func (p *codexRPC) Close() {
	p.closeOnce.Do(func() {
		p.input.Close()
		force := time.AfterFunc(1200*time.Millisecond, p.cancel)
		_ = p.cmd.Wait()
		force.Stop()
		p.cancel()
		os.RemoveAll(p.cmd.Dir)
	})
}
func (p *codexRPC) read() (codexMessage, error) {
	var m codexMessage
	if !p.scan.Scan() {
		return m, errors.New("Codex 连接已关闭或超时")
	}
	if err := json.Unmarshal(p.scan.Bytes(), &m); err != nil {
		return m, errors.New("Codex 返回了无效消息")
	}
	if m.Method == "item/tool/call" && p.clientTools && len(m.ID) != 0 && string(m.ID) != "null" {
		// Pass the request to the isolated relay. Never answer it with
		// success, run the tool, or forward the private RPC ID.
		return m, nil
	}
	if m.Method == "item/tool/call" && len(m.ID) == 0 {
		return m, errChatIsolation
	}
	if m.Method != "" && len(m.ID) != 0 {
		// No other request from the child is permitted, including approvals.
		_ = json.NewEncoder(p.input).Encode(map[string]any{"id": m.ID, "error": map[string]any{"code": -32601, "message": "Unsupported operation"}})
		return m, errors.New("Codex 请求了未开放的操作")
	}
	return m, nil
}

func (p *codexRPC) enableClientTools() { p.clientTools = true }

// A dynamic call blocks the turn pending a client reply. Interrupt it instead
// of replying. During shutdown App Server may report the model's actual usage.
func (p *codexRPC) interruptToolTurn(thread, turn string) []rpcEvent {
	force := time.AfterFunc(time.Second, p.cancel)
	defer force.Stop()
	_ = p.Call("turn/interrupt", map[string]string{"threadId": thread, "turnId": turn}, nil)
	return p.queue
}
func (p *codexRPC) Call(method string, params any, result any) error {
	p.seq++
	msg := map[string]any{"id": p.seq, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := json.NewEncoder(p.input).Encode(msg); err != nil {
		return errors.New("Codex 服务不可用")
	}
	for {
		m, err := p.read()
		if err != nil {
			return err
		}
		if m.Method != "" {
			if len(p.queue) > 512 {
				return errors.New("Codex 通知过多")
			}
			p.queue = append(p.queue, m.rpcEvent)
			continue
		}
		if string(m.ID) != fmt.Sprint(p.seq) {
			continue
		}
		if len(m.Error) > 0 && string(m.Error) != "null" {
			return fmt.Errorf("Codex 未能完成 %s", method)
		}
		if result != nil && json.Unmarshal(m.Result, result) != nil {
			return errors.New("Codex 结果格式错误")
		}
		return nil
	}
}
func (p *codexRPC) Next() (rpcEvent, error) {
	if len(p.queue) > 0 {
		e := p.queue[0]
		p.queue = p.queue[1:]
		return e, nil
	}
	for {
		m, err := p.read()
		if err != nil {
			return rpcEvent{}, err
		}
		if m.Method != "" {
			return m.rpcEvent, nil
		}
	}
}
func codexEnv(dir string) []string {
	// Do not inherit provider keys, user-specific Codex settings or tool secrets.
	env := []string{"CODEX_HOME=" + dir}
	for _, key := range []string{"PATH", "SystemRoot", "COMSPEC", "LOCALAPPDATA", "APPDATA", "USERPROFILE", "HOME", "TMP", "TEMP", "TMPDIR", "LANG", "PATHEXT", "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if v := os.Getenv(key); v != "" {
			env = append(env, key+"="+v)
		}
	}
	// Give the CLI the local proxy up front instead of waiting for its
	// direct connection to time out. Never change the gateway's environment.
	if os.Getenv("HTTPS_PROXY") == "" && os.Getenv("HTTP_PROXY") == "" && os.Getenv("ALL_PROXY") == "" {
		if proxy := codexLocalProxy(); proxy != "" {
			env = append(env, "HTTPS_PROXY="+proxy, "HTTP_PROXY="+proxy, "ALL_PROXY="+proxy)
			if os.Getenv("NO_PROXY") == "" {
				env = append(env, "NO_PROXY=localhost,127.0.0.1,::1")
			}
		}
	}
	return env
}

var errMissingProfile = errors.New("渠道授权目录缺失，请重新授权")

func openCodex(parent context.Context, profile string) (*codexRPC, error) {
	if profile == "" {
		return nil, errMissingProfile
	}
	home, err := profileDir(profile)
	if err != nil {
		return nil, err
	}
	if marker, e := os.ReadFile(filepath.Join(home, ".yw-managed")); os.IsNotExist(e) {
		return nil, errMissingProfile
	} else if e != nil || string(marker) != profile {
		return nil, errors.New("无法验证渠道授权目录，请检查目录和权限")
	}
	path, err := codexExecutable()
	if err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp("", "yw-codex-")
	if err != nil {
		return nil, errors.New("无法创建隔离工作目录")
	}
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, path, "app-server", "--listen", "stdio://",
		"-c", `cli_auth_credentials_store="file"`, "-c", `sandbox_mode="read-only"`, "-c", `approval_policy="never"`,
		"-c", `web_search="disabled"`, "-c", `history.persistence="none"`,
		"-c", "features.shell_tool=false", "-c", "features.unified_exec=false", "-c", "features.plugins=false",
		"-c", "features.multi_agent=false", "-c", "features.apps=false", "-c", "features.shell_snapshot=false",
		"-c", "include_environment_context=false", "-c", "project_doc_max_bytes=0", "-c", "features.skip_host_skill_discovery=true",
		"-c", "features.hooks=false", "-c", "features.browser_use=false", "-c", "features.computer_use=false",
		"-c", "features.js_repl=false", "-c", "features.code_mode=false", "-c", "features.image_generation=false",
		"-c", "features.memories=false", "-c", "features.memory_tool=false", "-c", "features.view_image=false")
	cmd.Dir = scratch
	cmd.Env = codexEnv(home)
	hideConsole(cmd)
	fail := func() (*codexRPC, error) {
		cancel()
		os.RemoveAll(scratch)
		return nil, errors.New("无法启动 Codex CLI，请检查版本及权限")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return fail()
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fail()
	}
	if err = cmd.Start(); err != nil {
		return fail()
	}
	p := &codexRPC{cmd: cmd, input: in, scan: bufio.NewScanner(out), cancel: cancel}
	p.scan.Buffer(make([]byte, 32<<10), 16<<20)
	options := map[string]any{"clientInfo": map[string]string{"name": "yw_gateway", "title": "YW Gateway", "version": "1.1.0"}, "capabilities": map[string]bool{"experimentalApi": true}}
	if err = p.Call("initialize", options, nil); err != nil {
		p.Close()
		return nil, errors.New("Codex 启动失败，请检查 CLI 版本和配置")
	}
	if _, err = fmt.Fprintln(in, `{"method":"initialized"}`); err != nil {
		p.Close()
		return nil, errors.New("Codex 会话初始化失败")
	}
	return p, nil
}
