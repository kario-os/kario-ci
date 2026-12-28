package main

// kept keeps what presses changed at once on a page from the page's
// refresh, as the radios' switches are (radioGen): the system answers a
// load with the state it had then, and the answers come in any order. A
// load asked for before the latest press, or while one is unanswered, is
// not shown, nor one older than the load shown.
type kept struct{ gen, busy, seq, shown int }

// load numbers a load as it is asked for; fresh says, with its answer,
// whether to show it.
func (k *kept) load() (fresh func() bool) {
	k.seq++
	seq, gen, idle := k.seq, k.gen, k.busy == 0
	return func() bool {
		if !idle || gen != k.gen || seq <= k.shown {
			return false
		}
		k.shown = seq
		return true
	}
}

// press counts a change kept at once as it is sent; answered, called with
// the system's answer, says whether no press came since (the answer has
// the last word).
func (k *kept) press() (answered func() bool) {
	k.gen++
	k.busy++
	gen := k.gen
	return func() bool {
		k.busy--
		return gen == k.gen
	}
}
