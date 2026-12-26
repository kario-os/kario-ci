package appstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kario-os/kario/appreview"
)

// The runtime review (package appreview, phone-review; 33-app-guidelines.md
// §2.1): with Server.Runtime set, a submission that passes the checks
// waits for it ("runtime_review") before the human queue or the catalogue.
// An advertising or tracking destination rejects it with the evidence; a
// flag puts it in the staff's queue with the reasons, whatever the checks
// said; a clean run goes on as the checks decided (the queue, or the
// catalogue for an update without anything new). Each verdict is kept
// with the submission, the report under reviews/<id>/<version>.json,
// which the staff read at GET /v1/admin/reviews/{id}/{version}/report.

// RuntimeResult is what the store keeps of a runtime review.
type RuntimeResult struct {
	// Verdict: appreview's Reject, Flag or Clean, or "error" when the
	// review did not run (Error says why), which is a flag too.
	Verdict string             `json:"verdict"`
	Reasons []appreview.Reason `json:"reasons,omitempty"`
	Error   string             `json:"error,omitempty"`
	At      string             `json:"at"`
	MS      int64              `json:"ms,omitempty"`
	// Isolation is how the network was recorded (appreview.Network).
	Isolation string `json:"isolation,omitempty"`
	// Report is where the staff read the whole report.
	Report string `json:"report,omitempty"`
}

// RuntimeError is the verdict of a review that did not run.
const RuntimeError = "error"

// RuntimeRejection is a submission the runtime review rejected.
type RuntimeRejection struct {
	Entry
	Runtime RuntimeResult `json:"runtime"`
}

// maxRejections bounds the rejections kept.
const maxRejections = 200

func (s *Server) reportPath(id, version string) (string, error) {
	if !safeID.MatchString(id) || !safeVersion.MatchString(version) {
		return "", fmt.Errorf("no review of %q version %q", id, version)
	}
	return filepath.Join(s.dir, "reviews", id, version+".json"), nil
}

// StartRuntime runs the runtime reviews a previous run of the store left
// unfinished; without Runtime they go to the staff's queue instead. A
// store calls it once its hooks are set.
func (s *Server) StartRuntime() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, p := range s.reviewing {
		if s.Runtime == nil {
			delete(s.reviewing, key)
			p.addWhy("the runtime review did not run: the store runs none now")
			s.pending[key] = p
			continue
		}
		if path, err := s.packagePath(p.ID, p.Version); err == nil {
			s.runtime(key, path)
		}
	}
	s.save()
}

// runtime starts the review of the package at path, the submission key's;
// s.mu held.
func (s *Server) runtime(key, path string) {
	if s.runtimeSlots == nil {
		s.runtimeSlots = make(chan struct{}, max(1, s.RuntimeWorkers))
	}
	review, slots, sum := s.Runtime, s.runtimeSlots, s.reviewing[key].SHA256
	go func() {
		slots <- struct{}{}
		rep, err := review(path)
		<-slots
		s.mu.Lock()
		defer s.mu.Unlock()
		s.runtimeDone(key, sum, rep, err)
	}()
}

// runtimeDone acts on a review's verdict on the package with digest sum;
// s.mu held. A submission ended during its review (a takedown) and sent
// again since with the same version is not the one reviewed.
func (s *Server) runtimeDone(key, sum string, rep *appreview.Report, err error) {
	p, ok := s.reviewing[key]
	if !ok || p.SHA256 != sum {
		return
	}
	delete(s.reviewing, key)
	res := RuntimeResult{At: time.Now().UTC().Format(time.RFC3339)}
	if err == nil && rep == nil {
		err = errors.New("no report")
	}
	if err != nil {
		res.Verdict, res.Error = RuntimeError, err.Error()
	} else {
		res.Verdict, res.Reasons, res.MS, res.Isolation = rep.Verdict, rep.Reasons, rep.MS, rep.Network.Isolation
		if path, perr := s.reportPath(p.ID, p.Version); perr == nil {
			raw, _ := json.MarshalIndent(rep, "", "  ")
			if werr := os.MkdirAll(filepath.Dir(path), 0o700); werr != nil {
				log.Printf("runtime review of %s: report not kept: %v", key, werr)
			} else if werr := WriteAtomic(path, raw); werr != nil {
				log.Printf("runtime review of %s: report not kept: %v", key, werr)
			} else {
				res.Report = "/v1/admin/reviews/" + p.ID + "/" + p.Version + "/report"
			}
		}
	}
	p.Runtime = &res
	log.Printf("runtime review: %s %s%s", key, res.Verdict, runtimeWhy(res))
	switch {
	case res.Verdict == appreview.Reject:
		if path, err := s.packagePath(p.ID, p.Version); err == nil {
			_ = os.Remove(path)
			s.dropServed(p.ID, p.Version)
		}
		s.rejected = append(s.rejected, RuntimeRejection{Entry: p.Entry, Runtime: res})
		if n := len(s.rejected); n > maxRejections {
			s.rejected = s.rejected[n-maxRejections:]
		}
		s.keepRefusal(p.Developer, p.SHA256, p.ID, p.Version)
	case res.Verdict == appreview.Clean && p.Why == "":
		if rv, ok := s.revokedApp(p.ID); ok {
			p.addWhy("the app is taken down: " + rv.Reason)
			s.pending[key] = p
			break
		}
		if old, ok := s.catalog[p.ID]; ok && !newer(p.Version, old.Version) {
			p.Why = fmt.Sprintf("a newer version %s came out during the runtime review", old.Version)
			s.pending[key] = p
			break
		}
		stages := 100
		if p.Stages != nil {
			stages = *p.Stages
		}
		p.Published = time.Now().UTC().Format(time.RFC3339)
		s.publish(p.Entry, stages)
	default:
		if res.Verdict != appreview.Clean {
			p.addWhy("runtime review: " + res.Verdict + runtimeWhy(res))
		}
		s.pending[key] = p
	}
	s.save()
}

func runtimeWhy(res RuntimeResult) string {
	var parts []string
	for _, r := range res.Reasons {
		parts = append(parts, r.Kind)
	}
	if res.Error != "" {
		parts = append(parts, res.Error)
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}

func joinWhy(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// addWhy adds a reason for the human review, to what the developer reads
// too.
func (p *Pending) addWhy(why string) {
	p.Why = joinWhy(p.Why, why)
	if p.DeveloperWhy != "" {
		p.DeveloperWhy = joinWhy(p.DeveloperWhy, why)
	}
}

// runtimeReport is GET /v1/admin/reviews/{id}/{version}/report: the whole
// report of the submission's runtime review.
func (s *Server) runtimeReport(w http.ResponseWriter, r *http.Request) {
	if !s.staff(w, r) {
		return
	}
	path, err := s.reportPath(r.PathValue("id"), r.PathValue("version"))
	if err != nil {
		Fail(w, 404, err)
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		Fail(w, 404, errors.New("no runtime review of that submission"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(raw)
}
