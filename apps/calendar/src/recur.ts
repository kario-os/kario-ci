// Recurrence (RFC 5545 §3.3.10): FREQ MINUTELY, HOURLY, DAILY, WEEKLY,
// MONTHLY or YEARLY with INTERVAL, COUNT or UNTIL, BYDAY (with an ordinal in
// a month or a year: 2MO, -1FR), BYMONTHDAY, BYMONTH, BYYEARDAY (a yearly,
// hourly or minutely rule's), BYWEEKNO (a yearly rule's), BYHOUR and
// BYMINUTE, BYSETPOS and WKST; BYSECOND only as 0, and no SECONDLY (times
// are minutes). Each BY part expands or limits a period's set as RFC
// 5545's table has it, BYSETPOS picks from the whole set of a period's
// starts. Occurrences are expanded on the event's own clock (wall times),
// so a weekly 09:00 stays at 09:00 over a daylight-saving change, and an
// hourly one keeps to the clock's hours; COUNT counts the occurrences
// before EXDATE takes any out, and RDATE's starts come on top of them.
// Any file may carry a rule, so its work is bounded: without COUNT the
// periods before the days asked for are stepped over, a period's starts
// are looked at in order only as far as needed, a rule that can make no
// more starts ends (at once where its parts say so, else after a whole
// cycle of the calendar without one), and an expansion that has done its
// Budget of work ends there.
import { addMonths, day, daysInMonth, type Day, type Wall, weekday, ymd } from "./dates";

export type Freq = "MINUTELY" | "HOURLY" | "DAILY" | "WEEKLY" | "MONTHLY" | "YEARLY";

const FREQS: Freq[] = ["MINUTELY", "HOURLY", "DAILY", "WEEKLY", "MONTHLY", "YEARLY"];

export interface ByDay {
  /** 0 Sunday to 6 Saturday. */
  wd: number;
  /** 0 every such day of the period; 1 the first, -1 the last, ... */
  n: number;
}

export interface Rule {
  freq: Freq;
  interval: number;
  count?: number;
  /** The last day an occurrence may start (inclusive), and its time when the rule gave one. */
  until?: Wall;
  byDay?: ByDay[];
  byMonthDay?: number[];
  byMonth?: number[];
  byYearDay?: number[];
  byWeekNo?: number[];
  byHour?: number[];
  byMinute?: number[];
  bySetPos?: number[];
  wkst: number;
}

/** The most occurrences a rule may count: what an import keeps. */
export const MAX_COUNT = 1000;

/** The work an expansion may still do: periods, and the days and starts it looks at. */
export interface Budget {
  left: number;
}

/** The work one expansion may do; a real rule needs a few thousand at most. */
export const MAX_WORK = 200_000;

const WD = ["SU", "MO", "TU", "WE", "TH", "FR", "SA"];

// Lists keep each value once, so that a long list of the same one costs no more than one.
function ints(s: string, lo: number, hi: number): number[] | undefined {
  const out: number[] = [];
  for (const p of s.split(",")) {
    if (!/^[+-]?\d{1,3}$/.test(p)) return undefined;
    const n = Number(p);
    if (n === 0 || Math.abs(n) < lo || Math.abs(n) > hi) return undefined;
    out.push(n);
  }
  return out.length ? [...new Set(out)] : undefined;
}

// A list of hours or minutes: 0 to hi, no sign.
function clock(s: string, hi: number): number[] | undefined {
  const out: number[] = [];
  for (const p of s.split(",")) {
    if (!/^\d{1,2}$/.test(p) || Number(p) > hi) return undefined;
    out.push(Number(p));
  }
  return out.length ? [...new Set(out)] : undefined;
}

