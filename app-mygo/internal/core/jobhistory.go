package core

import (
	"context"

	"github.com/vpsmaster/app-mygo/internal/redact"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// The execution history of a host as the actions read it (spec/design/cmd-history.md): titles, commands and output
// come back with the secrets masked (redact.MaskSecrets, as the history of sent messages), never as themselves. The
// interface reads the store itself and shows the local original.

// JobHistory lists, newest first, the jobs that ran on the server, with that server's share.
func (c *Core) JobHistory(ctx context.Context, serverID string, limit int) ([]store.ServerJobs, error) {
	list, err := c.Store.ListJobsFor(ctx, []string{serverID}, limit, 0)
	if err != nil {
		return nil, err
	}
	rules, err := redact.Default()
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Title, _ = rules.MaskSecrets(list[i].Title)
		list[i].Command, _ = rules.MaskSecrets(list[i].Command)
		list[i].Params = nil // template arguments are not part of a listing
	}
	return list, nil
}

// JobDetail returns one job with every server's run, masked like JobHistory.
func (c *Core) JobDetail(ctx context.Context, id string) (store.Job, []store.JobRun, error) {
	j, runs, err := c.Store.GetJob(ctx, id)
	if err != nil {
		return j, nil, err
	}
	rules, err := redact.Default()
	if err != nil {
		return j, nil, err
	}
	j.Title, _ = rules.MaskSecrets(j.Title)
	j.Command, _ = rules.MaskSecrets(j.Command)
	for k, v := range j.Params {
		if s, ok := v.(string); ok {
			j.Params[k], _ = rules.MaskSecrets(s)
		}
	}
	for i := range runs {
		runs[i].Output, _ = rules.MaskSecrets(runs[i].Output)
	}
	return j, runs, nil
}
