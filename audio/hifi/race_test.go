//go:build race

package hifi

// raceEnabled: opus-go's encoder, which the Opus test makes its file with,
// stops at the race detector's pointer checks (checkptr; docs/40-testing.md
// §7, scripts/ci-plan.py's RACE_LEFT_OUT).
const raceEnabled = true
