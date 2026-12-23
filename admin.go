package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

//go:embed admin.html
var adminFiles embed.FS

var adminPage = template.Must(template.New("admin.html").Funcs(template.FuncMap{
	"size": func(n int64) string {
		if n < 1<<20 {
			return strconv.FormatInt((n+1023)>>10, 10) + " KiB"
		}
		if n < 1<<30 {
			return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
		}
		return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB"
	},
	"when": func(t time.Time) string { return t.UTC().Format("2 Jan 2006, 15:04 UTC") },
}).ParseFS(adminFiles, "admin.html"))

// AdminHandler serves the operator page. It has its own listener, meant to be reached only
// through an SSH tunnel, and also needs a password. Nothing here can decrypt a file.
func (s *Server) AdminHandler(password string) http.Handler {
	want := sha256.Sum256([]byte(password))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.adminHome)
	mux.HandleFunc("POST /delete", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.FormValue("id"))
		if u := strings.LastIndex(strings.SplitN(id, "#", 2)[0], "/"); u >= 0 {
			id = strings.SplitN(id, "#", 2)[0][u+1:]
		}
		err := errGone
		if idPattern.MatchString(id) {
			err = s.store.Revoke(r.Context(), id)
		}
		s.adminDone(w, r, "delete file", err, "deleted")
	})
	mux.HandleFunc("POST /dismiss", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.FormValue("report"), 10, 64)
		if err == nil {
			err = s.store.DismissReport(r.Context(), id)
		}
		s.adminDone(w, r, "dismiss report", err, "dismissed")
	})
	mux.HandleFunc("POST /pause", func(w http.ResponseWriter, r *http.Request) {
		pause := r.FormValue("paused") == "true"
		note := "resumed"
		if pause {
			note = "paused"
		}
		s.adminDone(w, r, "uploads "+note, s.store.PauseUploads(r.Context(), pause), note)
	})
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("POST /test-alert", func(w http.ResponseWriter, r *http.Request) {
		note := "alert-off"
		if s.alerts != nil {
			note = "alert-sent"
			if s.alerts.send(r.Context(), "PrivateUpload: test", "Alerts are working.", false) != nil {
				note = "alert-failed"
			}
		}
		http.Redirect(w, r, "/?note="+note, http.StatusSeeOther)
	})
	mux.HandleFunc("GET /qwa.css", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/dist/assets/qwa.css")
	})
	mux.HandleFunc("GET /up.css", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/dist/assets/up.css")
	})

	mux.HandleFunc("GET /fonts/{name}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, webFiles, "web/dist/assets/fonts/"+r.PathValue("name"))
	})

	guarded := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; font-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		// A tunnel always arrives as localhost. Refusing other names stops DNS rebinding.
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "localhost" && host != "127.0.0.1" {
			http.Error(w, "Open this page through an SSH tunnel to localhost.", http.StatusForbidden)
			return
		}
		_, given, _ := r.BasicAuth()
		got := sha256.Sum256([]byte(given))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			if given != "" {
				slog.Warn("admin sign-in refused")
				time.Sleep(time.Second)
			}
			h.Set("WWW-Authenticate", `Basic realm="PrivateUpload admin", charset="UTF-8"`)
			http.Error(w, "Password required.", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		guarded.ServeHTTP(w, r)
	})
}

// adminDone records that an action happened, without the file ID, and returns to the page.
func (s *Server) adminDone(w http.ResponseWriter, r *http.Request, action string, err error, note string) {
	switch {
	case errors.Is(err, errGone):
		note = "gone"
	case err != nil:
		slog.Error("admin action failed", "action", action)
		note = "failed"
	default:
		slog.Info("admin action", "action", action)
	}
	http.Redirect(w, r, "/?note="+note, http.StatusSeeOther)
}

var adminNotes = map[string]string{
	"deleted":      "File deleted.",
	"dismissed":    "Report dismissed.",
	"paused":       "New uploads are paused. Existing links still work.",
	"resumed":      "Uploads are open again.",
	"gone":         "No file has that ID. It may already have been deleted.",
	"alert-sent":   "Test alert sent. Check that it reached you.",
	"alert-failed": "The test alert couldn't be sent. Check the alert address and the server log.",
	"alert-off":    "Alerts aren't set up.",
	"failed":       "That didn't work. Check the server log, then try again.",
}

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	const shown = 200
	stats, err1 := s.store.Stats(r.Context())
	reports, err2 := s.store.Reports(r.Context(), shown)
	paused, err3 := s.store.UploadsPaused(r.Context())
	if errors.Join(err1, err2, err3) != nil {
		slog.Error("admin page failed")
		http.Error(w, "The database can't be reached.", http.StatusInternalServerError)
		return
	}
	cleaned := time.Unix(s.store.cleanedAt.Load(), 0)
	_ = adminPage.Execute(w, map[string]any{
		"Stats": stats, "Reports": reports, "Paused": paused, "Switch": !s.cfg.UploadsEnabled,
		"MaxTotal": s.store.maxTotal, "Note": adminNotes[r.FormValue("note")],
		"Cleaned": cleaned, "CleanupLate": time.Since(cleaned) > cleanupLate,
		"Alerts": s.alerts != nil, "AlertsFailing": s.alerts != nil && s.alerts.failing.Load(),
	})
}
