// Package health reads how the machine is doing: CPU, temperature, Raspberry
// Pi throttling, memory (including the container's limit) and disk space.
// Everything comes from /proc and /sys, which Docker mounts read-only, so
// it works inside the container with no extra privileges. Values that cannot
// be read (another OS, no sensor) are left at zero or empty.
package health

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type CPU struct {
	Model   string     `json:"model"`
	Cores   int        `json:"cores"`
	Usage   float64    `json:"usage"`   // whole machine, percent
	Process float64    `json:"process"` // AeroVault itself, percent of one core
	Load    [3]float64 `json:"load"`
	TempC   float64    `json:"tempC"` // 0 = no sensor
	FreqMHz int        `json:"freqMHz"`
}

// Throttle is the Raspberry Pi firmware's get_throttled flags.
type Throttle struct {
	Known bool     `json:"known"`
	Now   []string `json:"now"`
	Past  []string `json:"past"` // since boot
}

type Memory struct {
	Total      int64 `json:"total"`     // machine
	Available  int64 `json:"available"` // machine
	Limit      int64 `json:"limit"`     // container limit (cgroup), 0 = none
	Used       int64 `json:"used"`      // container usage (cgroup), 0 = unknown
	ProcessRSS int64 `json:"processRSS"`
	GoHeap     int64 `json:"goHeap"`
	Goroutines int   `json:"goroutines"`
}

type Disk struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Total int64  `json:"total"`
	Free  int64  `json:"free"`
	Same  string `json:"same,omitempty"` // name of an earlier disk on the same filesystem
}

type Report struct {
	Time          int64    `json:"time"`
	Model         string   `json:"model"`
	Hostname      string   `json:"hostname"`
	OS            string   `json:"os"`
	Arch          string   `json:"arch"`
	Go            string   `json:"go"`
	CPU           CPU      `json:"cpu"`
	Throttle      Throttle `json:"throttle"`
	Memory        Memory   `json:"memory"`
	Disks         []Disk   `json:"disks"`
	UptimeSystem  int64    `json:"uptimeSystem"`
	UptimeProcess int64    `json:"uptimeProcess"`
}

// Monitor keeps the previous CPU sample, so usage is measured between calls.
type Monitor struct {
	start time.Time
	mu    sync.Mutex
	last  sample
	disks []Disk
}

type sample struct {
	at          time.Time
	busy, total uint64
	proc        uint64 // process ticks
}

// New watches the given folders' disks: name, path, name, path, ...
func New(disks ...string) *Monitor {
	m := &Monitor{start: time.Now()}
	for i := 0; i+1 < len(disks); i += 2 {
		m.disks = append(m.disks, Disk{Name: disks[i], Path: disks[i+1]})
	}
	m.last = readSample()
	return m
}