/** The rule of an RRULE value, or undefined when it is not one this reads (the event then does not repeat). */
export function parseRule(value: string, until?: (s: string) => Wall | undefined): Rule | undefined {
  const parts = new Map<string, string>();
  for (const p of value.split(";")) {
    const i = p.indexOf("=");
    if (i <= 0) return undefined;
    parts.set(p.slice(0, i).toUpperCase(), p.slice(i + 1).toUpperCase());
  }
  const freq = FREQS.find((f) => f === parts.get("FREQ"));
  if (!freq) return undefined;
  const r: Rule = { freq, interval: 1, wkst: 1 };
  for (const [k, v] of parts) {
    switch (k) {
      case "FREQ":
        break;
      case "INTERVAL":
        if (!/^\d{1,4}$/.test(v) || Number(v) < 1) return undefined;
        r.interval = Number(v);
        break;
      case "COUNT":
        if (!/^\d{1,6}$/.test(v) || Number(v) < 1) return undefined;
        r.count = Math.min(Number(v), MAX_COUNT);
        break;
      case "UNTIL": {
        const u = until?.(v);
        if (!u) return undefined;
        r.until = u;
        break;
      }
      case "BYDAY": {
        const list: ByDay[] = [];
        const seen = new Set<string>();
        for (const p of v.split(",")) {
          const m = /^([+-]?\d{1,2})?(SU|MO|TU|WE|TH|FR|SA)$/.exec(p);
          if (!m) return undefined;
          const n = m[1] ? Number(m[1]) : 0;
          if (Math.abs(n) > 53) return undefined;
          if (seen.has(n + m[2])) continue;
          seen.add(n + m[2]);
          list.push({ wd: WD.indexOf(m[2]), n });
        }
        r.byDay = list;
        break;
      }
      case "BYMONTHDAY":
        if (!(r.byMonthDay = ints(v, 1, 31))) return undefined;
        break;
      case "BYMONTH":
        if (!(r.byMonth = ints(v, 1, 12)) || r.byMonth.some((n) => n < 0)) return undefined;
        break;
      case "BYYEARDAY":
        if (!(r.byYearDay = ints(v, 1, 366))) return undefined;
        break;
      case "BYWEEKNO":
        if (!(r.byWeekNo = ints(v, 1, 53))) return undefined;
        break;
      case "BYHOUR":
        if (!(r.byHour = clock(v, 23))) return undefined;
        break;
      case "BYMINUTE":
        if (!(r.byMinute = clock(v, 59))) return undefined;
        break;
      case "BYSECOND":
        if (!/^0{1,2}$/.test(v)) return undefined;
        break;
      case "BYSETPOS":
        if (!(r.bySetPos = ints(v, 1, 366))) return undefined;
        break;
      case "WKST":
        if (!WD.includes(v)) return undefined;
        r.wkst = WD.indexOf(v);
        break;
      default:
        return undefined;
    }
  }
  if (r.count && r.until) return undefined;
  // What RFC 5545 says MUST NOT be: BYWEEKNO outside a yearly rule,
  // BYYEARDAY in a daily, weekly or monthly one, BYMONTHDAY in a weekly
  // one, an ordinal BYDAY with BYWEEKNO.
  if (r.byWeekNo && r.freq !== "YEARLY") return undefined;
  if (r.byYearDay && (r.freq === "DAILY" || r.freq === "WEEKLY" || r.freq === "MONTHLY")) return undefined;
  if (r.byMonthDay && r.freq === "WEEKLY") return undefined;
  if (r.byWeekNo && r.byDay?.some((b) => b.n !== 0)) return undefined;
  return r;
}

/** The RRULE value of a rule (UNTIL written by the caller, who knows its zone). */
export function formatRule(r: Rule, until?: (w: Wall) => string): string {
  const p = [`FREQ=${r.freq}`];
  if (r.interval > 1) p.push(`INTERVAL=${r.interval}`);
  if (r.count) p.push(`COUNT=${r.count}`);
  if (r.until && until) p.push(`UNTIL=${until(r.until)}`);
  if (r.byDay?.length) p.push("BYDAY=" + r.byDay.map((b) => (b.n ? String(b.n) : "") + WD[b.wd]).join(","));
  if (r.byMonthDay?.length) p.push("BYMONTHDAY=" + r.byMonthDay.join(","));
  if (r.byMonth?.length) p.push("BYMONTH=" + r.byMonth.join(","));
  if (r.byYearDay?.length) p.push("BYYEARDAY=" + r.byYearDay.join(","));
  if (r.byWeekNo?.length) p.push("BYWEEKNO=" + r.byWeekNo.join(","));
  if (r.byHour?.length) p.push("BYHOUR=" + r.byHour.join(","));
  if (r.byMinute?.length) p.push("BYMINUTE=" + r.byMinute.join(","));
  if (r.bySetPos?.length) p.push("BYSETPOS=" + r.bySetPos.join(","));
  if (r.wkst !== 1) p.push("WKST=" + WD[r.wkst]);
  return p.join(";");
}

