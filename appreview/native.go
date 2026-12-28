package appreview

import (
	"bytes"
	"debug/elf"
	"maps"
	"slices"
	"strings"
)

// Native code a reviewer reads (33-app-guidelines.md §2.2): each ELF file
// of the package, and the imports from the system's libraries that the
// guidelines name, with what each can do.

// Native is one ELF file of the package.
type Native struct {
	File string `json:"file"`
	Arch string `json:"arch"`
	// Libraries are the shared libraries it needs, Imports the symbols it
	// takes from them that a reviewer looks at, each with why; All counts
	// every symbol it imports.
	Libraries []string `json:"libraries,omitempty"`
	Imports   []Import `json:"imports,omitempty"`
	All       int      `json:"all"`
	// Static: it imports nothing (a static executable, a Go program),
	// so what it calls cannot be read from its imports.
	Static bool   `json:"static,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Import is a symbol a reviewer looks at.
type Import struct {
	Symbol string `json:"symbol"`
	Why    string `json:"why"`
}

// sensitive are the imports 33-app-guidelines.md §2.2 asks about: code
// loaded or made executable at run time, other processes, raw system
// calls and sockets, the sandbox's own calls.
var sensitive = map[string]string{
	"dlopen": "loads code at run time", "dlmopen": "loads code at run time", "dlsym": "looks up code at run time",
	"mprotect": "may make memory executable", "pkey_mprotect": "may make memory executable",
	"mmap": "may map executable memory", "mmap64": "may map executable memory", "memfd_create": "may run code from memory",
	"fork": "starts processes", "vfork": "starts processes", "clone": "starts processes or threads of its own", "clone3": "starts processes or threads of its own",
	"execve": "runs programs", "execv": "runs programs", "execvp": "runs programs", "execvpe": "runs programs", "execl": "runs programs",
	"execlp": "runs programs", "execle": "runs programs", "fexecve": "runs programs", "posix_spawn": "runs programs", "posix_spawnp": "runs programs",
	"system": "runs a shell command", "popen": "runs a shell command",
	"ptrace": "reads or controls other processes", "process_vm_readv": "reads other processes' memory", "process_vm_writev": "writes other processes' memory",
	"syscall": "makes raw system calls", "socket": "opens sockets (raw ones included)", "socketpair": "opens sockets",
	"prctl": "changes the process's attributes", "seccomp": "changes the system call filter", "unshare": "changes namespaces", "setns": "changes namespaces",
	"setuid": "changes its user", "setgid": "changes its group", "setresuid": "changes its user", "setresgid": "changes its group", "capset": "changes its capabilities",
	"mount": "mounts file systems", "chroot": "changes its root", "pivot_root": "changes its root",
	"getifaddrs": "reads the network interfaces (hardware addresses)", "inotify_add_watch": "watches files",
}

// NativeFiles reads every ELF file of a package's files.
func NativeFiles(files map[string][]byte) []Native {
	var out []Native
	for _, name := range slices.Sorted(maps.Keys(files)) {
		raw := files[name]
		if !bytes.HasPrefix(raw, []byte(elf.ELFMAG)) {
			continue
		}
		out = append(out, nativeFile(name, raw))
	}
	return out
}

func nativeFile(name string, raw []byte) Native {
	n := Native{File: name}
	f, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		n.Error = err.Error()
		return n
	}
	defer f.Close()
	n.Arch = strings.ToLower(strings.TrimPrefix(f.Machine.String(), "EM_"))
	n.Libraries, _ = f.ImportedLibraries()
	syms, err := f.ImportedSymbols()
	if err != nil && f.Section(".dynsym") != nil {
		n.Error = err.Error()
	}
	n.All = len(syms)
	n.Static = len(syms) == 0 && len(n.Libraries) == 0
	seen := map[string]bool{}
	for _, s := range syms {
		base, _, _ := strings.Cut(s.Name, "@")
		if why, ok := sensitive[base]; ok && !seen[base] {
			seen[base] = true
			n.Imports = append(n.Imports, Import{Symbol: base, Why: why})
		}
	}
	slices.SortFunc(n.Imports, func(a, b Import) int { return strings.Compare(a.Symbol, b.Symbol) })
	return n
}
