// Package cryptbench is phone-cryptbench: the checks of a board's inline
// encryption (43-phone-partitions.md §11.7) and the measurements data
// encryption waits on before it is on by default (§11.8), in one run on
// the phone and one text file the tester sends back.
package cryptbench

import (
	"fmt"
	"io"
	"strings"
)

// Result is a check's answer.
type Result string

const (
	// Pass: the check holds.
	Pass Result = "PASS"
	// Fail: it does not; the evidence says what was read.
	Fail Result = "FAIL"
	// Skip: not checked here, and why.
	Skip Result = "SKIP"
)

// Item is one check (43-phone-partitions.md §11.7) with what it read.
type Item struct {
	ID       string
	Result   Result
	What     string
	Evidence []string
}

// Path is the way an encrypted file's contents are encrypted.
type Path string

const (
	// PathNone: not encrypted.
	PathNone Path = "none"
	// PathCPU: fscrypt's file system layer, the CPU through the crypto API.
	PathCPU Path = "cpu"
	// PathNative: blk-crypto on the disk's own engine (the ICE).
	PathNative Path = "native"
	// PathFallback: blk-crypto-fallback, the block layer with the CPU.
	PathFallback Path = "fallback"
	// PathUnknown: inlinecrypt on a disk without an engine, on a kernel
	// whose fallback could not be read.
	PathUnknown Path = "unknown"
)

// Measure is one measured operation (43-phone-partitions.md §11.8).
type Measure struct {
	Where  string
	Inline bool
	Path   Path
	Op     string
	Bytes  int64
	Ops    int
	Secs   float64
	// CPU is the busy time of all CPUs, kernel workers' included: fscrypt
	// decrypts what it reads in a workqueue. Own is this process's.
	CPU, Own float64
	Err      string
}

// Ops measured, in order.
const (
	SeqWrite  = "seq-write"
	SeqRead   = "seq-read"
	RandWrite = "rand-write"
	RandRead  = "rand-read"
)

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// Line is the measure's line of the report:
// "measure WHERE inlinecrypt=on|off path=PATH OP VALUE UNIT SECS s cpu CPU s own OWN s".
func (m Measure) Line() string {
	head := fmt.Sprintf("measure %s inlinecrypt=%s path=%s %s", m.Where, onOff(m.Inline), m.Path, m.Op)
	if m.Err != "" {
		return head + " failed: " + m.Err
	}
	var v string
	switch {
	case m.Secs <= 0:
		v = "- -"
	case m.Ops > 0:
		v = fmt.Sprintf("%.0f IOPS", float64(m.Ops)/m.Secs)
	default:
		v = fmt.Sprintf("%.1f MB/s", float64(m.Bytes)/1e6/m.Secs)
	}
	return fmt.Sprintf("%s %s %.2f s cpu %.2f s own %.2f s", head, v, m.Secs, m.CPU, m.Own)
}

// Report is one run.
type Report struct {
	Head     []string
	Items    []Item
	Measures []Measure
}

func (r *Report) add(id string, res Result, what string, evidence ...string) *Item {
	r.Items = append(r.Items, Item{ID: id, Result: res, What: what, Evidence: evidence})
	return &r.Items[len(r.Items)-1]
}

// Item is the run's item id, nil without one.
func (r *Report) Item(id string) *Item {
	for i := range r.Items {
		if r.Items[i].ID == id {
			return &r.Items[i]
		}
	}
	return nil
}

// Count is how many items have res.
func (r *Report) Count(res Result) int {
	n := 0
	for _, it := range r.Items {
		if it.Result == res {
			n++
		}
	}
	return n
}

// Failed: a check failed.
func (r *Report) Failed() bool { return r.Count(Fail) > 0 }

// WriteText writes the report the tester sends back: the run's facts, a
// line per check with its evidence indented below it, a line per
// measurement, the counts.
func (r *Report) WriteText(w io.Writer) error {
	var b strings.Builder
	for _, h := range r.Head {
		b.WriteString(h + "\n")
	}
	b.WriteString("\n== Checks\n")
	for _, it := range r.Items {
		fmt.Fprintf(&b, "%-4s %-20s %s\n", it.Result, it.ID, it.What)
		for _, e := range it.Evidence {
			fmt.Fprintf(&b, "%26s%s\n", "", e)
		}
	}
	if len(r.Measures) > 0 {
		b.WriteString("\n== Measurements (cpu: the busy time of all CPUs, kernel workers' included; own: this process's)\n")
		for _, m := range r.Measures {
			b.WriteString(m.Line() + "\n")
		}
	}
	fmt.Fprintf(&b, "\n%d PASS, %d FAIL, %d SKIP\n", r.Count(Pass), r.Count(Fail), r.Count(Skip))
	_, err := io.WriteString(w, b.String())
	return err
}
