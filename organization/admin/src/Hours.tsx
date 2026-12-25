import type { WidgetProps } from "@openholm/admin-sdk";
import { Button, Checkbox, control, IconButton, InlineAlert, t } from "@openholm/admin-sdk";
import { Copy, Plus, X } from "lucide-react";
import { useRef, useState } from "react";
import styles from "./hours.module.css";
import type { Day, Range, Row, Week } from "./week";
import { DAYS, rowDays, toRows, toWeek } from "./week";

// The hours a day gets when it opens, and the two ranges a break splits them into: the schema's defaults.
const USUAL: Range = { opens: "09:00", closes: "18:00" };
const BEFORE_BREAK = "13:00";
const AFTER_BREAK = "14:00";
const WEEKDAYS: Day[] = ["tu", "we", "th", "fr"];

// "x-openholm-widget": "organization.hours": a location's opening hours as a week, one row per day, with an optional
// break. It writes the stored rows ({days, opens, closes}), grouping days with equal hours; hours the grid cannot show
// stay with the core's rows editor, untouched.
export function Hours({ value, onChange, errors, id, label, readOnly, generic }: WidgetProps<Row[]>) {
  // The rows this widget wrote last: while the form hands them back, the grid keeps its own state (a half-typed time
  // is not a valid row, yet stays where it was typed).
  const written = useRef<Row[] | undefined>(undefined);
  const [state, setState] = useState(() => ({ source: value, week: toWeek(value) }));
  let week = state.week;
  if (value !== state.source && value !== written.current) {
    // A value from elsewhere (discard, undo, a reload): read it afresh.
    week = toWeek(value);
    setState({ source: value, week });
  }

  if (!week) {
    return (
      <div className={styles.fallback}>
        <InlineAlert tone="info">{t("organization.hours.cannotShow")}</InlineAlert>
        {generic()}
      </div>
    );
  }

  const change = (next: Week) => {
    const rows = toRows(next);
    written.current = rows;
    setState({ source: rows, week: next });
    onChange(rows);
  };
  const setDay = (d: Day, ranges: Range[]) => change({ ...week, [d]: ranges });

  // Server errors arrive at the stored rows ("/1/closes", "/1"): each shows on the days of its row.
  const messages: Partial<Record<Day, string[]>> = {};
  for (const [at, msg] of Object.entries(errors)) {
    const m = /^\/(\d+)(\/|$)/.exec(at);
    if (!m) continue;
    for (const d of rowDays(value, Number(m[1]))) {
      const list = (messages[d] ??= []);
      if (!list.includes(msg)) list.push(msg);
    }
  }

  return (
    <div className={styles.week} role="group" aria-labelledby={id}>
      <span id={id} hidden>
        {label}
      </span>
      {DAYS.map((d) => {
        const name = t(`organization.hours.dayName.${d}`);
        const ranges = week[d];
        const time = (i: number, field: keyof Range, aria: string) => (
          <input
            type="text"
            inputMode="numeric"
            className={`${control.control} ${styles.time}`}
            aria-label={t(aria, { day: name })}
            aria-invalid={messages[d] ? true : undefined}
            placeholder={field === "opens" ? USUAL.opens : USUAL.closes}
            maxLength={5}
            spellCheck={false}
            disabled={readOnly}
            value={ranges[i]?.[field] ?? ""}
            onChange={(e) => setDay(d, ranges.map((r, n) => (n === i ? { ...r, [field]: e.target.value } : r)))}
          />
        );
        return (
          <div key={d} className={styles.day} role="group" aria-label={name}>
            <Checkbox
              label={t(`organization.hours.day.${d}`)}
              checked={ranges.length > 0}
              disabled={readOnly}
              onChange={(open) => setDay(d, open ? [{ ...USUAL }] : [])}
            />
            <div className={styles.ranges}>
              {ranges.length === 0 ? (
                <span className={styles.closed}>{t("organization.hours.closed")}</span>
              ) : (
                <>
                  <span className={styles.range}>
                    {time(0, "opens", "organization.hours.opens")}
                    <span className={styles.dash} aria-hidden="true">
                      –
                    </span>
                    {time(0, "closes", "organization.hours.closes")}
                  </span>
                  {ranges.length > 1 ? (
                    <span className={styles.range}>
                      {time(1, "opens", "organization.hours.opensAfter")}
                      <span className={styles.dash} aria-hidden="true">
                        –
                      </span>
                      {time(1, "closes", "organization.hours.closesAfter")}
                      {!readOnly && (
                        <IconButton
                          label={t("organization.hours.removeBreak", { day: name })}
                          icon={<X size={14} />}
                          // The break goes: the day runs from the first opening to the last closing.
                          onClick={() => setDay(d, [{ opens: ranges[0]!.opens, closes: ranges[1]!.closes }])}
                        />
                      )}
                    </span>
                  ) : (
                    !readOnly && (
                      <Button
                        size="sm"
                        variant="ghost"
                        icon={<Plus size={14} />}
                        aria-label={t("organization.hours.addBreakFor", { day: name })}
                        onClick={() =>
                          setDay(d, [
                            { opens: ranges[0]!.opens, closes: BEFORE_BREAK },
                            { opens: AFTER_BREAK, closes: ranges[0]!.closes },
                          ])
                        }
                      >
                        {t("organization.hours.addBreak")}
                      </Button>
                    )
                  )}
                </>
              )}
            </div>
            {messages[d]?.map((msg) => (
              <p key={msg} className={styles.error}>
                {msg}
              </p>
            ))}
          </div>
        );
      })}
      {!readOnly && (
        <div className={styles.actions}>
          <Button
            size="sm"
            icon={<Copy size={14} />}
            onClick={() => change({ ...week, ...Object.fromEntries(WEEKDAYS.map((d) => [d, week.mo.map((r) => ({ ...r }))])) })}
          >
            {t("organization.hours.copyMonday")}
          </Button>
        </div>
      )}
    </div>
  );
}