/** Whether the rule has parts the event editor has no choice for (it keeps them as they are). */
export function beyondEditor(r: Rule | undefined): boolean {
  return !!(r && (r.byHour || r.byMinute || r.byWeekNo || r.byYearDay || r.freq === "HOURLY" || r.freq === "MINUTELY"));
}

// Whether a day passes the BY parts that limit the days of an hourly or
// minutely rule (BYMONTH, BYYEARDAY, BYMONTHDAY, BYDAY's weekdays).
function dayAllowed(r: Rule, d: Day): boolean {
  const [y, m, dd] = ymd(d);
  if (r.byMonth && !r.byMonth.includes(m)) return false;
  if (r.byYearDay) {
    const len = day(y + 1, 1, 1) - day(y, 1, 1);
    const k = d - day(y, 1, 1) + 1;
    if (!r.byYearDay.some((n) => (n > 0 ? n : len + n + 1) === k)) return false;
  }
  if (r.byMonthDay && !monthDays(y, m, r.byMonthDay).includes(d)) return false;
  return !r.byDay || r.byDay.some((b) => b.wd === weekday(d));
}

// The minute (day * 1440 + minute) an hourly or minutely rule's period i
// starts at: the start's hour or minute, i * INTERVAL on.
function periodStart(r: Rule, start: Wall, i: number): number {
  const base = start.day * 1440 + (r.freq === "HOURLY" ? Math.floor(start.min / 60) * 60 : start.min);
  return base + i * r.interval * SPAN[r.freq];
}

// The n-th day of the weekday wd from first on, over len days (n < 0 counts from the end).
function nth(first: Day, len: number, wd: number, n: number): Day | undefined {
  const last = first + len - 1;
  const d = n > 0 ? first + ((wd - weekday(first) + 7) % 7) + (n - 1) * 7 : last - ((weekday(last) - wd + 7) % 7) + (n + 1) * 7;
  return d >= first && d <= last ? d : undefined;
}

// The days of a month BYDAY picks (n counts within the month).
function monthByDay(y: number, m: number, bd: ByDay[]): Day[] {
  const first = day(y, m, 1);
  const len = daysInMonth(y, m);
  const out: Day[] = [];
  for (const b of bd) {
    if (b.n === 0) {
      for (let d = 0; d < len; d++) if (weekday(first + d) === b.wd) out.push(first + d);
    } else {
      const d = nth(first, len, b.wd, b.n);
      if (d !== undefined) out.push(d);
    }
  }
  return out;
}

function monthDays(y: number, m: number, list: number[]): Day[] {
  const len = daysInMonth(y, m);
  const out: Day[] = [];
  for (const n of list) {
    const d = n > 0 ? n : len + n + 1;
    if (d >= 1 && d <= len) out.push(day(y, m, d));
  }
  return out;
}

// The candidate days of one month for a monthly rule.
function inMonth(r: Rule, y: number, m: number, startDay: number): Day[] {
  if (r.byMonthDay && r.byDay) {
    const allowed = new Set(r.byDay.map((b) => b.wd));
    return monthDays(y, m, r.byMonthDay).filter((d) => allowed.has(weekday(d)));
  }
  if (r.byMonthDay) return monthDays(y, m, r.byMonthDay);
  if (r.byDay) return monthByDay(y, m, r.byDay);
  return startDay <= daysInMonth(y, m) ? [day(y, m, startDay)] : [];
}

// The first day of week 1 of year y: weeks start on wkst, and week 1 is
// the first with at least four days in the year (the one with 4 January).
function week1(y: number, wkst: number): Day {
  const j4 = day(y, 1, 4);
  return j4 - ((weekday(j4) - wkst + 7) % 7);
}

/** A day's week number in its own week-numbering year, and how many weeks that year has. */
export function weekNo(d: Day, wkst: number): { n: number; weeks: number } {
  let y = ymd(d)[0];
  let w1 = week1(y, wkst);
  if (d < w1) w1 = week1(--y, wkst);
  else if (d >= week1(y + 1, wkst)) w1 = week1(++y, wkst);
  return { n: Math.floor((d - w1) / 7) + 1, weeks: (week1(y + 1, wkst) - w1) / 7 };
}

