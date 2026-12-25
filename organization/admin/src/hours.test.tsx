import type { WidgetProps } from "@openholm/admin-sdk";
import { act, fireEvent, renderExtension, screen, within } from "@openholm/admin-sdk/test";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import strings from "../../strings/en.json";
import { Hours } from "./Hours";
import type { Row } from "./week";

const weekdays: Row = { days: ["mo", "tu", "we", "th", "fr"], opens: "09:00", closes: "18:00" };

// The widget inside a stand-in for the form: it owns the value, as the admin's form does.
function render(initial: unknown, more: Partial<WidgetProps<Row[]>> = {}) {
  const changes = vi.fn();
  function Form() {
    const [value, setValue] = useState(initial as Row[] | undefined);
    return (
      <Hours
        value={value}
        onChange={(next) => {
          setValue(next);
          changes(next);
        }}
        schema={{ type: "array" }}
        id="hours"
        label="Opening hours"
        readOnly={false}
        errors={{}}
        lang="en"
        generic={() => <p>the rows editor</p>}
        {...more}
      />
    );
  }
  renderExtension(<Form />, { manifest: { strings } });
  return changes;
}

const day = (name: string) => screen.getByRole("group", { name });

describe("hours widget", () => {
  it("shows the week: open days with their hours, the others closed", () => {
    render([weekdays]);
    expect((within(day("Monday")).getByLabelText("Monday opens") as HTMLInputElement).value).toBe("09:00");
    expect((within(day("Friday")).getByLabelText("Friday closes") as HTMLInputElement).value).toBe("18:00");
    expect(within(day("Saturday")).getByText("Closed")).toBeTruthy();
    expect((within(day("Sunday")).getByRole("checkbox") as HTMLInputElement).checked).toBe(false);
  });

  it("closes a day: its hours leave the rows", () => {
    const changes = render([weekdays]);
    fireEvent.click(within(day("Wednesday")).getByRole("checkbox"));
    expect(changes).toHaveBeenLastCalledWith([{ days: ["mo", "tu", "th", "fr"], opens: "09:00", closes: "18:00" }]);
    expect(within(day("Wednesday")).getByText("Closed")).toBeTruthy();
  });

  it("opens a closed day with the usual hours", () => {
    const changes = render([weekdays]);
    fireEvent.click(within(day("Saturday")).getByRole("checkbox"));
    expect(changes).toHaveBeenLastCalledWith([{ days: ["mo", "tu", "we", "th", "fr", "sa"], opens: "09:00", closes: "18:00" }]);
  });

  it("adds a break as a second range, and removes it", () => {
    const changes = render([weekdays]);
    fireEvent.click(screen.getByRole("button", { name: "Add a break on Tuesday" }));
    expect(changes).toHaveBeenLastCalledWith([
      { days: ["mo", "we", "th", "fr"], opens: "09:00", closes: "18:00" },
      { days: ["tu"], opens: "09:00", closes: "13:00" },
      { days: ["tu"], opens: "14:00", closes: "18:00" },
    ]);
    expect((screen.getByLabelText("Tuesday opens after the break") as HTMLInputElement).value).toBe("14:00");
    fireEvent.click(screen.getByRole("button", { name: "Remove the break on Tuesday" }));
    expect(changes).toHaveBeenLastCalledWith([{ days: ["mo", "tu", "we", "th", "fr"], opens: "09:00", closes: "18:00" }]);
  });

  it("puts a break inside a short day's own hours", () => {
    const changes = render([{ days: ["sa"], opens: "09:00", closes: "12:00" }]);
    fireEvent.click(screen.getByRole("button", { name: "Add a break on Saturday" }));
    expect(changes).toHaveBeenLastCalledWith([
      { days: ["sa"], opens: "09:00", closes: "10:30" },
      { days: ["sa"], opens: "10:30", closes: "12:00" },
    ]);
  });

  it("edits a time and keeps the grid while a time is half typed", () => {
    const changes = render([weekdays]);
    fireEvent.change(screen.getByLabelText("Friday closes"), { target: { value: "1" } });
    expect(screen.queryByText("the rows editor")).toBeNull();
    fireEvent.change(screen.getByLabelText("Friday closes"), { target: { value: "16:00" } });
    expect(changes).toHaveBeenLastCalledWith([
      { days: ["mo", "tu", "we", "th"], opens: "09:00", closes: "18:00" },
      { days: ["fr"], opens: "09:00", closes: "16:00" },
    ]);
  });

  it("follows the form through undo and redo", () => {
    let set: (v: Row[]) => void = () => {};
    let last: Row[] = [weekdays];
    function Form() {
      const [value, setValue] = useState<Row[]>([weekdays]);
      set = setValue;
      last = value;
      return (
        <Hours value={value} onChange={setValue} schema={{ type: "array" }} id="hours" label="Opening hours" readOnly={false} errors={{}} lang="en" generic={() => null} />
      );
    }
    renderExtension(<Form />, { manifest: { strings } });
    const before = last;
    const friday = () => (screen.getByLabelText("Friday closes") as HTMLInputElement).value;
    fireEvent.change(screen.getByLabelText("Friday closes"), { target: { value: "16:00" } });
    const after = last;
    act(() => set(before));
    expect(friday()).toBe("18:00");
    act(() => set(after));
    expect(friday()).toBe("16:00");
  });

  it("copies Monday to the weekdays", () => {
    const changes = render([
      { days: ["mo"], opens: "08:00", closes: "17:00" },
      { days: ["tu", "we"], opens: "10:00", closes: "19:00" },
      { days: ["sa"], opens: "10:00", closes: "14:00" },
    ]);
    fireEvent.click(screen.getByRole("button", { name: "Copy Monday to weekdays" }));
    expect(changes).toHaveBeenLastCalledWith([
      { days: ["mo", "tu", "we", "th", "fr"], opens: "08:00", closes: "17:00" },
      { days: ["sa"], opens: "10:00", closes: "14:00" },
    ]);
  });

  it("shows a server error on the days of its row", () => {
    const rows: Row[] = [weekdays, { days: ["sa", "su"], opens: "10:00", closes: "10:00" }];
    render(rows, { errors: { "/1/closes": "the same as the opening time; open all day: 00:00 to 23:59" } });
    expect(within(day("Saturday")).getByText("the same as the opening time; open all day: 00:00 to 23:59")).toBeTruthy();
    expect(within(day("Sunday")).getByText("the same as the opening time; open all day: 00:00 to 23:59")).toBeTruthy();
    expect(within(day("Monday")).queryByText(/opening time/)).toBeNull();
  });

  it("leaves hours it cannot show to the rows editor, untouched", () => {
    const three: Row[] = [
      { days: ["mo"], opens: "08:00", closes: "10:00" },
      { days: ["mo"], opens: "11:00", closes: "13:00" },
      { days: ["mo"], opens: "14:00", closes: "18:00" },
    ];
    const changes = render(three);
    expect(screen.getByText(/These hours do not fit the week grid/)).toBeTruthy();
    expect(screen.getByText("the rows editor")).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Monday" })).toBeNull();
    expect(changes).not.toHaveBeenCalled();
  });

  it("is read only when the field is", () => {
    render([weekdays], { readOnly: true });
    expect((screen.getByLabelText("Monday opens") as HTMLInputElement).disabled).toBe(true);
    expect((within(day("Monday")).getByRole("checkbox") as HTMLInputElement).disabled).toBe(true);
    expect(screen.queryByRole("button", { name: "Copy Monday to weekdays" })).toBeNull();
  });
});
