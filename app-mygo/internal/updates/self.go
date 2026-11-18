package updates

import (
	"context"

	"github.com/egoist/mygo"
)

// MygoSelf is the running app's mygo.Updater as a Self.
type MygoSelf struct{}

// Enabled reports mygo.Updater.Enabled: built with updates, not a development build, its folder writable.
func (MygoSelf) Enabled() bool { return mygo.Updater.Enabled() }

// Check asks mygo.Updater, which reads the source set with SetSource (Service.Source: the app's proxy setting).
func (MygoSelf) Check(ctx context.Context) (*Found, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil || up == nil {
		return nil, err
	}
	return &Found{Version: up.Version, Notes: up.Notes, Date: up.Date, Install: up.Install}, nil
}