// The days of year y a yearly rule picks. Every BY part of a day narrows
// the year's days (an expansion of the year that the others then limit:
// the same set RFC 5545's table makes); without any, the start's month
// and day. BYDAY's ordinals count within each BYMONTH month, else within
// the year. A day of week 1 of the next year in late December, or of the
// last week of the year before in early January, is in year y's set.
// Only days that can pass are tested: BYDAY's ordinal days when it has no
// others, else BYMONTHDAY's days of the months (all twelve without
// BYMONTH), else BYYEARDAY's days, else the days of BYWEEKNO's weeks, else
// the months' days.
function inYear(r: Rule, y: number, startDay: number, budget: Budget): Day[] {
  const [, sm, sd] = ymd(startDay);
  const dayParts = r.byWeekNo || r.byYearDay || r.byMonthDay || r.byDay;
  const months = r.byMonth ?? (dayParts ? undefined : [sm]);
  const mdays = r.byMonthDay ?? (dayParts ? undefined : [sd]);
  const first = day(y, 1, 1);
  const len = day(y + 1, 1, 1) - first;
  let any: Set<number> | undefined;
  let nths: Set<Day> | undefined;
  if (r.byDay) {
    any = new Set(r.byDay.filter((b) => b.n === 0).map((b) => b.wd));
    nths = new Set();
    for (const b of r.byDay) {
      if (b.n === 0) continue;
      if (months) {
        for (const m of months) {
          const d = nth(day(y, m, 1), daysInMonth(y, m), b.wd, b.n);
          if (d !== undefined) nths.add(d);
        }
      } else {
        const d = nth(first, len, b.wd, b.n);
        if (d !== undefined) nths.add(d);
      }
    }
  }
  const ydays = r.byYearDay && fromStart(r.byYearDay)(len);
  const mset = mdays && fromStart(mdays);
  const wset = r.byWeekNo && fromStart(r.byWeekNo);
  let cand: Day[] = [];
  if (nths && !any!.size) cand = [...nths];
  else if (mdays) cand = (months ?? MONTHS).flatMap((m) => monthDays(y, m, mdays));
  else if (ydays) cand = [...ydays].filter((k) => k >= 1 && k <= len).map((k) => first + k - 1);
  else if (wset) {
    // A day of year y is in a week of its own week-numbering year: y - 1, y or y + 1.
    for (let wy = y - 1; wy <= y + 1; wy++) {
      const w1 = week1(wy, r.wkst);
      const weeks = (week1(wy + 1, r.wkst) - w1) / 7;
      for (const k of wset(weeks)) {
        if (k < 1 || k > weeks) continue;
        for (let d = w1 + (k - 1) * 7; d < w1 + k * 7; d++) if (d >= first && d < first + len) cand.push(d);
      }
    }
  } else if (months) cand = months.flatMap((m) => Array.from({ length: daysInMonth(y, m) }, (_, k) => day(y, m, 1) + k));
  else cand = Array.from({ length: len }, (_, k) => first + k);
  cand = ascending(cand);
  budget.left -= cand.length;
  const out: Day[] = [];
  for (const d of cand) {
    const [, m, dd] = ymd(d);
    if (months && !months.includes(m)) continue;
    if (ydays && !ydays.has(d - first + 1)) continue;
    if (mset && !mset(daysInMonth(y, m)).has(dd)) continue;
    if (wset) {
      const w = weekNo(d, r.wkst);
      if (!wset(w.weeks).has(w.n)) continue;
    }
    if (any && nths && !any.has(weekday(d)) && !nths.has(d)) continue;
    out.push(d);
  }
  return out;
}

// A list counted from either end (BYYEARDAY, BYMONTHDAY, BYWEEKNO) as
// numbers from 1, for each length of what it counts in.
function fromStart(list: number[]): (len: number) => Set<number> {
  const memo = new Map<number, Set<number>>();
  return (len) => {
    let s = memo.get(len);
    if (!s) memo.set(len, (s = new Set(list.map((n) => (n > 0 ? n : len + n + 1)))));
    return s;
  };
}

const ascending = (a: number[]) => [...new Set(a)].sort((x, y) => x - y);

const MONTHS = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12];

