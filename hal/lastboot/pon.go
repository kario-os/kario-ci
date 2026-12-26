package lastboot

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// The causes the PMIC's reasons prove for a boot that ended without a
// shutdown (Restart.Cause).
const (
	// CausePowerKey: the power key held to the PMIC's reset (KPDPWR's S2,
	// with the reset line, or the keys to the S3 reset).
	CausePowerKey = "power-key"
	// CausePSHold: the SoC dropped PS_HOLD: its watchdog's bite, the
	// firmware, or a restart that skipped the shutdown.
	CausePSHold = "ps-hold"
	// CausePMICWatchdog: the PMIC's own watchdog.
	CausePMICWatchdog = "pmic-watchdog"
	// CauseUnderVoltage: the PMIC's under-voltage lockout: the battery ran
	// out or was disconnected.
	CauseUnderVoltage = "under-voltage"
	// CauseSMPL: a sudden momentary power loss the PMIC turned the phone
	// back on after.
	CauseSMPL = "smpl"
)

// Pon is what the PMIC's power-on block recorded of how the boot before
// ended, from the line kario-bsp's qcom-pon patch logs at the start of
// this boot ("PON reasons: subtype=0x04 pon_reason1=0x01 ..."). The
// registers' layout and the bits' names are Qualcomm's downstream
// qpnp-power-on driver's (the patch's message); not checked on a phone.
type Pon struct {
	// Regs is the registers as the line has them.
	Regs string `json:"regs"`
	// Warm: a warm reset started this boot (WARM_RESET_REASON1 not 0, or
	// gen1's WARM_RESET_REASON2 TFT bit); its bits have no public names.
	Warm bool `json:"warm,omitempty"`
	// On names PON_REASON1's bits, Off the power-off reason's: gen1's
	// POFF_REASON1/2, gen2's registers PON_OFF_REASON points to.
	On  []string `json:"on,omitempty"`
	Off []string `json:"off,omitempty"`
}

var (
	ponLine = regexp.MustCompile(`PON reasons: ((?:[a-z0-9_]+=0x[0-9a-f]{2}(?: |$))+)`)
	ponReg  = regexp.MustCompile(`([a-z0-9_]+)=0x([0-9a-f]{2})`)

	ponOnNames    = [8]string{"hard-reset", "smpl", "rtc", "dc", "usb", "pon1", "cbl", "kpd"}
	ponPoffNames  = [16]string{"soft", "ps-hold", "pmic-wd", "gp1", "gp2", "kpdpwr-and-resin", "resin", "kpdpwr", 11: "charger", "tft", "uvlo", "otst3", "stage3"}
	ponFaultNames = [16]string{"gp-fault0", "gp-fault1", "gp-fault2", "gp-fault3", "mbg-fault", "ovlo", "uvlo", "avdd-rb", 11: "fault-n", "pbs-watchdog", "pbs-nack", "restart-pon", "otst3"}
	ponS3Names    = [8]string{4: "s3-fault-n", "s3-pbs-watchdog", "s3-pbs-nack", "s3-kpdpwr-andor-resin"}

	// The power-off reasons that name each reset cause.
	ponResets = map[string]string{
		"kpdpwr": CausePowerKey, "kpdpwr-and-resin": CausePowerKey, "s3-kpdpwr-andor-resin": CausePowerKey,
		"ps-hold": CausePSHold, "pmic-wd": CausePMICWatchdog,
	}
)

// PMIC peripheral subtypes (PON_PERPH_SUBTYPE): gen1, gen1's one-register
// kind, gen2; the secondary PMICs' are skipped.
const (
	ponPrimary     = 0x01
	ponOneReg      = 0x03
	ponGen2Primary = 0x04
)

