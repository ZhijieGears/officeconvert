// Package readings measures what a candidate's own processes use, which the Go benchmark does not see
// (./README.md, 候选与选择): the CPU time and the peak memory of a service's cgroup, from cgroup v2's cpu.stat
// (usage_usec) and memory.peak (https://docs.kernel.org/admin-guide/cgroup-v2.html), or of the processes a candidate
// starts per call, from their rusage.
package readings

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Meter struct {
	Calls  atomic.Int64
	cgroup func() string
	mu     sync.Mutex
	cpu    time.Duration
	peak   int64
	start  time.Duration
}

func ForCgroup(cgroup func() string) *Meter { return &Meter{cgroup: cgroup} }

func ForProcesses() *Meter { return &Meter{} }

func (m *Meter) Add(cpu time.Duration, maxRSS int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cpu += cpu
	m.peak = max(m.peak, maxRSS)
}

func cgroupCPU(dir string) time.Duration {
	b, err := os.ReadFile(filepath.Join(dir, "cpu.stat"))
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(line, "usage_usec "); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return time.Duration(n) * time.Microsecond
		}
	}
	return 0
}

func cgroupPeak(dir string) int64 {
	b, err := os.ReadFile(filepath.Join(dir, "memory.peak"))
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func (m *Meter) Begin() {
	m.Calls.Store(0)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cpu, m.peak = 0, 0
	if m.cgroup != nil {
		m.start = cgroupCPU(m.cgroup())
	}
}

func (m *Meter) Line(part, candidate string) string {
	n := max(m.Calls.Load(), 1)
	m.mu.Lock()
	defer m.mu.Unlock()
	cpu, peak := m.cpu, m.peak
	if m.cgroup != nil {
		dir := m.cgroup()
		cpu, peak = cgroupCPU(dir)-m.start, cgroupPeak(dir)
	}
	return fmt.Sprintf("OUTSIDE\t%s\t%s\tcalls %d\tcpu-ns/value %d\tpeak-B %d", part, candidate, n, cpu.Nanoseconds()/n, peak)
}
