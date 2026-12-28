// What telephonyd tells systemd, which runs it on the phone
// (phone-telephonyd.service), through libsystemd's sd_notify: built only
// with libsystemd (TEL_SYSTEMD), as the ModemManager backend is.
#pragma once

#include "loop.hpp"

namespace tel {

// systemd counts the unit's automatic restarts over the whole boot, so its
// RestartSteps= delays, 1 s up to 30 s, stayed at their longest after a
// few crashes however far apart. Once the loop has run for a minute, this
// has systemd count them from naught again, once (RESTART_RESET=1, systemd
// 258 and later; the unit's NotifyAccess=main lets it through).
void reset_restarts_when_steady(Loop& loop);

// systemd's watchdog (the unit's WatchdogSec=), when it watches this
// process (sd_watchdog_enabled: WATCHDOG_USEC, and a WATCHDOG_PID that is
// this one's): WATCHDOG=1 from the loop's turn, at most once a beat, a
// quarter of the timeout, on the whole beats of the monotonic clock the Go
// services' sdwatch keeps. A timer or handler that does not return stops
// the pets with the loop, and systemd ends telephonyd and starts it again;
// a timer or thread petting on its own would keep it hung.
void pet_watchdog(Loop& loop);

}  // namespace tel
