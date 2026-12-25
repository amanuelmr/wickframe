// SPDX-License-Identifier: AGPL-3.0-only

package marketdata

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/id"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
)

// ImportStatus is where an uploaded file's import is.
type ImportStatus string

// The statuses of an import.
const (
	ImportChecked ImportStatus = "checked" // uploaded and checked, waiting to be started or deleted
	ImportQueued  ImportStatus = "queued"
	ImportRunning ImportStatus = "running"
	ImportDone    ImportStatus = "done"
	ImportFailed  ImportStatus = "failed"
)

// ErrImportStarted is a change to an import that has already started.
var ErrImportStarted = errors.New("the import has already started")

// importKept is how long an import that is not running is kept after its last
// change, with its file while it is checked.
const importKept = time.Hour

// ImportJob is an uploaded file and its import.
type ImportJob struct {
	ID      id.ID
	Owner   id.ID
	Request ImportRequest
	Status  ImportStatus
	Report  ImportReport
	Written int    // bars written so far
	Err     string // why it failed
	At      time.Time

	file string
	size int64
}

// ImportQueue checks uploaded files, then imports the started ones one at a
// time, so imports never compete for the store's writer.
type ImportQueue struct {
	im  *Importer
	clk clock.Clock
	log *slog.Logger

	mu   sync.Mutex
	jobs map[id.ID]*ImportJob
	wake chan struct{}
}

// NewImportQueue returns an ImportQueue; Run imports what it is given.
func NewImportQueue(im *Importer, clk clock.Clock, log *slog.Logger) *ImportQueue {
	return &ImportQueue{im: im, clk: clk, log: log, jobs: map[id.ID]*ImportJob{}, wake: make(chan struct{}, 1)}
}

// Check keeps a file read from r for owner and checks it, importing nothing.
// A file that cannot be read at all is ErrBadFile.
func (q *ImportQueue) Check(ctx context.Context, owner id.ID, r io.Reader, req ImportRequest) (ImportJob, error) {
	f, err := os.CreateTemp("", "wickframe-import-*")
	if err != nil {
		return ImportJob{}, fmt.Errorf("keep the file: %w", err)
	}
	size, err := io.Copy(f, r)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	var rep ImportReport
	if err == nil {
		rep, err = q.im.Check(ctx, f, size, req)
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return ImportJob{}, err
	}
	now := q.clk.Now()
	j := &ImportJob{ID: id.New(now), Owner: owner, Request: req, Status: ImportChecked, Report: rep, At: now, file: f.Name(), size: size}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.jobs[j.ID] = j
	return *j, nil
}

// Job returns one of owner's imports, or ErrNotFound.
func (q *ImportQueue) Job(owner, job id.ID) (ImportJob, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[job]
	if !ok || j.Owner != owner {
		return ImportJob{}, ErrNotFound
	}
	return *j, nil
}

// Start queues one of owner's checked imports, importing the good rows of a
// file with bad ones only when skipBad is set.
func (q *ImportQueue) Start(owner, job id.ID, skipBad bool) (ImportJob, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[job]
	switch {
	case !ok || j.Owner != owner:
		return ImportJob{}, ErrNotFound
	case j.Status != ImportChecked:
		return ImportJob{}, ErrImportStarted
	case j.Report.BadRows > 0 && !skipBad:
		return ImportJob{}, fmt.Errorf("%w: %d bad rows", ErrBadFile, j.Report.BadRows)
	}
	j.Request.SkipBad = skipBad
	j.Status, j.At = ImportQueued, q.clk.Now()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return *j, nil
}

// Delete drops one of owner's imports that is not queued or running, with
// its file.
func (q *ImportQueue) Delete(owner, job id.ID) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	j, ok := q.jobs[job]
	switch {
	case !ok || j.Owner != owner:
		return ErrNotFound
	case j.Status == ImportQueued || j.Status == ImportRunning:
		return ErrImportStarted
	}
	q.drop(j)
	return nil
}

func (q *ImportQueue) drop(j *ImportJob) {
	if j.file != "" {
		if err := os.Remove(j.file); err != nil && !errors.Is(err, os.ErrNotExist) {
			q.log.Warn("remove an imported file", logx.KeyErr, err)
		}
	}
	delete(q.jobs, j.ID)
}

// Run imports queued files in the order they were started, and drops imports
// left idle for importKept, until ctx is done, when it drops them all.
func (q *ImportQueue) Run(ctx context.Context) error {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		for j := q.next(); j != nil; j = q.next() {
			q.run(ctx, j)
		}
		select {
		case <-ctx.Done():
			q.mu.Lock()
			defer q.mu.Unlock()
			for _, j := range q.jobs {
				q.drop(j)
			}
			return nil
		case <-q.wake:
		case <-t.C:
			q.expire()
		}
	}
}

// next marks the oldest queued import running and returns a copy of it.
func (q *ImportQueue) next() *ImportJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	var queued []*ImportJob
	for _, j := range q.jobs {
		if j.Status == ImportQueued {
			queued = append(queued, j)
		}
	}
	if len(queued) == 0 {
		return nil
	}
	j := slices.MinFunc(queued, func(a, b *ImportJob) int { return a.At.Compare(b.At) })
	j.Status = ImportRunning
	c := *j
	return &c
}

func (q *ImportQueue) run(ctx context.Context, j *ImportJob) {
	rep, err := func() (ImportReport, error) {
		f, err := os.Open(j.file)
		if err != nil {
			return ImportReport{}, fmt.Errorf("open the file: %w", err)
		}
		defer func() { _ = f.Close() }()
		return q.im.Import(ctx, f, j.size, j.Request, func(written, _ int) {
			q.mu.Lock()
			defer q.mu.Unlock()
			q.jobs[j.ID].Written = written
		})
	}()
	q.mu.Lock()
	defer q.mu.Unlock()
	cur := q.jobs[j.ID]
	cur.Report, cur.Written, cur.Status, cur.At = rep, rep.Imported, ImportDone, q.clk.Now()
	if err != nil {
		cur.Status, cur.Err = ImportFailed, err.Error()
		q.log.Warn("import candles", "instrument", j.Request.Instrument, logx.KeyErr, err)
	}
	if err := os.Remove(cur.file); err != nil {
		q.log.Warn("remove an imported file", logx.KeyErr, err)
	}
	cur.file = ""
}

func (q *ImportQueue) expire() {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.clk.Now()
	for _, j := range q.jobs {
		if j.Status != ImportQueued && j.Status != ImportRunning && now.Sub(j.At) >= importKept {
			q.drop(j)
		}
	}
}
