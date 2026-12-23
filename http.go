package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/dist
var webFiles embed.FS

type Config struct {
	MaxUpload      int64
	MaxDownloads   int
	UploadsEnabled bool
	BehindProxy    bool
	CreatesPerHour int64
	BytesPerHour   int64
	ReadsPerHour   int64
	MissesPerHour  int64
	ReportsPerHour int64
}

type Server struct {
	store *Store
	cfg   Config
	limit limiter
	// nil when alerts are off.
	alerts *Alerter
}

// limiter counts per address in memory only and forgets everything each hour.
type limiter struct {
	mu     sync.Mutex
	window int64
	used   map[string]int64
}

func (l *limiter) allow(key string, cost, limit int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := time.Now().Unix() / 3600; now != l.window || l.used == nil {
		l.window, l.used = now, map[string]int64{}
	}
	if l.used[key]+cost > limit {
		return false
	}
	l.used[key] += cost
	return true
}

func (s *Server) client(r *http.Request) string {
	raw := r.RemoteAddr
	if s.cfg.BehindProxy {
		// Caddy replaces this header, so the last entry is the real peer.
		parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		raw = strings.TrimSpace(parts[len(parts)-1])
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil {
		ap, err := netip.ParseAddrPort(raw)
		if err != nil {
			return "unknown"
		}
		addr = ap.Addr()
	}
	addr = addr.Unmap()
	if addr.Is6() {
		p, _ := addr.WithZone("").Prefix(64)
		return p.String()
	}
	return addr.String()
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func problem(w http.ResponseWriter, code int, name string) {
	reply(w, code, map[string]string{"error": name})
}

// fail maps errors to responses. Log lines carry the operation only, never IDs or addresses.
func fail(w http.ResponseWriter, op string, err error) {
	switch {
	case errors.Is(err, errGone):
		problem(w, http.StatusNotFound, "gone")
	case errors.Is(err, errPassword):
		problem(w, http.StatusUnauthorized, "password_required")
	case errors.Is(err, errFull):
		problem(w, http.StatusInsufficientStorage, "full")
	case errors.Is(err, errIncomplete):
		problem(w, http.StatusConflict, "incomplete")
	case errors.Is(err, errBadChunk):
		problem(w, http.StatusBadRequest, "bad_chunk")
	default:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, io.ErrUnexpectedEOF) {
			serverErrors.Add(1)
			slog.Error("request failed", "op", op)
		}
		problem(w, http.StatusInternalServerError, "server")
	}
}

func bearer(r *http.Request) string {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(t) != 43 {
		return ""
	}
	return t
}

func decodeHash(s string) ([]byte, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return b, err == nil && len(b) == 32
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	paused, err := s.store.UploadsPaused(r.Context())
	if err != nil {
		fail(w, "create", err)
		return
	}
	if paused || !s.cfg.UploadsEnabled {
		problem(w, http.StatusServiceUnavailable, "uploads_paused")
		return
	}
	var in struct {
		Size         int64  `json:"size"`
		Meta         []byte `json:"meta"`
		AccessHash   string `json:"access_hash"`
		LinkHash     string `json:"link_hash"`
		DeleteHash   string `json:"delete_hash"`
		MaxDownloads int    `json:"max_downloads"`
		TTL          int    `json:"ttl_seconds"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		problem(w, http.StatusBadRequest, "bad_request")
		return
	}
	access, ok1 := decodeHash(in.AccessHash)
	del, ok2 := decodeHash(in.DeleteHash)
	var link []byte
	ok3 := true
	if in.LinkHash != "" {
		link, ok3 = decodeHash(in.LinkHash)
		ok3 = ok3 && !bytes.Equal(link, access)
	}
	if !ok1 || !ok2 || !ok3 || in.Size < 0 || len(in.Meta) != metaSize ||
		in.MaxDownloads < 1 || in.MaxDownloads > s.cfg.MaxDownloads || in.TTL < 60 || in.TTL > 604800 {
		problem(w, http.StatusBadRequest, "bad_request")
		return
	}
	if in.Size > s.cfg.MaxUpload {
		problem(w, http.StatusRequestEntityTooLarge, "too_large")
		return
	}
	who := s.client(r)
	if !s.limit.allow("create "+who, 1, s.cfg.CreatesPerHour) || !s.limit.allow("bytes "+who, in.Size, s.cfg.BytesPerHour) {
		problem(w, http.StatusTooManyRequests, "slow_down")
		return
	}
	id, token, err := s.store.Create(r.Context(), NewUpload{
		Size: in.Size, Meta: in.Meta, AccessHash: access, LinkHash: link, DeleteHash: del, MaxDownloads: in.MaxDownloads, TTL: in.TTL})
	if err != nil {
		fail(w, "create", err)
		return
	}
	reply(w, http.StatusCreated, map[string]string{"id": id, "upload_token": token})
}

func (s *Server) putChunk(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		problem(w, http.StatusBadRequest, "bad_chunk")
		return
	}
	body := http.MaxBytesReader(w, r.Body, chunkSize+chunkOverhead)
	if err := s.store.PutChunk(r.Context(), r.PathValue("id"), bearer(r), n, r.ContentLength, body); err != nil {
		fail(w, "put chunk", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) complete(w http.ResponseWriter, r *http.Request) {
	expires, err := s.store.Complete(r.Context(), r.PathValue("id"), bearer(r))
	if err != nil {
		fail(w, "complete", err)
		return
	}
	uploadsDone.Add(1)
	reply(w, http.StatusOK, map[string]time.Time{"expires_at": expires})
}

// tokens wraps handlers that check a file token, and slows down password guessing.
func (s *Server) tokens(h func(w http.ResponseWriter, r *http.Request) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := "miss " + s.client(r)
		if !s.limit.allow(key, 0, s.cfg.MissesPerHour-1) {
			problem(w, http.StatusTooManyRequests, "slow_down")
			return
		}
		if errors.Is(h(w, r), errGone) {
			s.limit.allow(key, 1, s.cfg.MissesPerHour)
		}
	}
}

func (s *Server) info(w http.ResponseWriter, r *http.Request) error {
	f, err := s.store.Info(r.Context(), r.PathValue("id"), bearer(r))
	if err != nil {
		fail(w, "info", err)
		return err
	}
	reply(w, http.StatusOK, f)
	return nil
}

func (s *Server) startDownload(w http.ResponseWriter, r *http.Request) error {
	token, err := s.store.StartDownload(r.Context(), r.PathValue("id"), bearer(r))
	if err != nil {
		fail(w, "start download", err)
		return err
	}
	downloadsDone.Add(1)
	reply(w, http.StatusCreated, map[string]string{"session": token})
	return nil
}

func (s *Server) getChunk(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil {
		problem(w, http.StatusBadRequest, "bad_chunk")
		return
	}
	f, size, err := s.store.OpenChunk(r.Context(), r.PathValue("id"), bearer(r), n)
	if err != nil {
		fail(w, "get chunk", err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	_, _ = io.Copy(w, f)
}

func (s *Server) finish(w http.ResponseWriter, r *http.Request) {
	if err := s.store.FinishDownload(r.Context(), r.PathValue("id"), bearer(r)); err != nil {
		fail(w, "finish download", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Delete(r.Context(), r.PathValue("id"), bearer(r)); err != nil {
		fail(w, "delete", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) Handler() http.Handler {
	dist, err := fs.Sub(webFiles, "web/dist")
	if err != nil {
		panic(err)
	}
	page := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, dist, name)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", page("upload.html"))
	mux.HandleFunc("GET /{id}", func(w http.ResponseWriter, r *http.Request) {
		if !idPattern.MatchString(r.PathValue("id")) {
			http.NotFound(w, r)
			return
		}
		page("download.html")(w, r)
	})
	mux.HandleFunc("GET /d/{id}", page("delete.html"))
	mux.HandleFunc("GET /report", page("report.html"))
	mux.Handle("GET /assets/", http.FileServerFS(dist))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.db.Ping(r.Context()); err != nil {
			problem(w, http.StatusServiceUnavailable, "database")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	api := func(pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if id := r.PathValue("id"); id != "" && !idPattern.MatchString(id) {
				problem(w, http.StatusNotFound, "gone")
				return
			}
			if !s.limit.allow("request "+s.client(r), 1, s.cfg.ReadsPerHour) {
				problem(w, http.StatusTooManyRequests, "slow_down")
				return
			}
			h(w, r)
		})
	}
	api("POST /api/v1/uploads", s.create)
	api("PUT /api/v1/uploads/{id}/chunks/{n}", s.putChunk)
	api("POST /api/v1/uploads/{id}/complete", s.complete)
	api("POST /api/v1/reports", s.report)
	api("GET /api/v1/files/{id}", s.tokens(s.info))
	api("DELETE /api/v1/files/{id}", s.remove)
	api("POST /api/v1/files/{id}/downloads", s.tokens(s.startDownload))
	api("GET /api/v1/files/{id}/chunks/{n}", s.getChunk)
	api("POST /api/v1/files/{id}/finish", s.finish)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), geolocation=(), microphone=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("X-Robots-Tag", "noindex")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
