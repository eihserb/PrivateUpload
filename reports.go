package main

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

const (
	reportsPerFile = 20
	reportsKeptFor = 30 * 24 * time.Hour
)

var (
	reportReasons = map[string]string{
		"child_abuse": "Sexual content involving a child",
		"malware":     "Malware or phishing",
		"private":     "Private or intimate content shared without consent",
		"copyright":   "Copyright",
		"other":       "Something else illegal or harmful",
	}
	// Anything after # in a link is the key. The page removes it; this is the backstop.
	linkSecret = regexp.MustCompile(`#[A-Za-z0-9_-]{16,}`)
)

// AddReport stores a report if the file exists. It says nothing either way, so that
// reports cannot be used to find out which IDs are real.
func (s *Store) AddReport(ctx context.Context, id, reason, details string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO reports (upload_id, reason, details)
		SELECT id, $2, $3 FROM uploads WHERE id = $1 AND state = 'ready'
		AND (SELECT count(*) FROM reports WHERE upload_id = $1) < $4`, id, reason, details, reportsPerFile)
	return err
}

type Report struct {
	ID            int64
	UploadID      string
	Reason        string
	Details       string
	CreatedAt     time.Time
	Size          *int64 // nil once the file has gone
	DownloadsLeft *int
	ExpiresAt     *time.Time
}

func (r Report) ReasonText() string { return reportReasons[r.Reason] }

func (s *Store) Reports(ctx context.Context, limit int) ([]Report, error) {
	rows, err := s.db.Query(ctx, `SELECT r.id, r.upload_id, r.reason, r.details, r.created_at, u.size, u.downloads_left, u.expires_at
		FROM reports r LEFT JOIN uploads u ON u.id = r.upload_id AND u.state = 'ready'
		ORDER BY (r.reason = 'child_abuse') DESC, (u.id IS NULL), r.created_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Report])
}

func (s *Store) DismissReport(ctx context.Context, id int64) error {
	_, err := s.db.Exec(ctx, `DELETE FROM reports WHERE id = $1`, id)
	return err
}

func (s *Store) UploadsPaused(ctx context.Context) (paused bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT uploads_paused FROM settings`).Scan(&paused)
	return paused, err
}

func (s *Store) PauseUploads(ctx context.Context, paused bool) error {
	_, err := s.db.Exec(ctx, `UPDATE settings SET uploads_paused = $1`, paused)
	return err
}

type Stats struct {
	Ready, Uploading, Deleting, Reports int
	Reserved                            int64
}

func (s *Store) Stats(ctx context.Context) (t Stats, err error) {
	err = s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE state = 'ready'), count(*) FILTER (WHERE state = 'uploading'),
		count(*) FILTER (WHERE state = 'deleting'), (SELECT count(*) FROM reports),
		coalesce(sum(size + chunks::bigint * $1), 0)::bigint FROM uploads`, chunkOverhead).
		Scan(&t.Ready, &t.Uploading, &t.Deleting, &t.Reports, &t.Reserved)
	return t, err
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Reason  string `json:"reason"`
		Details string `json:"details"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || !idPattern.MatchString(in.ID) || reportReasons[in.Reason] == "" || utf8.RuneCountInString(in.Details) > 1000 {
		problem(w, http.StatusBadRequest, "bad_request")
		return
	}
	if !s.limit.allow("report "+s.client(r), 1, s.cfg.ReportsPerHour) {
		problem(w, http.StatusTooManyRequests, "slow_down")
		return
	}
	if err := s.store.AddReport(r.Context(), in.ID, in.Reason, linkSecret.ReplaceAllString(in.Details, "")); err != nil {
		fail(w, "report", err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
