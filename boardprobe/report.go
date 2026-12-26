package boardprobe

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
)

// Result is an item's answer.
type Result string

const (
	// Pass: the part is there and does what the item checks.
	Pass Result = "PASS"
	// Fail: the part is there and does not (unbound, offline, wrong).
	Fail Result = "FAIL"
	// Missing: the part is not there at all (no node, no device, no file).
	Missing Result = "MISSING"
	// Skip: not checked (nothing to check on this board, or not asked).
	Skip Result = "SKIP"
)

// Item is one check's answer with what it read.
type Item struct {
	ID       string   `json:"id"`
	Section  string   `json:"section"`
	What     string   `json:"what"`
	Result   Result   `json:"result"`
	Evidence []string `json:"evidence,omitempty"`
	// Confirms are the board file's unverified values the item bears out
	// when it passes (46-qcm6490-checklist.md §1.3).
	Confirms []string `json:"confirms,omitempty"`
}

// Report is one run.
type Report struct {
	Tool   string         `json:"tool"`
	Mode   string         `json:"mode"`
	SKU    string         `json:"sku"`
	Board  string         `json:"board"`
	Name   string         `json:"name"`
	Time   string         `json:"time"`
	Kernel string         `json:"kernel,omitempty"`
	Model  string         `json:"model,omitempty"`
	Items  []Item         `json:"items"`
	Counts map[Result]int `json:"counts"`
}

// Sections are the report's, in order, with their titles.
var Sections = []struct{ ID, Title string }{
	{"dt", "Device tree and drivers"},
	{"parts", "Parts"},
	{"i2c", "I2C devices"},
	{"pmic", "PMICs"},
	{"display", "Display"},
	{"keys", "Keypad and keys"},
	{"modem", "Modem"},
	{"dsp", "Coprocessors"},
	{"audio", "Sound card"},
	{"usb", "USB"},
	{"power", "Battery and charger"},
	{"rtc", "RTC"},
	{"watchdog", "Watchdog"},
	{"storage", "Storage"},
	{"nfc", "NFC"},
	{"misc", "LEDs and sensors"},
	{"suspend", "Suspend"},
}

func skipped(patterns []string, id string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, id); ok || p == id {
			return true
		}
	}
	return false
}

// Failed: an item failed or found a part missing.
func (r *Report) Failed() bool { return r.Counts[Fail]+r.Counts[Missing] > 0 }

func (r *Report) count() {
	r.Counts = map[Result]int{Pass: 0, Fail: 0, Missing: 0, Skip: 0}
	for _, it := range r.Items {
		r.Counts[it.Result]++
	}
}

// WriteJSON writes the report as JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}

// WriteText writes the report for a person: a line per item, its evidence
// indented below it, by section.
func (r *Report) WriteText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "phone-boardprobe %s: %s, board %s (%s)\n", r.Mode, r.SKU, r.Board, r.Name)
	var about []string
	if r.Model != "" {
		about = append(about, fmt.Sprintf("model %q", r.Model))
	}
	if r.Kernel != "" {
		about = append(about, "Linux "+r.Kernel)
	}
	about = append(about, r.Time)
	b.WriteString(strings.Join(about, ", ") + "\n")
	for _, s := range Sections {
		head := false
		for _, it := range r.Items {
			if it.Section != s.ID {
				continue
			}
			if !head {
				fmt.Fprintf(&b, "\n== %s\n", s.Title)
				head = true
			}
			fmt.Fprintf(&b, "%-8s %-22s %s\n", it.Result, it.ID, it.What)
			for _, e := range it.Evidence {
				fmt.Fprintf(&b, "%9s%s\n", "", e)
			}
			if it.Result == Pass && len(it.Confirms) > 0 {
				fmt.Fprintf(&b, "%9sconfirms the board file's unverified %s\n", "", strings.Join(it.Confirms, ", "))
			}
		}
	}
	fmt.Fprintf(&b, "\n%d PASS, %d FAIL, %d MISSING, %d SKIP\n", r.Counts[Pass], r.Counts[Fail], r.Counts[Missing], r.Counts[Skip])
	_, err := io.WriteString(w, b.String())
	return err
}

// ReadReport reads a report WriteJSON wrote.
func ReadReport(rd io.Reader) (*Report, error) {
	var r Report
	if err := json.NewDecoder(rd).Decode(&r); err != nil {
		return nil, err
	}
	r.count()
	return &r, nil
}
