package cameradtest

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Running are the stand-ins this process started that still run.
func Running() []int { return running(modeEnv, "") }

// running are this process's children, zombies left out, whose
// environment sets key (to value unless value is "").
func running(key, value string) []int {
	var pids []int
	for _, p := range children() {
		// A zombie's environment reads empty.
		env, err := os.ReadFile("/proc/" + p + "/environ")
		if err != nil {
			continue
		}
		for _, kv := range strings.Split(string(env), "\x00") {
			if k, v, ok := strings.Cut(kv, "="); ok && k == key && (value == "" || v == value) {
				if pid, err := strconv.Atoi(p); err == nil {
					pids = append(pids, pid)
				}
				break
			}
		}
	}
	return pids
}

// children are this process's children: each thread's, or where the
// kernel lists none (no CONFIG_PROC_CHILDREN) every process whose parent
// it is.
func children() []string {
	var pids []string
	lists, _ := filepath.Glob("/proc/self/task/*/children")
	for _, l := range lists {
		raw, _ := os.ReadFile(l)
		pids = append(pids, strings.Fields(string(raw))...)
	}
	if len(lists) > 0 {
		return pids
	}
	self := strconv.Itoa(os.Getpid())
	stats, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, s := range stats {
		raw, _ := os.ReadFile(s)
		// pid (comm) state ppid ...: comm may hold spaces and parentheses.
		if i := bytes.LastIndexByte(raw, ')'); i >= 0 {
			if f := strings.Fields(string(raw[i+1:])); len(f) > 1 && f[1] == self {
				pids = append(pids, filepath.Base(filepath.Dir(s)))
			}
		}
	}
	return pids
}
