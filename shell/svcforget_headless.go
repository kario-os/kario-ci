package shell

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/kario-os/kario/svc"
	"github.com/kario-os/kario/ui"
)

// appSvcIDs are what the services hold of an app: the public halves of an
// app key (alias selftest) and of its push key, and its push token.
type appSvcIDs struct{ key, pushKey, token string }

// appSvcIDs asks the services for what they hold of the app, as the app's
// capabilities would, made if it had none.
func (c *Core) appSvcIDs(id string) (appSvcIDs, error) {
	var ids appSvcIDs
	var proof ui.KeyProof
	if err := c.broker.rpc(svc.Keystored, svc.KeySign, map[string]string{"app": id, "key": "selftest", "payload": "selftest"}, &proof); err != nil {
		return ids, fmt.Errorf("its key: %w", err)
	}
	var k ui.PushKeyRes
	if err := c.broker.rpc(svc.Keystored, svc.KeyPushKey, map[string]string{"app": id}, &k); err != nil {
		return ids, fmt.Errorf("its push key: %w", err)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := c.pushRPC(svc.PushRegister, map[string]string{"app": id}, &tok); err != nil {
		return ids, fmt.Errorf("its push token: %w", err)
	}
	return appSvcIDs{key: proof.AppPub, pushKey: k.Key, token: tok.Token}, nil
}

// appSvcStep is the step app-svc <app-id> save|new|gone [ms]: remember
// what the services hold of the app (appSvcIDs); find none of it the same
// as remembered (the same id installed again); or wait until the Shell
// owes the services nothing for the app (an uninstall's forget calls
// answered).
func (r *Runner) appSvcStep(arg string) error {
	rest, ms := lastNum(arg, 10000)
	f := strings.Fields(rest)
	if len(f) != 2 {
		return errors.New("usage: app-svc <app-id> save|new|gone [ms]")
	}
	id := f[0]
	if f[1] == "gone" {
		owed := func() []string {
			var out []string
			for s := range forgetCalls {
				if r.C.broker.forgets.owes(s, id) {
					out = append(out, s)
				}
			}
			sort.Strings(out)
			return out
		}
		if _, ok := r.waitFor(func(string) bool { return len(owed()) == 0 }, ms); !ok {
			return fmt.Errorf("%s: %v have not dropped what they kept for it", id, owed())
		}
		return nil
	}
	now, err := r.C.appSvcIDs(id)
	if err != nil {
		return fmt.Errorf("%s: %w", id, err)
	}
	switch f[1] {
	case "save":
		if r.svcSaved == nil {
			r.svcSaved = map[string]appSvcIDs{}
		}
		r.svcSaved[id] = now
	case "new":
		old, ok := r.svcSaved[id]
		if !ok {
			return fmt.Errorf("%s: nothing saved (app-svc %s save)", id, id)
		}
		var same []string
		if now.key == old.key {
			same = append(same, "its key")
		}
		if now.pushKey == old.pushKey {
			same = append(same, "its push key")
		}
		if now.token == old.token {
			same = append(same, "its push token")
		}
		if len(same) > 0 {
			return fmt.Errorf("%s installed again has the old %s", id, strings.Join(same, ", "))
		}
	default:
		return errors.New("usage: app-svc <app-id> save|new|gone [ms]")
	}
	return nil
}
