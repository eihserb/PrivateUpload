package main

import (
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

var (
	startedAt     = time.Now()
	uploadsDone   atomic.Int64
	downloadsDone atomic.Int64 // started, since a browser may never report finishing
	serverErrors  atomic.Int64
)

// metrics serves totals in the Prometheus text format, behind the admin password. There are no
// labels for files, addresses or people.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	line := func(name, kind, help string, value any) {
		fmt.Fprintf(w, "# HELP privateupload_%s %s\n# TYPE privateupload_%s %s\nprivateupload_%s %v\n", name, help, name, kind, name, value)
	}
	t, err := s.store.Stats(r.Context())
	up := 1
	if err != nil {
		slog.Error("metrics could not reach the database")
		up = 0
	}
	line("database_up", "gauge", "1 if the database answers.", up)
	line("uptime_seconds", "gauge", "Seconds since the server started.", int64(time.Since(startedAt).Seconds()))
	line("uploads_total", "counter", "Uploads completed since the server started.", uploadsDone.Load())
	line("downloads_total", "counter", "Downloads begun since the server started.", downloadsDone.Load())
	line("errors_total", "counter", "Requests that failed because of a server fault.", serverErrors.Load())
	line("cleanup_timestamp_seconds", "gauge", "When cleanup last finished without errors.", s.store.cleanedAt.Load())
	if free, total, ok := diskSpace(s.store.dir); ok {
		line("disk_free_bytes", "gauge", "Space left on the disk.", free)
		line("disk_size_bytes", "gauge", "Size of the disk.", total)
	}
	if err != nil {
		return
	}
	line("files", "gauge", "Files available to download.", t.Ready)
	line("uploading", "gauge", "Uploads in progress.", t.Uploading)
	line("deleting", "gauge", "Files waiting for deletion.", t.Deleting)
	line("reports", "gauge", "Abuse reports not yet dismissed.", t.Reports)
	line("storage_reserved_bytes", "gauge", "Encrypted storage in use or reserved.", t.Reserved)
	line("storage_limit_bytes", "gauge", "Storage limit.", s.store.maxTotal)
}