// The times of day an occurrence starts at (BYHOUR and BYMINUTE expand the
// start's), as minutes after midnight, in order.
function times(r: Rule, startMin: number): number[] {
  const hs = r.byHour ?? [Math.floor(startMin / 60)];
  const ms = r.byMinute ?? [startMin % 60];
  const out: number[] = [];
  for (const h of hs) for (const m of ms) out.push(h * 60 + m);
  return ascending(out);
}

// A period's starts in order: each of days at each of tm (minutes after
// midnight), both in order, or with BYSETPOS the ones at picks, their
// places in that order. They are looked at one by one, so that a period
// of many (every minute of a year) costs only those needed.
interface Starts {
  days: Day[];
  tm: number[];
  picks?: number[];
}

const NONE: Starts = { days: [], tm: [] };

function starts(days: Day[], tm: number[], pos?: number[]): Starts {
  const ds = ascending(days);
  if (!pos) return { days: ds, tm };
  const n = ds.length * tm.length;
  return { days: ds, tm, picks: ascending(pos.map((p) => (p > 0 ? p - 1 : n + p)).filter((k) => k >= 0 && k < n)) };
}

// The first day of period i (the i-th minute, hour, day, week, month or year after the start's).
function periodDay(r: Rule, start: Wall, i: number): Day {
  const [y, m] = ymd(start.day);
  switch (r.freq) {
    case "MINUTELY":
    case "HOURLY":
      return Math.floor(periodStart(r, start, i) / 1440);
    case "DAILY":
      return start.day + i * r.interval;
    case "WEEKLY":
      return start.day - ((weekday(start.day) - r.wkst + 7) % 7) + i * 7 * r.interval;
    case "MONTHLY":
      return addMonths(day(y, m, 1), i * r.interval);
    case "YEARLY":
      return day(y + i * r.interval, 1, 1);
  }
}

// The candidate starts of period i; tm: times(r, start.min).
function period(r: Rule, start: Wall, i: number, tm: number[], budget: Budget): Starts {
  const first = periodDay(r, start, i);
  switch (r.freq) {
    case "MINUTELY":
    case "HOURLY": {
      const at = periodStart(r, start, i);
      if (!dayAllowed(r, first)) return NONE;
      const hour = Math.floor((at % 1440) / 60);
      if (r.byHour && !r.byHour.includes(hour)) return NONE;
      if (r.freq === "MINUTELY") return r.byMinute && !r.byMinute.includes(at % 60) ? NONE : starts([first], [at % 1440], r.bySetPos);
      return starts([first], ascending((r.byMinute ?? [start.min % 60]).map((mi) => hour * 60 + mi)), r.bySetPos);
    }
    case "DAILY": {
      const [ty, tmo] = ymd(first);
      if (r.byMonth && !r.byMonth.includes(tmo)) return NONE;
      if (r.byMonthDay && !monthDays(ty, tmo, r.byMonthDay).includes(first)) return NONE;
      if (r.byDay && !r.byDay.some((b) => b.wd === weekday(first))) return NONE;
      return starts([first], tm, r.bySetPos);
    }
    case "WEEKLY": {
      const wds = r.byDay?.length ? r.byDay.map((b) => b.wd) : [weekday(start.day)];
      let days = wds.map((wd) => first + ((wd - r.wkst + 7) % 7));
      if (r.byMonth) days = days.filter((t) => r.byMonth!.includes(ymd(t)[1]));
      return starts(days, tm, r.bySetPos);
    }
    case "MONTHLY": {
      const [fy, fm] = ymd(first);
      if (r.byMonth && !r.byMonth.includes(fm)) return NONE;
      return starts(inMonth(r, fy, fm, ymd(start.day)[2]), tm, r.bySetPos);
    }
    case "YEARLY":
      return starts(inYear(r, ymd(first)[0], start.day, budget), tm, r.bySetPos);
  }
}

// The most minutes one period takes, for stepping over periods (a jump
// never passes the window).
const SPAN: Record<Freq, number> = { MINUTELY: 1, HOURLY: 60, DAILY: 1440, WEEKLY: 7 * 1440, MONTHLY: 31 * 1440, YEARLY: 366 * 1440 };