// PonIn is the primary PMIC's reasons in lines, a kernel log one message
// a line; false when no line has them.
func PonIn(lines []string) (Pon, bool) {
	for _, l := range lines {
		m := ponLine.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		regs := map[string]uint{}
		for _, r := range ponReg.FindAllStringSubmatch(m[1], -1) {
			v, _ := strconv.ParseUint(r[2], 16, 8)
			regs[r[1]] = uint(v)
		}
		st, hasSubtype := regs["subtype"]
		if _, hasOn := regs["pon_reason1"]; !hasSubtype || !hasOn {
			continue
		}
		p := Pon{Regs: strings.TrimSpace(m[1]), On: bitNames(ponOnNames[:], regs["pon_reason1"])}
		switch st {
		case ponPrimary, ponOneReg:
			p.Warm = regs["warm_reset_reason1"] != 0 || regs["warm_reset_reason2"]&(1<<4) != 0
			p.Off = bitNames(ponPoffNames[:], regs["poff_reason1"]|regs["poff_reason2"]<<8)
		case ponGen2Primary:
			p.Warm = regs["warm_reset_reason1"] != 0
			off := regs["off_reason"]
			if off&(1<<7) != 0 {
				p.Off = append(p.Off, bitNames(ponPoffNames[:8], regs["poff_reason1"])...)
			}
			if off&(1<<6) != 0 {
				p.Off = append(p.Off, bitNames(ponFaultNames[:], regs["fault_reason1"]|regs["fault_reason2"]<<8)...)
			}
			if off&(1<<5) != 0 {
				p.Off = append(p.Off, bitNames(ponS3Names[:], regs["s3_reset_reason"])...)
			}
		default:
			continue
		}
		return p, true
	}
	return Pon{}, false
}

func bitNames(names []string, bits uint) []string {
	var out []string
	for i, n := range names {
		if bits&(1<<i) != 0 && n != "" {
			out = append(out, n)
		}
	}
	return out
}

// cause is the cause p proves, and whether it is a reset's (else a power
// loss's); "" where it proves none. A warm reset's bits have no public
// names; the power-off reasons are this power-on's only after a hard
// reset (else they may be an older power-off's), and name one reset
// cause or none.
func (p Pon) cause() (cause string, reset bool) {
	switch {
	case p.Warm:
		return "", false
	case slices.Contains(p.On, "hard-reset"):
		for _, o := range p.Off {
			switch c := ponResets[o]; {
			case c == "" || c == cause:
			case cause != "":
				return "", false
			default:
				cause = c
			}
		}
		return cause, cause != ""
	case slices.Contains(p.On, "smpl"):
		return CauseSMPL, false
	case slices.Contains(p.Off, "uvlo"):
		return CauseUnderVoltage, false
	}
	return "", false
}

// proves is the reason and cause of a boot classified as reason once p
// is known: a reset gets the reset cause p proves; a power loss the power
// loss's, or becomes a reset (one that did not keep the memory) where p
// proves a reset. Other reasons stand as they are.
func (p Pon) proves(reason string) (string, string) {
	cause, reset := p.cause()
	switch {
	case cause == "":
	case reset && (reason == Reset || reason == PowerLoss):
		return Reset, cause
	case !reset && reason == PowerLoss:
		return PowerLoss, cause
	}
	return reason, ""
}

// instead is what p proves came of a shutdown to asked where it was not
// that: a restart is the PMIC's hard reset (warm where the kernel was
// told so), so a restart after which the PMIC powered on cold by other
// means powered off instead, and a power-off after which it reset
// restarted instead. "" where p proves neither.
func (p Pon) instead(asked string) string {
	reset := p.Warm || slices.Contains(p.On, "hard-reset")
	switch {
	case asked == ShutdownRestart && !reset && len(p.On) > 0:
		return ShutdownPowerOff
	case asked == ShutdownPowerOff && reset:
		return ShutdownRestart
	}
	return ""
}

// startWords tell what powered the PMIC on (Pon.On); the other bits go
// by their names.
var startWords = map[string]string{
	"kpd": "the power key", "usb": "a charger (USB)", "dc": "a charger (DC)", "rtc": "an alarm (the RTC)",
	"smpl": "the PMIC after a sudden momentary power loss",
}

// startedBy is what powered the PMIC on, in words.
func (p Pon) startedBy() string {
	var by []string
	for _, o := range p.On {
		by = append(by, cmp.Or(startWords[o], o))
	}
	if len(by) == 0 {
		return "nothing the PMIC names"
	}
	return strings.Join(by, " and ")
}

func (p Pon) String() string {
	state := "cold"
	if p.Warm {
		state = "warm"
	}
	none := func(s []string) string {
		if len(s) == 0 {
			return "none"
		}
		return strings.Join(s, ",")
	}
	return fmt.Sprintf("%s (%s; on: %s; off: %s)", p.Regs, state, none(p.On), none(p.Off))
}

// kernelLog is the running kernel's log (root only; "" where it cannot be
// read): the PMIC's line is logged at its probe, early in the boot.
func kernelLog() string {
	n, err := unix.Klogctl(unix.SYSLOG_ACTION_SIZE_BUFFER, nil)
	if err != nil || n <= 0 {
		return ""
	}
	buf := make([]byte, n)
	if n, err = unix.Klogctl(unix.SYSLOG_ACTION_READ_ALL, buf); err != nil {
		return ""
	}
	return string(buf[:n])
}
