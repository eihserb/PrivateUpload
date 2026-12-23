package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	chunkSize      = 8 << 20
	chunkOverhead  = 12 + 16
	metaSize       = 4096 + chunkOverhead
	sessionLength  = 2 * time.Hour
	uploadDeadline = 6 * time.Hour
)

var (
	errGone       = errors.New("not found")
	errFull       = errors.New("storage full")
	errIncomplete = errors.New("chunks missing")
	errBadChunk   = errors.New("bad chunk")
	errPassword   = errors.New("password required")
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]{22}$`)
)

//go:embed migrations/*.sql
var migrations embed.FS

type Store struct {
	db       *pgxpool.Pool
	dir      string
	maxTotal int64
	// Unix time of the last cleanup that finished without errors.
	cleanedAt atomic.Int64
}

func randomToken(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails; crypto/rand aborts the program instead
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) []byte {
	h := sha256.Sum256([]byte(t))
	return h[:]
}

func chunkCount(size int64) int { return int(max(1, (size+chunkSize-1)/chunkSize)) }

func storedChunkSize(size int64, n int) int64 {
	return min(chunkSize, size-int64(n)*chunkSize) + chunkOverhead
}

// Migrate applies new migrations in order, one instance at a time.
func (s *Store) Migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7001)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY)`); err != nil {
			return err
		}
		files, err := migrations.ReadDir("migrations")
		if err != nil {
			return err
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })
		for _, f := range files {
			tag, err := tx.Exec(ctx, `INSERT INTO schema_migrations VALUES ($1) ON CONFLICT DO NOTHING`, f.Name())
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			sql, err := migrations.ReadFile("migrations/" + f.Name())
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", f.Name(), err)
			}
		}
		return nil
	})
}

type NewUpload struct {
	Size         int64
	Meta         []byte
	AccessHash   []byte
	LinkHash     []byte // nil unless password-protected
	DeleteHash   []byte
	MaxDownloads int
	TTL          int
}

func (s *Store) Create(ctx context.Context, u NewUpload) (id, token string, err error) {
	id, token = randomToken(16), randomToken(32)
	chunks := chunkCount(u.Size)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Serialise reservations so parallel uploads cannot overshoot the total.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7002)`); err != nil {
			return err
		}
		var used int64
		if err := tx.QueryRow(ctx, `SELECT coalesce(sum(size + chunks::bigint * $1), 0)::bigint FROM uploads`, chunkOverhead).Scan(&used); err != nil {
			return err
		}
		if used+u.Size+int64(chunks)*chunkOverhead > s.maxTotal {
			return errFull
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO uploads (id, size, chunks, meta, access_hash, delete_hash, upload_hash, downloads_left, ttl_seconds, expires_at, link_hash)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now() + $10, $11)`,
			id, u.Size, chunks, u.Meta, u.AccessHash, u.DeleteHash, hashToken(token), u.MaxDownloads, u.TTL, uploadDeadline, u.LinkHash)
		return err
	})
	if err != nil {
		return "", "", err
	}
	if err := os.Mkdir(filepath.Join(s.dir, id), 0o700); err != nil {
		_ = s.markDeleting(ctx, id)
		return "", "", err
	}
	return id, token, nil
}

func (s *Store) chunkPath(id string, n int) string {
	return filepath.Join(s.dir, id, strconv.Itoa(n))
}

func (s *Store) PutChunk(ctx context.Context, id, token string, n int, length int64, body io.Reader) error {
	var size int64
	var chunks int
	err := s.db.QueryRow(ctx, `SELECT size, chunks FROM uploads
		WHERE id = $1 AND upload_hash = $2 AND state = 'uploading' AND expires_at > now()`,
		id, hashToken(token)).Scan(&size, &chunks)
	if errors.Is(err, pgx.ErrNoRows) {
		return errGone
	} else if err != nil {
		return err
	}
	if n < 0 || n >= chunks || length != storedChunkSize(size, n) {
		return errBadChunk
	}
	// Written aside and renamed, so a dropped connection never leaves a partial chunk in place.
	tmp, err := os.CreateTemp(filepath.Join(s.dir, id), "tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	written, err := io.Copy(tmp, io.LimitReader(body, length+1))
	if err == nil && written != length {
		err = errBadChunk
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.chunkPath(id, n))
}

func (s *Store) Complete(ctx context.Context, id, token string) (expires time.Time, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var size int64
		var chunks int
		err := tx.QueryRow(ctx, `SELECT size, chunks FROM uploads
			WHERE id = $1 AND upload_hash = $2 AND state = 'uploading' AND expires_at > now() FOR UPDATE`,
			id, hashToken(token)).Scan(&size, &chunks)
		if errors.Is(err, pgx.ErrNoRows) {
			return errGone
		} else if err != nil {
			return err
		}
		for n := range chunks {
			info, err := os.Stat(s.chunkPath(id, n))
			if err != nil || info.Size() != storedChunkSize(size, n) {
				return errIncomplete
			}
		}
		return tx.QueryRow(ctx, `UPDATE uploads
			SET state = 'ready', upload_hash = NULL, expires_at = now() + make_interval(secs => ttl_seconds)
			WHERE id = $1 RETURNING expires_at`, id).Scan(&expires)
	})
	return expires, err
}

