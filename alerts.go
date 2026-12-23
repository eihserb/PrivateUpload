package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"
)

const (
	urgentGap   = 5 * time.Minute // at most one report alert per gap, however many reports arrive
	reportGap   = 15 * time.Minute
	remindAfter = 24 * time.Hour
	cleanupLate = 5 * time.Minute
)

// Alerter tells the operator about reports and faults by posting short messages to one address.
// Messages hold counts only: never file IDs, reasons or details, because the address may belong
// to another company.
type Alerter struct {
	store   *Store
	url     string
	client  *http.Client
	started time.Time

	failing    atomic.Bool // the last send did not work
	lastReport time.Time
	problems   map[string]time.Time // active faults, and when we last said so
	dbFailures int
}

func newAlerter(store *Store, address string) (*Alerter, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, errors.New("ALERT_URL_FILE must hold an https address")
	}
	return &Alerter{store: store, url: address, started: time.Now(), problems: map[string]time.Time{}, client: &http.Client{
		Timeout: 15 * time.Second,
		// A redirect could pass the message, and any password in the address, to somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// alerterFromEnv returns nil if alerts are not set up.
func alerterFromEnv(store *Store) (*Alerter, error) {
	file := os.Getenv("ALERT_URL_FILE")
	if file == "" {
		return nil, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.New("cannot read ALERT_URL_FILE")
	}
	address := strings.TrimSpace(string(b))
	if address == "" {
		return nil, nil
	}
	return newAlerter(store, address)
}

// send posts one message. The headers are the ones ntfy uses; other receivers can ignore them.
func (a *Alerter) send(ctx context.Context, title, body string, urgent bool) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.url, strings.NewReader(body))
	if err != nil {
		return errors.New("bad address")
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("User-Agent", "PrivateUpload")
	req.Header.Set("Title", title)
	if urgent {
		req.Header.Set("Priority", "urgent")
	}
	res, err := a.client.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		_ = res.Body.Close()
		if res.StatusCode >= 300 {
			err = fmt.Errorf("status %d", res.StatusCode)
		}
	} else {
		err = errors.New("no connection") // the original error contains the address
	}
	a.failing.Store(err != nil)
	if err != nil {
		slog.Error("alert not sent; will retry", "why", err.Error())
	}
	return err
}

func (a *Alerter) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
			a.check(ctx, time.Now())
		}
	}
}

func (a *Alerter) check(ctx context.Context, now time.Time) {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	stats, err := a.store.Stats(ctx)
	if ctx.Err() != nil && err == nil {
		return
	}
	if err != nil {
		a.dbFailures++
	} else {
		a.dbFailures = 0
	}
	// One failure may only be the database restarting.
	a.problem(ctx, now, "database", a.dbFailures >= 2, a.dbFailures > 0, "The database can't be reached, so uploads and downloads are failing.")
	if err != nil {
		return
	}
	a.reports(ctx, now)

	used := 100 * float64(stats.Reserved) / float64(a.store.maxTotal)
	a.problem(ctx, now, "storage", used >= 80, used >= 70, fmt.Sprintf("Upload storage is %.0f%% full. At 100%%, new uploads are refused.", used))
	if free, total, ok := diskSpace(a.store.dir); ok && total > 0 {
		left := 100 * float64(free) / float64(total)
		a.problem(ctx, now, "disk", left < 10, left < 15, fmt.Sprintf("The server's disk has only %.0f%% free.", left))
	}
	cleaned := time.Unix(a.store.cleanedAt.Load(), 0)
	if cleaned.Before(a.started) {
		cleaned = a.started
	}
	late := now.Sub(cleaned) > cleanupLate
	a.problem(ctx, now, "cleanup", late, late, "Cleanup has stopped working, so expired files may not be deleted.")
}

// problem alerts when a fault starts, daily while it lasts, and once when it ends. A fault that
// has started only ends when both bad and stillBad are false, so it does not flap.
func (a *Alerter) problem(ctx context.Context, now time.Time, name string, bad, stillBad bool, text string) {
	said, active := a.problems[name]
	switch {
	case !active && bad, active && stillBad && now.Sub(said) >= remindAfter:
		if a.send(ctx, "PrivateUpload: problem with "+name, text, true) == nil {
			a.problems[name] = now
		}
	case active && !bad && !stillBad:
		if a.send(ctx, "PrivateUpload: "+name+" is fine again", "The earlier problem has cleared.", false) == nil {
			delete(a.problems, name)
		}
	}
}

func (a *Alerter) reports(ctx context.Context, now time.Time) {
	var ids []int64
	var urgent int
	err := a.store.db.QueryRow(ctx, `SELECT coalesce(array_agg(id), '{}'), count(*) FILTER (WHERE reason = 'child_abuse')
		FROM reports WHERE NOT alerted`).Scan(&ids, &urgent)
	if err != nil || len(ids) == 0 {
		return
	}
	gap := reportGap
	if urgent > 0 {
		gap = urgentGap
	}
	if !a.lastReport.IsZero() && now.Sub(a.lastReport) < gap {
		return
	}
	title := fmt.Sprintf("PrivateUpload: %d new report%s", len(ids), plural(len(ids)))
	body := "Open the admin page to review."
	if urgent > 0 {
		body = fmt.Sprintf("%d urgent. Open the admin page to review now.", urgent)
	}
	if a.send(ctx, title, body, urgent > 0) != nil {
		return
	}
	a.lastReport = now
	if _, err := a.store.db.Exec(ctx, `UPDATE reports SET alerted = true WHERE id = ANY($1)`, ids); err != nil {
		slog.Error("could not mark reports as alerted; the alert may repeat")
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