func (m *Monitor) Report() Report {
	r := Report{
		Time: time.Now().Unix(), OS: runtime.GOOS, Arch: runtime.GOARCH, Go: runtime.Version(),
		Model:         firstLine("/sys/firmware/devicetree/base/model", "/proc/device-tree/model"),
		UptimeProcess: int64(time.Since(m.start).Seconds()),
	}
	r.Hostname, _ = os.Hostname()
	if f := strings.Fields(read("/proc/uptime")); len(f) > 0 {
		v, _ := strconv.ParseFloat(f[0], 64)
		r.UptimeSystem = int64(v)
	}

	// CPU
	r.CPU.Cores = runtime.NumCPU()
	r.CPU.Model = cpuModel()
	if f := strings.Fields(read("/proc/loadavg")); len(f) >= 3 {
		for i := 0; i < 3; i++ {
			r.CPU.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	m.mu.Lock()
	prev := m.last
	if time.Since(prev.at) > time.Minute || time.Since(prev.at) < 200*time.Millisecond {
		prev = readSample()
		time.Sleep(250 * time.Millisecond)
	}
	cur := readSample()
	m.last = cur
	m.mu.Unlock()
	if dt := cur.total - prev.total; cur.total > prev.total && dt > 0 {
		r.CPU.Usage = round1(100 * float64(cur.busy-prev.busy) / float64(dt))
	}
	if secs := cur.at.Sub(prev.at).Seconds(); secs > 0 && cur.proc >= prev.proc {
		r.CPU.Process = round1(100 * float64(cur.proc-prev.proc) / 100 / secs) // USER_HZ is 100 on Linux
	}
	r.CPU.TempC = cpuTemp()
	if khz, err := strconv.Atoi(firstLine("/sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq")); err == nil {
		r.CPU.FreqMHz = khz / 1000
	}
	r.Throttle = throttled()

	// Memory
	mi := meminfo()
	r.Memory.Total, r.Memory.Available = mi["MemTotal"], mi["MemAvailable"]
	if v, err := strconv.ParseInt(firstLine("/sys/fs/cgroup/memory.max"), 10, 64); err == nil && v < 1<<60 {
		r.Memory.Limit = v
	}
	if v, err := strconv.ParseInt(firstLine("/sys/fs/cgroup/memory.current"), 10, 64); err == nil {
		r.Memory.Used = v
	}
	for _, l := range strings.Split(read("/proc/self/status"), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			if f := strings.Fields(l); len(f) >= 2 {
				kb, _ := strconv.ParseInt(f[1], 10, 64)
				r.Memory.ProcessRSS = kb << 10
			}
		}
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	r.Memory.GoHeap = int64(ms.HeapAlloc)
	r.Memory.Goroutines = runtime.NumGoroutine()

	r.Disks = m.Disks()
	return r
}

// Disks returns the space on the watched folders' disks.
func (m *Monitor) Disks() []Disk {
	out := []Disk{}
	seen := map[uint64]string{}
	for _, d := range m.disks {
		total, free, dev, ok := statfs(d.Path)
		if !ok {
			continue
		}
		d.Total, d.Free = total, free
		if name, dup := seen[dev]; dup {
			d.Same = name
		} else {
			seen[dev] = d.Name
		}
		out = append(out, d)
	}
	return out
}

func readSample() sample {
	s := sample{at: time.Now()}
	for _, l := range strings.Split(read("/proc/stat"), "\n") {
		if !strings.HasPrefix(l, "cpu ") {
			continue
		}
		f := strings.Fields(l)[1:]
		for i, v := range f {
			n, _ := strconv.ParseUint(v, 10, 64)
			if i == 8 || i == 9 { // guest time is already counted in user
				continue
			}
			s.total += n
			if i != 3 && i != 4 { // idle, iowait
				s.busy += n
			}
		}
		break
	}
	// /proc/self/stat: fields 14 and 15 (utime, stime), after the "(comm)".
	if st := read("/proc/self/stat"); st != "" {
		if i := strings.LastIndexByte(st, ')'); i > 0 {
			f := strings.Fields(st[i+1:])
			if len(f) > 13 {
				u, _ := strconv.ParseUint(f[11], 10, 64)
				k, _ := strconv.ParseUint(f[12], 10, 64)
				s.proc = u + k
			}
		}
	}
	return s
}

func cpuTemp() float64 {
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*")
	best := ""
	for _, z := range zones {
		t := firstLine(filepath.Join(z, "type"))
		if strings.Contains(t, "cpu") || strings.Contains(t, "soc") || best == "" {
			best = z
			if strings.Contains(t, "cpu") {
				break
			}
		}
	}
	if best == "" {
		return 0
	}
	v, err := strconv.ParseFloat(firstLine(filepath.Join(best, "temp")), 64)
	if err != nil {
		return 0
	}
	return round1(v / 1000)
}

var throttleBits = []struct {
	bit  uint
	text string
}{
	{0, "Under-voltage"},
	{1, "CPU speed capped"},
	{2, "Throttled"},
	{3, "Soft temperature limit"},
}

func throttled() Throttle {
	var t Throttle
	paths, _ := filepath.Glob("/sys/devices/platform/*/*:firmware/get_throttled")
	if len(paths) == 0 {
		return t
	}
	s := strings.TrimPrefix(firstLine(paths[0]), "0x")
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return t
	}
	t.Known = true
	t.Now, t.Past = []string{}, []string{}
	for _, b := range throttleBits {
		if v&(1<<b.bit) != 0 {
			t.Now = append(t.Now, b.text)
		}
		if v&(1<<(b.bit+16)) != 0 {
			t.Past = append(t.Past, b.text)
		}
	}
	return t
}

func cpuModel() string {
	for _, l := range strings.Split(read("/proc/cpuinfo"), "\n") {
		k, v, ok := strings.Cut(l, ":")
		k = strings.TrimSpace(k)
		if ok && (k == "model name" || k == "Model") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func meminfo() map[string]int64 {
	out := map[string]int64{}
	for _, l := range strings.Split(read("/proc/meminfo"), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) > 0 {
			n, _ := strconv.ParseInt(f[0], 10, 64)
			out[k] = n << 10
		}
	}
	return out
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}

func firstLine(paths ...string) string {
	for _, p := range paths {
		if s := strings.TrimSpace(strings.Trim(strings.SplitN(read(p), "\n", 2)[0], "\x00")); s != "" {
			return s
		}
	}
	return ""
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }
