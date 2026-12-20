package httpdeck

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"LunarSubsystem/AstralDeck/internal/contract"
)

// HTTP is the deck/v1 network client used by the TUI in gateway mode.
type HTTP struct {
	base string
	hc   *http.Client
}

func NewHTTP(base string) *HTTP {
	return &HTTP{
		base: strings.TrimRight(base, "/"),
		hc:   &http.Client{Timeout: 4 * time.Second},
	}
}

func (c *HTTP) Close() error { return nil }

func (c *HTTP) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error != "" {
			return fmt.Errorf("gateway %d: %s", resp.StatusCode, e.Error)
		}
		return fmt.Errorf("gateway %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("解析 gateway 响应失败: %w", err)
		}
	}
	return nil
}

func (c *HTTP) Snapshot(ctx context.Context) (contract.Snapshot, error) {
	var out contract.Snapshot
	err := c.do(ctx, http.MethodGet, "/deck/v1/snapshot", nil, &out)
	return out, err
}

func (c *HTTP) LatestSeq(ctx context.Context) (uint64, error) {
	var out struct {
		Seq uint64 `json:"seq"`
	}
	err := c.do(ctx, http.MethodGet, "/deck/v1/seq", nil, &out)
	return out.Seq, err
}

func (c *HTTP) QueryLogs(ctx context.Context, q contract.LogQuery) (contract.LogQueryResult, error) {
	var out contract.LogQueryResult
	err := c.do(ctx, http.MethodPost, "/deck/v1/logs", q, &out)
	return out, err
}

func (c *HTTP) StartExport(ctx context.Context, spec contract.ExportSpec) (contract.ExportJob, error) {
	var out contract.ExportJob
	err := c.do(ctx, http.MethodPost, "/deck/v1/exports", spec, &out)
	return out, err
}

func (c *HTTP) ListExports(ctx context.Context) ([]contract.ExportJob, error) {
	var out []contract.ExportJob
	err := c.do(ctx, http.MethodGet, "/deck/v1/exports", nil, &out)
	if out == nil {
		out = []contract.ExportJob{}
	}
	return out, err
}

func (c *HTTP) CancelExport(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/deck/v1/exports/"+id+"/cancel", nil, nil)
}

func (c *HTTP) PreviewConfig(ctx context.Context, drafts map[string]any) (contract.ConfigPreview, error) {
	var out contract.ConfigPreview
	err := c.do(ctx, http.MethodPost, "/deck/v1/config/preview", map[string]any{"drafts": drafts}, &out)
	return out, err
}

func (c *HTTP) ApplyConfig(ctx context.Context, drafts map[string]any) (contract.ConfigApplyResult, error) {
	var out contract.ConfigApplyResult
	err := c.do(ctx, http.MethodPost, "/deck/v1/config/apply", map[string]any{"drafts": drafts}, &out)
	return out, err
}

func (c *HTTP) Action(ctx context.Context, req contract.ActionRequest) (contract.ActionResult, error) {
	var out contract.ActionResult
	err := c.do(ctx, http.MethodPost, "/deck/v1/actions", req, &out)
	return out, err
}

// Stream follows GET /deck/v1/stream?from=<from>. It invokes onEvent for
// every SSE "log" event until ctx is cancelled or the server closes/fails.
// The streaming request intentionally uses a client without a global timeout.
func (c *HTTP) Stream(ctx context.Context, from uint64, onEvent func(contract.LogEvent)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/deck/v1/stream?from=%d", c.base, from), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	sc := &http.Client{Transport: c.hc.Transport}
	resp, err := sc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Error != "" {
			return fmt.Errorf("gateway %d: %s", resp.StatusCode, e.Error)
		}
		return fmt.Errorf("gateway %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	reader := bufio.NewReaderSize(resp.Body, 64*1024)
	eventName := ""
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return nil
			}
			return err
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			eventName = ""
		case strings.HasPrefix(line, ":"):
			// heartbeat/comment
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			switch eventName {
			case "", "log":
				var ev contract.LogEvent
				if json.Unmarshal([]byte(data), &ev) == nil && ev.Seq > 0 {
					if onEvent != nil {
						onEvent(ev)
					}
				}
			case "error":
				var e struct {
					Error string `json:"error"`
				}
				if json.Unmarshal([]byte(data), &e) == nil && e.Error != "" {
					return errors.New("stream: " + e.Error)
				}
				return errors.New("stream: upstream error")
			}
		}
	}
}
