//go:build race

package delta

// raceEnabled: under the race detector a process's peak memory says little
// about the applier's. The detector's shadow memory is resident beside what
// it shadows (TestBigFilePatchMemory's applier peaks at about 60 MiB, not
// 16), and the instrumented code takes more of Go's heap as well (16 MiB
// allocated in all, not 12), so no measure is left as it is.
const raceEnabled = true
