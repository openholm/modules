// The opening hours of a location as the grid shows them, and as they are stored (organization's hours rows:
// {days, opens, closes}, two rows for one day: a break). The grid writes the same stored shape.

export const DAYS = ["mo", "tu", "we", "th", "fr", "sa", "su"] as const;
export type Day = (typeof DAYS)[number];

export interface Row {
  days: Day[];
  opens: string;
  closes: string;
}

export interface Range {
  opens: string;
  closes: string;
}

// A day's ranges, sorted by opening time; none: closed.
export type Week = Record<Day, Range[]>;

// The schema's time: HH:mm, 00:00 to 23:59.
const TIME = /^([01][0-9]|2[0-3]):[0-5][0-9]$/;

export function emptyWeek(): Week {
  return { mo: [], tu: [], we: [], th: [], fr: [], sa: [], su: [] };
}

const isDay = (v: unknown): v is Day => typeof v === "string" && (DAYS as readonly string[]).includes(v);

// The week of stored rows; null when the grid cannot show them: more than two ranges a day, a row with no days, a day
// it does not know or a time not HH:mm. No value is a closed week.
export function toWeek(rows: unknown): Week | null {
  const week = emptyWeek();
  if (rows === undefined || rows === null) return week;
  if (!Array.isArray(rows)) return null;
  for (const r of rows) {
    if (typeof r !== "object" || r === null) return null;
    const { days, opens, closes } = r as Partial<Row>;
    if (!Array.isArray(days) || days.length === 0 || !days.every(isDay)) return null;
    if (typeof opens !== "string" || typeof closes !== "string" || !TIME.test(opens) || !TIME.test(closes)) return null;
    for (const d of days) week[d].push({ opens, closes });
  }
  for (const d of DAYS) {
    if (week[d].length > 2) return null;
    week[d].sort((a, b) => a.opens.localeCompare(b.opens));
  }
  return week;
}

// The rows of a week: the days with equal hours, Monday first, share one row per range. Seven groups of at most two
// ranges keep within the schema's 14 rows.
export function toRows(week: Week): Row[] {
  const groups: { key: string; ranges: Range[]; days: Day[] }[] = [];
  for (const d of DAYS) {
    const ranges = week[d];
    if (ranges.length === 0) continue;
    const key = JSON.stringify(ranges);
    const group = groups.find((g) => g.key === key);
    if (group) group.days.push(d);
    else groups.push({ key, ranges, days: [d] });
  }
  return groups.flatMap((g) => g.ranges.map((r) => ({ days: [...g.days], opens: r.opens, closes: r.closes })));
}

// The days of stored row index: where a server error at /<index>/… shows in the grid.
export function rowDays(rows: unknown, index: number): Day[] {
  const row = Array.isArray(rows) ? (rows[index] as Partial<Row> | undefined) : undefined;
  return Array.isArray(row?.days) ? row.days.filter(isDay) : [];
}

const DAY = 24 * 60;
const minutes = (t: string) => Number(t.slice(0, 2)) * 60 + Number(t.slice(3, 5));
const clock = (m: number) => `${String(Math.floor(m / 60) % 24).padStart(2, "0")}:${String(m % 60).padStart(2, "0")}`;

// The two ranges a break makes of a day's range: 13:00–14:00 off when the day spans it (09:00–18:00 gives 09:00–13:00
// and 14:00–18:00), else the day split in its middle, so both stay inside its own hours (past midnight too). A range
// whose times are not HH:mm yet keeps them and gets an empty second range.
export function splitForBreak(r: Range): [Range, Range] {
  if (!TIME.test(r.opens) || !TIME.test(r.closes)) return [{ ...r }, { opens: "", closes: "" }];
  const o = minutes(r.opens);
  let c = minutes(r.closes);
  if (c <= o) c += DAY; // past midnight
  if (o < 13 * 60 && 14 * 60 < c && c <= DAY) {
    return [
      { opens: r.opens, closes: "13:00" },
      { opens: "14:00", closes: r.closes },
    ];
  }
  const mid = clock(o + Math.floor((c - o) / 2));
  return [
    { opens: r.opens, closes: mid },
    { opens: mid, closes: r.closes },
  ];
}
