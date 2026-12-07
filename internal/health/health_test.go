package health

import (
	"runtime"
	"testing"
)

func TestReport(t *testing.T) {
	m := New("Files", t.TempDir(), "Backups", t.TempDir())
	r := m.Report()
	if r.CPU.Cores < 1 || r.Memory.GoHeap == 0 || r.Memory.Goroutines == 0 {
		t.Fatalf("report: %+v", r)
	}
	if runtime.GOOS != "linux" {
		return
	}
	if r.Memory.Total == 0 || r.Memory.ProcessRSS == 0 || r.UptimeSystem == 0 {
		t.Fatalf("linux values missing: %+v", r.Memory)
	}
	if len(r.Disks) != 2 || r.Disks[0].Total == 0 || r.Disks[1].Same != "Files" {
		t.Fatalf("disks: %+v", r.Disks)
	}
	if r.CPU.Usage < 0 || r.CPU.Usage > 100 {
		t.Fatalf("cpu usage %v", r.CPU.Usage)
	}
}
