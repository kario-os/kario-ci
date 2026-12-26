package shell

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
)

// llvmpipe's threads where Mesa composes pages (phone-webview's
// --big-cores): the big cores by the kernel's capacities, as on the 6T
// (sdm845.dtsi's 611 and 1024 dmips at 1.77 and 2.8 GHz: about 385 and
// 1024) and on the QCM6490 phones (sc7280.dtsi's 1024, 1946 and 1985 at
// 1.96, 2.4 and 2.7 GHz: about 383, 892 and 1024); every core where the
// kernel gives no capacities (x86) or all are alike (QEMU's virt machine);
// never more than the Shell may run on.
func TestWebBigCores(t *testing.T) {
	sixT := []string{"385", "385", "385", "385", "1024", "1024", "1024", "1024"}
	for _, tc := range []struct {
		name string
		caps []string // cpu0's cpu_capacity, cpu1's, ...; "-": no such file
		n    int
		want int
	}{
		{"the 6T", sixT, 8, 4},
		{"the QCM6490 phones", []string{"383", "383", "383", "383", "892", "892", "892", "1024"}, 8, 4},
		{"QEMU's cores, all alike", []string{"1024", "1024", "1024", "1024", "1024", "1024", "1024", "1024"}, 8, 8},
		{"no capacities", []string{"-", "-", "-", "-"}, 4, 4},
		{"no processors in sysfs", nil, 6, 6},
		{"two cores to run on", sixT, 2, 2},
		{"a capacity unreadable", []string{"385", "", "1024", "1024"}, 4, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cpus := t.TempDir()
			for i, v := range tc.caps {
				dir := filepath.Join(cpus, "cpu"+strconv.Itoa(i))
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if v != "-" {
					if err := os.WriteFile(filepath.Join(dir, "cpu_capacity"), []byte(v+"\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			}
			if got := bigCores(cpus, tc.n); got != tc.want {
				t.Errorf("bigCores(%v, %d) = %d, want %d", tc.caps, tc.n, got, tc.want)
			}
		})
	}
	c := &Core{}
	args := c.webArgs(nil, false)
	i, want := slices.Index(args, "--big-cores"), fmt.Sprint(bigCores(cpuSysDir, runtime.NumCPU()))
	if i < 0 || i+1 >= len(args) || args[i+1] != want {
		t.Errorf("phone-webview's options %q, want --big-cores %s", args, want)
	}
}
