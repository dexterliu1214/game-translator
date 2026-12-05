//go:build darwin

package translate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

type helperRequest struct {
	ID     int      `json:"id"`
	Cmd    string   `json:"cmd"`
	Source string   `json:"source"`
	Target string   `json:"target"`
	Texts  []string `json:"texts,omitempty"`
}

type helperResponse struct {
	ID           int      `json:"id"`
	Status       string   `json:"status,omitempty"`
	Partial      bool     `json:"partial,omitempty"`
	Done         bool     `json:"done,omitempty"`
	Index        int      `json:"index,omitempty"`
	Text         string   `json:"text,omitempty"`
	Translations []string `json:"translations,omitempty"`
	Error        string   `json:"error,omitempty"`
	ErrorCode    string   `json:"errorCode,omitempty"`
}

// AppleTranslator manages the bundled Swift translator-helper process with multiplexed
// JSON Lines IPC supporting progressive streaming and instant cancellation.
type AppleTranslator struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	nextID     int
	helperPath string
	pending    map[int]chan helperResponse
	closed     bool
}

func NewAppleTranslator() (*AppleTranslator, error) {
	helperPath, err := findHelperBinary()
	if err != nil {
		return nil, err
	}
	t := &AppleTranslator{
		helperPath: helperPath,
		pending:    make(map[int]chan helperResponse),
	}
	if err := t.startLocked(); err != nil {
		return nil, err
	}
	return t, nil
}

func findHelperBinary() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		candidate := filepath.Join(dir, "translator-helper")
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	cwd, _ := os.Getwd()
	candidates := []string{
		filepath.Join(cwd, "build", "translator-helper"),
		filepath.Join(cwd, "build", "GameTranslator.app", "Contents", "MacOS", "translator-helper"),
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", errors.New("找不到 translator-helper，請先執行 make build 編譯")
}

func (t *AppleTranslator) startLocked() error {
	cmd := exec.Command(t.helperPath)
	cmd.Stderr = os.Stderr

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("helper stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("helper stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start translator-helper: %w", err)
	}

	t.cmd = cmd
	t.stdin = stdin

	go t.readLoop(cmd, stdout)
	return nil
}

func (t *AppleTranslator) readLoop(cmd *exec.Cmd, stdout io.ReadCloser) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		var resp helperResponse
		if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
			continue
		}
		t.mu.Lock()
		ch, ok := t.pending[resp.ID]
		if ok {
			select {
			case ch <- resp:
			default:
			}
			if resp.Done || !resp.Partial {
				delete(t.pending, resp.ID)
				close(ch)
			}
		}
		t.mu.Unlock()
	}

	_ = cmd.Wait()

	// Unblock any waiting callers if helper exited unexpectedly.
	t.mu.Lock()
	if t.cmd == cmd {
		t.cmd = nil
		t.stdin = nil
		for id, ch := range t.pending {
			close(ch)
			delete(t.pending, id)
		}
	}
	t.mu.Unlock()
}

func (t *AppleTranslator) sendLocked(req helperRequest, ch chan helperResponse) error {
	if t.closed {
		return errors.New("translator closed")
	}
	if t.cmd == nil || t.stdin == nil {
		if err := t.startLocked(); err != nil {
			return err
		}
	}
	if ch != nil {
		t.pending[req.ID] = ch
	}
	payload, err := json.Marshal(req)
	if err != nil {
		if ch != nil {
			delete(t.pending, req.ID)
		}
		return err
	}
	payload = append(payload, '\n')
	if _, err := t.stdin.Write(payload); err != nil {
		if ch != nil {
			delete(t.pending, req.ID)
		}
		return err
	}
	return nil
}

func (t *AppleTranslator) sendCancel() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.stdin == nil || t.closed {
		return
	}
	_, _ = t.stdin.Write([]byte("{\"id\":0,\"cmd\":\"cancel\",\"source\":\"\",\"target\":\"\"}\n"))
}

func (t *AppleTranslator) TranslateBatch(ctx context.Context, sourceLang, targetLang string, texts []string) ([]string, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([]string, len(texts))
	copy(out, texts)
	err := t.TranslateStream(ctx, sourceLang, targetLang, texts, func(index int, translated string) {
		if index >= 0 && index < len(out) {
			out[index] = translated
		}
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (t *AppleTranslator) TranslateStream(
	ctx context.Context,
	sourceLang, targetLang string,
	texts []string,
	onItem func(index int, translated string),
) error {
	if len(texts) == 0 {
		return nil
	}

	ch := make(chan helperResponse, len(texts)+4)
	t.mu.Lock()
	t.nextID++
	reqID := t.nextID
	err := t.sendLocked(helperRequest{
		ID:     reqID,
		Cmd:    "translate_stream",
		Source: sourceLang,
		Target: targetLang,
		Texts:  texts,
	}, ch)
	t.mu.Unlock()
	if err != nil {
		return err
	}

	defer func() {
		t.mu.Lock()
		delete(t.pending, reqID)
		t.mu.Unlock()
	}()

	for {
		select {
		case <-ctx.Done():
			t.sendCancel()
			return ctx.Err()
		case resp, ok := <-ch:
			if !ok {
				return errors.New("離線翻譯服務中斷")
			}
			if resp.Error != "" {
				return errors.New(resp.Error)
			}
			if resp.Partial && onItem != nil {
				onItem(resp.Index, resp.Text)
			}
			if resp.Done {
				return nil
			}
		}
	}
}

func (t *AppleTranslator) CheckAvailability(ctx context.Context, sourceLang, targetLang string) (string, error) {
	ch := make(chan helperResponse, 2)
	t.mu.Lock()
	t.nextID++
	reqID := t.nextID
	err := t.sendLocked(helperRequest{
		ID:     reqID,
		Cmd:    "check",
		Source: sourceLang,
		Target: targetLang,
	}, ch)
	t.mu.Unlock()
	if err != nil {
		return "", err
	}

	defer func() {
		t.mu.Lock()
		delete(t.pending, reqID)
		t.mu.Unlock()
	}()

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case resp, ok := <-ch:
		if !ok {
			return "", io.EOF
		}
		if resp.Error != "" {
			return "", errors.New(resp.Error)
		}
		return resp.Status, nil
	}
}

func (t *AppleTranslator) Close() error {
	t.mu.Lock()
	t.closed = true
	stdin := t.stdin
	t.stdin = nil
	t.mu.Unlock()

	if stdin != nil {
		_, _ = stdin.Write([]byte("{\"id\":0,\"cmd\":\"quit\",\"source\":\"\",\"target\":\"\"}\n"))
		_ = stdin.Close()
	}
	return nil
}
