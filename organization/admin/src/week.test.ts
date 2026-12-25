import { describe, expect, it } from "vitest";
import type { Row } from "./week";
import { emptyWeek, rowDays, splitForBreak, toRows, toWeek } from "./week";

const weekdays = ["mo", "tu", "we", "th", "fr"] as const;

// Rows the grid writes: one per range of each group of days with equal hours, days Monday first.
const canonical: [string, Row[]][] = [
  ["weekdays and Saturday", [
    { days: [...weekdays], opens: "09:00", closes: "18:00" },
    { days: ["sa"], opens: "10:00", closes: "14:00" },
  ]],
  ["a break on Wednesday only", [
    { days: ["mo", "tu", "th", "fr"], opens: "09:00", closes: "18:00" },
    { days: ["we"], opens: "09:00", closes: "13:00" },
    { days: ["we"], opens: "14:00", closes: "18:00" },
  ]],
  ["days apart with the same hours", [{ days: ["mo", "we", "fr"], opens: "10:00", closes: "16:00" }]],
  ["past midnight", [{ days: ["fr", "sa"], opens: "22:00", closes: "02:00" }]],
  ["closed all week", []],
  ["every day with a break", [
    { days: ["mo", "tu", "we", "th", "fr", "sa", "su"], opens: "08:00", closes: "12:00" },
    { days: ["mo", "tu", "we", "th", "fr", "sa", "su"], opens: "13:00", closes: "20:00" },
  ]],
];

const sorted = (rows: Row[]) => [...rows].map((r) => JSON.stringify(r)).sort();

describe("week", () => {
  it("groups days with equal hours into one row per range", () => {
    const week = toWeek(canonical[0]![1])!;
    expect(week.mo).toEqual([{ opens: "09:00", closes: "18:00" }]);
    expect(week.sa).toEqual([{ opens: "10:00", closes: "14:00" }]);
    expect(week.su).toEqual([]);
    expect(toRows(week)).toHaveLength(2);
  });

  it("gives a day with a break two rows of its own", () => {
    const week = toWeek(canonical[1]![1])!;
    expect(week.we).toEqual([{ opens: "09:00", closes: "13:00" }, { opens: "14:00", closes: "18:00" }]);
    expect(toRows(week)).toEqual(canonical[1]![1]);
  });

  for (const [name, rows] of canonical) {
    it(`round-trips: ${name}`, () => {
      const week = toWeek(rows);
      expect(week).not.toBeNull();
      expect(sorted(toRows(week!))).toEqual(sorted(rows));
    });
  }

  it("sorts a day's ranges by their opening time", () => {
    const week = toWeek([
      { days: ["mo"], opens: "14:00", closes: "18:00" },
      { days: ["mo"], opens: "09:00", closes: "13:00" },
    ])!;
    expect(week.mo.map((r) => r.opens)).toEqual(["09:00", "14:00"]);
  });

  it("cannot show more than two ranges a day, a row without days or a time not HH:mm", () => {
    expect(
      toWeek([
        { days: ["mo"], opens: "08:00", closes: "10:00" },
        { days: ["mo"], opens: "11:00", closes: "13:00" },
        { days: ["mo"], opens: "14:00", closes: "18:00" },
      ]),
    ).toBeNull();
    expect(toWeek([{ days: [], opens: "09:00", closes: "18:00" }])).toBeNull();
    expect(toWeek([{ days: ["mo"], opens: "9:00", closes: "18:00" }])).toBeNull();
    expect(toWeek([{ days: ["mo"], opens: "09:00", closes: "24:00" }])).toBeNull();
    expect(toWeek([{ days: ["xx"], opens: "09:00", closes: "18:00" }] as unknown as Row[])).toBeNull();
    expect(toWeek("nope" as unknown)).toBeNull();
  });

  it("shows no value as a closed week", () => {
    expect(toWeek(undefined)).toEqual(emptyWeek());
  });

  it("keeps within the 14 rows the schema allows", () => {
    const week = emptyWeek();
    (["mo", "tu", "we", "th", "fr", "sa", "su"] as const).forEach((d, i) => {
      week[d] = [
        { opens: `0${i}:00`, closes: `0${i}:30` },
        { opens: `1${i}:00`, closes: `1${i}:30` },
      ];
    });
    expect(toRows(week)).toHaveLength(14);
  });

  it("maps a stored row to its days", () => {
    expect(rowDays(canonical[1]![1], 2)).toEqual(["we"]);
    expect(rowDays(canonical[1]![1], 0)).toEqual(["mo", "tu", "th", "fr"]);
    expect(rowDays(canonical[1]![1], 9)).toEqual([]);
  });

  it("splits a day for a break at 13:00–14:00 when the day spans it", () => {
    expect(splitForBreak({ opens: "09:00", closes: "18:00" })).toEqual([
      { opens: "09:00", closes: "13:00" },
      { opens: "14:00", closes: "18:00" },
    ]);
  });

  it("splits any other day in its middle, inside its own hours", () => {
    expect(splitForBreak({ opens: "09:00", closes: "12:00" })).toEqual([
      { opens: "09:00", closes: "10:30" },
      { opens: "10:30", closes: "12:00" },
    ]);
    expect(splitForBreak({ opens: "15:00", closes: "23:00" })).toEqual([
      { opens: "15:00", closes: "19:00" },
      { opens: "19:00", closes: "23:00" },
    ]);
    expect(splitForBreak({ opens: "13:30", closes: "14:30" })).toEqual([
      { opens: "13:30", closes: "14:00" },
      { opens: "14:00", closes: "14:30" },
    ]);
  });

  it("splits a day past midnight across midnight", () => {
    expect(splitForBreak({ opens: "22:00", closes: "02:00" })).toEqual([
      { opens: "22:00", closes: "00:00" },
      { opens: "00:00", closes: "02:00" },
    ]);
  });

  it("adds an empty second range when the day's times are not HH:mm yet", () => {
    expect(splitForBreak({ opens: "9", closes: "18:00" })).toEqual([
      { opens: "9", closes: "18:00" },
      { opens: "", closes: "" },
    ]);
  });
});