// The periods in a cycle of the calendar: in 400 years (146097 days,
// 20871 weeks) the dates and their weekdays come round again, so a rule
// with no start in that many periods in a row has none to come.
const CYCLE: Record<Freq, number> = { MINUTELY: 146097 * 1440, HOURLY: 146097 * 24, DAILY: 146097, WEEKLY: 20871, MONTHLY: 4800, YEARLY: 400 };

// The first period of an hourly or minutely rule from minute k on.
function periodFrom(r: Rule, start: Wall, k: number): number {
  return Math.max(0, Math.ceil((k - periodStart(r, start, 0)) / (r.interval * SPAN[r.freq])));
}

const gcd = (a: number, b: number): number => (b ? gcd(b, a % b) : a);

// Whether a rule can make no start after DTSTART, whatever the day:
// BYSETPOS past the most starts its periods have, or an hourly or minutely
// rule whose steps never come to an hour (or minute) BYHOUR and BYMINUTE allow.
function never(r: Rule, start: Wall, tm: number[]): boolean {
  const weekdays = r.byDay ? new Set(r.byDay.map((b) => b.wd)).size : 1;
  const most = r.freq === "MINUTELY" ? 1 : r.freq === "HOURLY" ? (r.byMinute?.length ?? 1) : r.freq === "WEEKLY" ? weekdays * tm.length : (tm.length * SPAN[r.freq]) / 1440;
  if (r.bySetPos?.every((p) => Math.abs(p) > most)) return true;
  if (r.freq === "HOURLY" && r.byHour) {
    const g = gcd(r.interval, 24);
    const h0 = Math.floor(start.min / 60);
    return !r.byHour.some((h) => (h - h0 + 24) % g === 0);
  }
  if (r.freq === "MINUTELY" && (r.byHour || r.byMinute)) {
    const g = gcd(r.interval, 1440);
    for (let t = start.min % g; t < 1440; t += g) {
      if ((!r.byHour || r.byHour.includes(Math.floor(t / 60))) && (!r.byMinute || r.byMinute.includes(t % 60))) return false;
    }
    return true;
  }
  return false;
}

// The first day after d that BYMONTH and BYMONTHDAY can allow, looking at
// most four years on (to a February 29th); past them, the month after.
function nextDay(r: Rule, d: Day): Day {
  if (!r.byMonth && !r.byMonthDay) return d + 1;
  const [y, m] = ymd(d);
  for (let k = 0; k <= 48; k++) {
    const t = y * 12 + m - 1 + k;
    const [ty, tm] = [Math.floor(t / 12), (t % 12) + 1];
    if (r.byMonth && !r.byMonth.includes(tm)) continue;
    const first = day(ty, tm, 1);
    const end = first + daysInMonth(ty, tm);
    let best = Infinity;
    for (const x of r.byMonthDay ? monthDays(ty, tm, r.byMonthDay) : [Math.max(first, d + 1)]) if (x > d && x < end && x < best) best = x;
    if (best < Infinity) return best;
  }
  const t = y * 12 + m + 48;
  return day(Math.floor(t / 12), (t % 12) + 1, 1);
}

/**
 * The starts of the occurrences of an event starting at start (its first
 * occurrence, whatever the rule says) whose day is from..to, at most
 * limit, in order; excluded holds the starts EXDATE takes out (as minutes:
 * day * 1440 + minute), extra RDATE's starts. budget bounds the rule's
 * work (several expansions may share one): spent, the rule ends there.
 */
export function expand(start: Wall, rule: Rule | undefined, from: Day, to: Day, excluded: Set<number> = new Set(), limit = 1000, extra: Wall[] = [], budget: Budget = { left: MAX_WORK }): Wall[] {
  const out = expandRule(start, rule, from, to, excluded, limit, budget);
  if (!extra.length) return out;
  const seen = new Set(out.map((w) => w.day * 1440 + w.min));
  for (const w of extra) {
    const k = w.day * 1440 + w.min;
    if (w.day >= from && w.day <= to && !excluded.has(k) && !seen.has(k)) {
      seen.add(k);
      out.push(w);
    }
  }
  return out.sort((a, b) => a.day * 1440 + a.min - (b.day * 1440 + b.min)).slice(0, limit);
}

