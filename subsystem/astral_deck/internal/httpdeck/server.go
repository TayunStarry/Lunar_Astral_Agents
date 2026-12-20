// Package httpdeck exposes and consumes the deck/v1 contract over loopback HTTP.
package httpdeck

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"LunarSubsystem/AstralDeck/internal/backend"
	"LunarSubsystem/AstralDeck/internal/contract"
)

const defaultStreamPollInterval = 100 * time.Millisecond

// Server adapts a Backend to the deck/v1 HTTP surface.
type Server struct {
	Backend backend.Backend
	mux     *http.ServeMux

	// streamPollInterval controls how often an idle SSE stream checks the store.
	streamPollInterval time.Duration
}

func NewServer(b backend.Backend) *Server {
	s := &Server{Backend: b, mux: http.NewServeMux(), streamPollInterval: defaultStreamPollInterval}
	s.mux.HandleFunc("/healthz", s.handleHealth)
	s.mux.HandleFunc("/deck/v1/snapshot", s.handleSnapshot)
	s.mux.HandleFunc("/deck/v1/seq", s.handleSeq)
	s.mux.HandleFunc("/deck/v1/stream", s.handleStream)
	s.mux.HandleFunc("/deck/v1/logs", s.handleLogs)
	s.mux.HandleFunc("/deck/v1/exports", s.handleExports)
	s.mux.HandleFunc("/deck/v1/exports/", s.handleExportOne)
	s.mux.HandleFunc("/deck/v1/actions", s.handleAction)
	s.mux.HandleFunc("/deck/v1/config/preview", s.handleConfigPreview)
	s.mux.HandleFunc("/deck/v1/config/apply", s.handleConfigApply)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "contract": contract.SchemaVersion})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	snap, err := s.Backend.Snapshot(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleSeq(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	seq, err := s.Backend.LatestSeq(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"seq": seq})
}

// handleStream serves incremental log events as Server-Sent Events.
// GET /deck/v1/stream?from=S+1 emits every event whose seq > from - 1, then
// keeps following the store and sends periodic heartbeat comments.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	from := uint64(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			writeErr(w, http.StatusBadRequest, errors.New("from 必须是非负整数"))
			return
		}
		from = v
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, ": astral-deck stream from=%d\n\n", from)
	flusher.Flush()

	interval := s.streamPollInterval
	if interval <= 0 {
		interval = defaultStreamPollInterval
	}
	poll := time.NewTicker(interval)
	defer poll.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	lastSent := uint64(0)
	if from > 1 {
		lastSent = from - 1
	}
	drain := func() bool {
		for {
			q := contract.LogQuery{AfterSeq: lastSent, Limit: -1}
			res, err := s.Backend.QueryLogs(r.Context(), q)
			if err != nil {
				if r.Context().Err() != nil {
					return false
				}
				payload, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
				fmt.Fprintf(w, "event: error\ndata: %s\n\n", payload)
				flusher.Flush()
				return false
			}
			sent := 0
			for _, ev := range res.Items {
				if ev.Seq <= lastSent {
					continue
				}
				data, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", ev.Seq, data)
				lastSent = ev.Seq
				sent++
			}
			if sent > 0 {
				flusher.Flush()
			}
			if sent == 0 {
				return true
			}
		}
	}

	if !drain() {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-poll.C:
			if !drain() {
				return
			}
		case <-heartbeat.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var q contract.LogQuery
	if err := decodeBody(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Backend.QueryLogs(r.Context(), q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleExports(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		jobs, err := s.Backend.ListExports(r.Context())
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, jobs)
	case http.MethodPost:
		var spec contract.ExportSpec
		if err := decodeBody(r, &spec); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		job, err := s.Backend.StartExport(r.Context(), spec)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusAccepted, job)
	default:
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

func (s *Server) handleExportOne(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/deck/v1/exports/")
	if rest == "" {
		writeErr(w, http.StatusNotFound, errors.New("missing export id"))
		return
	}
	if strings.HasSuffix(rest, "/cancel") {
		id := strings.TrimSuffix(rest, "/cancel")
		if r.Method != http.MethodPost && r.Method != http.MethodDelete {
			writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if err := s.Backend.CancelExport(r.Context(), id); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	jobs, err := s.Backend.ListExports(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, j := range jobs {
		if j.ID == rest {
			writeJSON(w, http.StatusOK, j)
			return
		}
	}
	writeErr(w, http.StatusNotFound, fmt.Errorf("export not found: %s", rest))
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var req contract.ActionRequest
	if err := decodeBody(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Backend.Action(r.Context(), req)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleConfigPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var body struct {
		Drafts map[string]any `json:"drafts"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Backend.PreviewConfig(r.Context(), body.Drafts)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleConfigApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	var body struct {
		Drafts map[string]any `json:"drafts"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := s.Backend.ApplyConfig(r.Context(), body.Drafts)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func decodeBody(r *http.Request, out any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("请求体不是有效 JSON: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
}
