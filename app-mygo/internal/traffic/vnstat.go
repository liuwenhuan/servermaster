package traffic

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/vpsmaster/app-mygo/internal/remote"
	"github.com/vpsmaster/app-mygo/internal/store"
)

// Vnstat is the result of shared/scripts/*/vnstat.*.
type Vnstat struct {
	V           int      `json:"v"`
	Kind        string   `json:"kind"`
	Installed   bool     `json:"installed"`
	PeriodStart string   `json:"period_start"`
	RX          int64    `json:"rx"`
	TX          int64    `json:"tx"`
	Ifaces      []string `json:"ifaces"`
	Error       string   `json:"error"`
}

// ParseVnstat parses the output of the vnstat script.
func ParseVnstat(out []byte) (Vnstat, error) {
	raw, err := remote.Result(out)
	if err != nil {
		return Vnstat{}, err
	}
	var v Vnstat
	if err := json.Unmarshal(raw, &v); err != nil {
		return Vnstat{}, fmt.Errorf("vnstat result: %w", err)
	}
	if v.Kind != "vnstat" {
		return Vnstat{}, fmt.Errorf("unexpected result kind %q", v.Kind)
	}
	return v, nil
}

// ReadVnstat runs the vnstat script for the given billing day. Windows hosts answer "not installed".
func ReadVnstat(ctx context.Context, run remote.Runner, fam remote.Family, billingDay int) (Vnstat, error) {
	sc, err := remote.SharedArgs("vnstat", fam, remote.Arg{Var: "BILLING_DAY", Val: fmt.Sprint(max(billingDay, 1))})
	if err != nil {
		return Vnstat{}, err
	}
	out, _, err := run(ctx, sc, nil)
	if err != nil {
		return Vnstat{}, err
	}
	return ParseVnstat(out)
}

// ApplyVnstat overwrites the current period's totals with vnstat's figures (source "vnstat"); counter increments
// keep adding on top until the next reading. Nothing happens when vnstat is not installed or reported an error.
func (t *Tracker) ApplyVnstat(ctx context.Context, serverID string, v Vnstat) error {
	if !v.Installed || v.Error != "" {
		return nil
	}
	bd, _, _, err := t.plan(ctx, serverID)
	if err != nil {
		return err
	}
	now := t.now()
	period := PeriodStart(now, bd).Format(dateLayout)
	// A manual calibration and the host monitoring service's figures rank above vnstat's.
	if cur, ok, err := t.Store.TrafficMonth(ctx, serverID, period); err != nil {
		return err
	} else if ok && sourceRank(cur.Source) > sourceRank(SourceVnstat) {
		return nil
	}
	return t.Store.SetTrafficMonth(ctx, store.TrafficMonth{ServerID: serverID, PeriodStart: period,
		RX: v.RX, TX: v.TX, Source: SourceVnstat, CalibratedAt: now.Unix()})
}

// Refresh reads vnstat on a server and applies it. It returns whether vnstat provided data.
func (t *Tracker) Refresh(ctx context.Context, serverID string, run remote.Runner, fam remote.Family) (bool, error) {
	bd, _, _, err := t.plan(ctx, serverID)
	if err != nil {
		return false, err
	}
	v, err := ReadVnstat(ctx, run, fam, bd)
	if err != nil {
		return false, err
	}
	if !v.Installed || v.Error != "" {
		return false, nil
	}
	return true, t.ApplyVnstat(ctx, serverID, v)
}