function expandRule(start: Wall, rule: Rule | undefined, from: Day, to: Day, excluded: Set<number>, limit: number, budget: Budget): Wall[] {
  const out: Wall[] = [];
  const keep = (w: Wall) => {
    if (w.day >= from && w.day <= to && !excluded.has(w.day * 1440 + w.min)) out.push(w);
  };
  keep(start);
  if (!rule) return out;
  const tm = times(rule, start.min);
  if (never(rule, start, tm)) return out;
  let count = 1;
  const startKey = start.day * 1440 + start.min;
  const untilKey = rule.until ? rule.until.day * 1440 + rule.until.min : Infinity;
  const last = Math.min(to, rule.until?.day ?? Infinity);
  const fine = rule.freq === "HOURLY" || rule.freq === "MINUTELY";
  // What a period costs besides its days and starts: its BY parts' lists.
  const weight = 1 + [rule.byDay, rule.byMonthDay, rule.byMonth, rule.byYearDay, rule.byWeekNo, rule.byHour, rule.byMinute, rule.bySetPos].reduce((n, l) => n + (l?.length ?? 0), 0);
  // Without COUNT, periods before the window can be stepped over, and a period's days before it.
  let i = 0;
  if (!rule.count && from > start.day) {
    i = Math.max(0, Math.floor(((from - start.day) * 1440) / (SPAN[rule.freq] * rule.interval)) - 2);
  }
  const lo = rule.count ? start.day : Math.max(start.day, from);
  let empty = -1;
  for (; budget.left > 0 && out.length < limit; i++) {
    const s = period(rule, start, i, tm, budget);
    budget.left -= weight + s.days.length;
    const n = s.picks ? s.picks.length : s.days.length * s.tm.length;
    if (n === 0) {
      if (empty < 0) empty = i;
      if (i - empty >= CYCLE[rule.freq]) break;
      if (fine) {
        // Step over the rest of a day (to one BYMONTH and BYMONTHDAY can
        // allow), of an hour (to one BYHOUR allows), or to a minute BYMINUTE allows.
        const at = periodStart(rule, start, i);
        const d = Math.floor(at / 1440);
        if (d > last) break;
        const hour = Math.floor((at % 1440) / 60);
        let next = at + 1;
        if (!dayAllowed(rule, d)) next = nextDay(rule, d) * 1440;
        else if (rule.byHour && !rule.byHour.includes(hour)) {
          const later = rule.byHour.filter((h) => h > hour);
          next = d * 1440 + (later.length ? Math.min(...later) * 60 : 1440);
        } else if (rule.freq === "MINUTELY" && rule.byMinute) {
          const later = rule.byMinute.filter((mi) => mi > at % 60);
          next = at - (at % 60) + (later.length ? Math.min(...later) : 60);
        }
        i = Math.max(i, periodFrom(rule, start, next) - 1);
        continue;
      }
      if (rule.freq === "DAILY") i = Math.max(i, Math.ceil((nextDay(rule, periodDay(rule, start, i)) - start.day) / rule.interval) - 1);
      // Past the window with nothing in it (Feb 30th): stop.
      if (periodDay(rule, start, i) > last) break;
      continue;
    }
    empty = -1;
    const T = s.tm.length;
    let j = 0;
    if (!s.picks) {
      let k = 0;
      while (k < s.days.length && s.days[k] < lo) k++;
      j = k * T;
    }
    let done = false;
    for (; j < n; j++) {
      const p = s.picks ? s.picks[j] : j;
      const k = s.days[Math.floor(p / T)] * 1440 + s.tm[p % T];
      if (k <= startKey) continue;
      count++;
      if (k > untilKey || Math.floor(k / 1440) > to || (rule.count && count > rule.count) || --budget.left < 0) {
        done = true;
        break;
      }
      keep({ day: Math.floor(k / 1440), min: k % 1440 });
      if (out.length >= limit) break;
    }
    if (done) break;
  }
  return out;
}

/** The start of the last occurrence a rule makes (COUNT or UNTIL), undefined when it goes on. */
export function lastStart(start: Wall, rule: Rule | undefined): Wall | undefined {
  if (!rule) return start;
  if (!rule.count && !rule.until) return undefined;
  const all = expandRule(start, rule, start.day, rule.until?.day ?? start.day + 366 * 200, new Set(), MAX_COUNT + 1, { left: MAX_WORK });
  return all.at(-1) ?? start;
}
