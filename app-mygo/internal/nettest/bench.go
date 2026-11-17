package nettest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/vpsmaster/app-mygo/internal/remote"
)

// Bench is the result of the benchmark script (test_result kind "bench"). Numbers are nil when a step could not run.
// MB = 1e6 bytes; the CPU figures are hash throughput in MB/s.
type Bench struct {
	NCPU       int      `json:"ncpu"`
	CPUAlgo    string   `json:"cpu_algo"`
	CPUSingle  *float64 `json:"cpu_single"`
	CPUMulti   *float64 `json:"cpu_multi"`
	DiskPath   string   `json:"disk_path"`
	SeqWrite   *float64 `json:"disk_seq_write_mbps"`
	SeqRead    *float64 `json:"disk_seq_read_mbps"`
	Disk4KMBps *float64 `json:"disk_4k_mbps"`
	Disk4KIOPS *float64 `json:"disk_4k_iops"`
	MemMBps    *float64 `json:"mem_mbps"`
}

// BenchReport is a Bench mapped to the share.TestReport.Bench fields.
type BenchReport struct {
	CPUSingle int    `json:"cpu_single"`
	CPUMulti  int    `json:"cpu_multi"`
	Disk4K    string `json:"disk_4k"`
	DiskSeq   string `json:"disk_seq"`
}

// FormatRate writes MB/s the way the report does: "1.2 GB/s", "186 MB/s", "4.6 MB/s".
func FormatRate(v float64) string {
	switch {
	case v >= 1000:
		return fmt.Sprintf("%.1f GB/s", v/1000)
	case v >= 10:
		return fmt.Sprintf("%.0f MB/s", v)
	}
	return fmt.Sprintf("%.1f MB/s", v)
}

func rint(f *float64) int {
	if f == nil {
		return 0
	}
	return int(math.Floor(*f + 0.5))
}

// Report maps the benchmark to the share report fields: integer CPU scores, 4K rate, and the slower of sequential
// write and read ("" when a figure is missing).
func (b Bench) Report() BenchReport {
	r := BenchReport{CPUSingle: rint(b.CPUSingle), CPUMulti: rint(b.CPUMulti)}
	if b.Disk4KMBps != nil {
		r.Disk4K = FormatRate(*b.Disk4KMBps)
	}
	switch {
	case b.SeqWrite != nil && b.SeqRead != nil:
		r.DiskSeq = FormatRate(math.Min(*b.SeqWrite, *b.SeqRead))
	case b.SeqWrite != nil:
		r.DiskSeq = FormatRate(*b.SeqWrite)
	case b.SeqRead != nil:
		r.DiskSeq = FormatRate(*b.SeqRead)
	}
	return r
}

// ParseBench parses the last __VPSM__ line of the benchmark script's output.
func ParseBench(out []byte) (Bench, error) {
	raw, err := remote.Result(out)
	if err != nil {
		return Bench{}, err
	}
	var b Bench
	if err := json.Unmarshal(raw, &b); err != nil {
		return Bench{}, fmt.Errorf("bench result: %w", err)
	}
	return b, nil
}

// RunBench runs the benchmark script (about 1-2 minutes, loads every core). onStage receives the name of each step
// when it starts: cpu_single, cpu_multi, disk_seq_write, disk_seq_read, disk_4k, mem.
func RunBench(ctx context.Context, run remote.Runner, fam remote.Family, onStage func(stage string)) (Bench, error) {
	return runBench(ctx, run, fam, onStage, 256, 256)
}

func runBench(ctx context.Context, run remote.Runner, fam remote.Family, onStage func(string), cpuMB, diskMB int) (Bench, error) {
	sc, err := remote.SharedArgs("bench", fam, remote.Arg{Var: "CPU_MB", Val: strconv.Itoa(cpuMB)}, remote.Arg{Var: "DISK_MB", Val: strconv.Itoa(diskMB)})
	if err != nil {
		return Bench{}, err
	}
	var on func([]byte)
	if onStage != nil {
		on = progressLines(func(p []byte) {
			var v struct {
				Stage string `json:"stage"`
			}
			if json.Unmarshal(p, &v) == nil && v.Stage != "" {
				onStage(v.Stage)
			}
		})
	}
	out, _, err := run(ctx, sc, on)
	if err != nil {
		if ctx.Err() != nil {
			return Bench{}, ErrCancelled
		}
		return Bench{}, err
	}
	return ParseBench(out)
}
