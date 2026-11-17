package jobs

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/vpsmaster/app-mygo/internal/store"
)

// Recorder writes a run's progress into the execution history (job and job_run tables).
// Feed it every Event of the run (Observe, or Wrap the event channel) and it keeps one job_run per server.
type Recorder struct {
	st    *store.Store
	jobID string
	mu    sync.Mutex
	runs  map[string]*store.JobRun
	done  bool
}

// storedOutput is how much output a history row keeps (head and tail).
const storedOutput = 16 << 10

// The history keeps the newest KeepJobs jobs and none older than KeepDays (spec/design/cmd-history.md §3); it is trimmed
// each time a job is recorded.
const (
	KeepJobs = 1000
	KeepDays = 365
)

// NewRecorder saves the job header and a queued row per server. job.ID must be set; Source defaults to "user".
func NewRecorder(ctx context.Context, st *store.Store, job store.Job, serverIDs []string) (*Recorder, error) {
	if job.Source == "" {
		job.Source = "user"
	}
	if err := st.SaveJob(ctx, job); err != nil {
		return nil, err
	}
	if err := st.TrimJobs(ctx, KeepJobs, time.Now().AddDate(0, 0, -KeepDays).Unix()); err != nil {
		log.Printf("trim job history: %v", err)
	}
	r := &Recorder{st: st, jobID: job.ID, runs: map[string]*store.JobRun{}}
	for _, id := range serverIDs {
		run := &store.JobRun{JobID: job.ID, ServerID: id, Status: string(Queued)}
		rid, err := st.SaveJobRun(ctx, *run)
		if err != nil {
			return nil, err
		}
		run.ID = rid
		r.runs[id] = run
	}
	return r, nil
}

// JobID is the id of the recorded job.
func (r *Recorder) JobID() string { return r.jobID }

// Observe applies one event to the history. Errors are logged, never returned: history must not break a run.
func (r *Recorder) Observe(ev Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch ev.Kind {
	case EvStatus:
		run := r.runs[ev.ServerID]
		if run == nil {
			return
		}
		run.Status = string(ev.Status)
		switch ev.Status {
		case Running:
			run.StartedAt = time.Now().Unix()
		case OK, Failed, Skipped, Cancelled:
			now := time.Now()
			run.EndedAt = now.Unix()
			if run.StartedAt == 0 && ev.Duration > 0 {
				run.StartedAt = now.Add(-ev.Duration).Unix()
			}
			if ev.Status == OK || ev.Status == Failed {
				c := ev.ExitCode
				run.ExitCode = &c
			}
			out := string(keep(ev.Output, storedOutput))
			if ev.Err != "" {
				if out != "" {
					out += "\n"
				}
				out += ev.Err
			}
			run.Output = out
		}
		r.save(run)
	case EvDone:
		r.finishLocked()
	}
}

func (r *Recorder) save(run *store.JobRun) {
	if _, err := r.st.SaveJobRun(context.Background(), *run); err != nil {
		log.Printf("record job %s run %s: %v", r.jobID, run.ServerID, err)
	}
}

// Finish marks runs that never reached a final status as cancelled. Call it when the run ends early.
func (r *Recorder) Finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.finishLocked()
}

func (r *Recorder) finishLocked() {
	if r.done {
		return
	}
	r.done = true
	for _, run := range r.runs {
		switch Status(run.Status) {
		case Queued, Running:
			run.Status, run.EndedAt = string(Cancelled), time.Now().Unix()
			r.save(run)
		}
	}
}

// Wrap forwards events from in to the returned channel after recording them; the channel closes with in.
func (r *Recorder) Wrap(in <-chan Event) <-chan Event {
	out := make(chan Event, 256)
	go func() {
		defer close(out)
		for ev := range in {
			r.Observe(ev)
			out <- ev
		}
		r.Finish()
	}()
	return out
}