type FileInfo struct {
	Size          int64     `json:"size"`
	Meta          []byte    `json:"meta"`
	DownloadsLeft int       `json:"downloads_left"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// Info returns a file's details. It returns errPassword, and nothing else, to a caller who has
// the link to a protected file but not the token that also needs the password.
func (s *Store) Info(ctx context.Context, id, token string) (f FileInfo, err error) {
	var full bool
	err = s.db.QueryRow(ctx, `SELECT size, meta, downloads_left, expires_at, access_hash = $2 FROM uploads
		WHERE id = $1 AND (access_hash = $2 OR link_hash = $2)
		AND state = 'ready' AND downloads_left > 0 AND expires_at > now()`,
		id, hashToken(token)).Scan(&f.Size, &f.Meta, &f.DownloadsLeft, &f.ExpiresAt, &full)
	if errors.Is(err, pgx.ErrNoRows) {
		return FileInfo{}, errGone
	} else if err != nil {
		return FileInfo{}, err
	}
	if !full {
		return FileInfo{}, errPassword
	}
	return f, nil
}

// StartDownload uses up one download. The single UPDATE is what makes this safe under concurrency.
func (s *Store) StartDownload(ctx context.Context, id, access string) (token string, err error) {
	token = randomToken(32)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE uploads
			SET downloads_left = downloads_left - 1, sessions_until = now() + $3
			WHERE id = $1 AND access_hash = $2 AND state = 'ready' AND downloads_left > 0 AND expires_at > now()`,
			id, hashToken(access), sessionLength)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errGone
		}
		_, err = tx.Exec(ctx, `INSERT INTO sessions VALUES ($1, $2, now() + $3)`, hashToken(token), id, sessionLength)
		return err
	})
	return token, err
}

func (s *Store) OpenChunk(ctx context.Context, id, session string, n int) (*os.File, int64, error) {
	var size int64
	var chunks int
	err := s.db.QueryRow(ctx, `SELECT u.size, u.chunks FROM uploads u JOIN sessions s ON s.upload_id = u.id
		WHERE u.id = $1 AND s.token_hash = $2 AND s.expires_at > now() AND u.state = 'ready'`,
		id, hashToken(session)).Scan(&size, &chunks)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (n < 0 || n >= chunks)) {
		return nil, 0, errGone
	} else if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(s.chunkPath(id, n))
	return f, storedChunkSize(size, n), err
}

// FinishDownload ends a session and deletes the file at once if it was the last one.
func (s *Store) FinishDownload(ctx context.Context, id, session string) error {
	var spent bool
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM uploads WHERE id = $1 FOR UPDATE`, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1 AND upload_id = $2`, hashToken(session), id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errGone
		}
		return tx.QueryRow(ctx, `UPDATE uploads
			SET sessions_until = coalesce((SELECT max(expires_at) FROM sessions WHERE upload_id = $1), '-infinity')
			WHERE id = $1 RETURNING downloads_left = 0 AND sessions_until <= now()`, id).Scan(&spent)
	})
	if err != nil || !spent {
		return err
	}
	return s.Revoke(ctx, id)
}

func (s *Store) Delete(ctx context.Context, id, token string) error {
	tag, err := s.db.Exec(ctx, `UPDATE uploads SET state = 'deleting' WHERE id = $1 AND delete_hash = $2`, id, hashToken(token))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errGone
	}
	return s.purge(ctx, id)
}

func (s *Store) markDeleting(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `UPDATE uploads SET state = 'deleting' WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		err = errGone
	}
	return err
}

// Revoke deletes a file without its owner's token. Also used by the operator command.
func (s *Store) Revoke(ctx context.Context, id string) error {
	if err := s.markDeleting(ctx, id); err != nil {
		return err
	}
	return s.purge(ctx, id)
}

// purge removes contents before the row, so an interrupted purge is always retried.
func (s *Store) purge(ctx context.Context, id string) error {
	if !idPattern.MatchString(id) {
		return errGone
	}
	if err := os.RemoveAll(filepath.Join(s.dir, id)); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM uploads WHERE id = $1 AND state = 'deleting'`, id)
	return err
}

// Cleanup deletes everything that is spent, expired or abandoned. Safe to repeat.
func (s *Store) Cleanup(ctx context.Context) (int, error) {
	if _, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`); err != nil {
		return 0, err
	}
	if _, err := s.db.Exec(ctx, `UPDATE uploads SET state = 'deleting'
		WHERE state <> 'deleting' AND (expires_at <= now() OR downloads_left = 0) AND sessions_until <= now()`); err != nil {
		return 0, err
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM uploads WHERE state = 'deleting'`)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, err
	}
	var errs []error
	for _, id := range ids {
		errs = append(errs, s.purge(ctx, id))
	}
	errs = append(errs, s.removeOrphans(ctx))
	_, err = s.db.Exec(ctx, `DELETE FROM reports WHERE created_at < now() - $1::interval`, reportsKeptFor)
	err = errors.Join(append(errs, err)...)
	if err == nil {
		s.cleanedAt.Store(time.Now().Unix())
	}
	return len(ids), err
}

// removeOrphans deletes contents that have no row, for example after a database restore.
// Folders are listed before rows are read, and Create adds the row first, so new uploads are safe.
func (s *Store) removeOrphans(ctx context.Context) error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM uploads`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(ids))
	for _, id := range ids {
		known[id] = true
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() && idPattern.MatchString(e.Name()) && !known[e.Name()] {
			errs = append(errs, os.RemoveAll(filepath.Join(s.dir, e.Name())))
		}
	}
	return errors.Join(errs...)
}
