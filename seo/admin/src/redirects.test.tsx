import type { FakeRoute } from "@openholm/admin-sdk/test";
import { FakeProblem, fireEvent, renderExtension, screen, waitFor, within } from "@openholm/admin-sdk/test";
import { afterEach, describe, expect, it, vi } from "vitest";
import strings from "../../strings/en.json";
import { Redirects } from "./Redirects";

const list = [{ id: 3, from: "/old", to: "/new", createdBy: 7, createdByName: "Alex Doe", createdAt: "2026-11-02T11:30:00Z" }];

function render(api: Record<string, FakeRoute>) {
  return renderExtension(<Redirects />, { manifest: { strings, permissions: ["seo.redirects"] }, api });
}

afterEach(() => vi.unstubAllGlobals());

describe("redirects", () => {
  it("shows each as a row on a phone, and a tap on it edits it", async () => {
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("max-width"), media: query, addEventListener: () => {}, removeEventListener: () => {} }));
    render({ "GET /sites/1/redirects": list });
    const row = (await screen.findByText("/old")).closest("li")!;
    expect(screen.queryByRole("table")).toBeNull();
    expect(within(row).getByText("→ /new")).toBeTruthy();
    expect(within(row).getByText(/^Added \d{4}-\d{2}-\d{2} \d{2}:\d{2} · Alex Doe$/)).toBeTruthy();
    fireEvent.click(within(row).getByRole("button", { name: "Actions for /old" }));
    expect((await screen.findAllByRole("menuitem")).map((i) => i.textContent)).toEqual(["Edit…", "Delete…"]);
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    fireEvent.click(screen.getByText("/old"));
    expect(await screen.findByRole("dialog", { name: "Edit redirect" })).toBeTruthy();
  });

  it("lists the redirects with who added them", async () => {
    render({ "GET /sites/1/redirects": list });
    expect(await screen.findByText("/old")).toBeTruthy();
    expect(screen.getByText("/new")).toBeTruthy();
    expect(screen.getByText(/^Added \d{4}-\d{2}-\d{2} \d{2}:\d{2} · Alex Doe$/)).toBeTruthy();
    expect(screen.getByText("A changed page address redirects automatically — those aren’t listed here.")).toBeTruthy();
  });

  it("says so when there are none", async () => {
    render({ "GET /sites/1/redirects": [] });
    expect(await screen.findByText("No redirects")).toBeTruthy();
  });

  it("creates one", async () => {
    const { api } = render({
      "GET /sites/1/redirects": list,
      "POST /sites/1/redirects": (body: unknown) => ({ ...list[0], id: 5, ...(body as object) }),
    });
    await screen.findByText("/old");
    fireEvent.click(screen.getByRole("button", { name: "New redirect" }));
    const dialog = await screen.findByRole("dialog", { name: "New redirect" });
    fireEvent.change(within(dialog).getByLabelText(/^Old address/), { target: { value: "/a" } });
    fireEvent.change(within(dialog).getByLabelText(/^New address/), { target: { value: "/b" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Add redirect" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.bodies["POST /sites/1/redirects"]).toEqual([{ from: "/a", to: "/b" }]);
    expect(await screen.findByText("Redirect saved. It works at once.")).toBeTruthy();
  });

  it("shows a redirect loop at the field", async () => {
    const { api } = render({
      "GET /sites/1/redirects": list,
      "POST /sites/1/redirects": new FakeProblem(422, "invalid_redirect", [{ location: "/to", message: "Loop: /a redirects back to /b" }]),
    });
    await screen.findByText("/old");
    fireEvent.click(screen.getByRole("button", { name: "New redirect" }));
    const dialog = await screen.findByRole("dialog", { name: "New redirect" });
    fireEvent.change(within(dialog).getByLabelText(/^Old address/), { target: { value: "/b" } });
    const to = within(dialog).getByLabelText(/^New address/);
    fireEvent.change(to, { target: { value: "/a" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Add redirect" }));
    expect(await within(dialog).findByText("Loop: /a redirects back to /b")).toBeTruthy();
    expect(to.getAttribute("aria-invalid")).toBe("true");
    expect(within(dialog).getByLabelText(/^Old address/).getAttribute("aria-invalid")).toBeNull();
    expect(api.bodies["POST /sites/1/redirects"]).toEqual([{ from: "/b", to: "/a" }]);
  });

  it("shows a refusal without a field in the dialog", async () => {
    render({
      "GET /sites/1/redirects": list,
      "POST /sites/1/redirects": new FakeProblem(422, "invalid_redirect", [{ location: "/body", message: "Something is off with this redirect" }]),
    });
    await screen.findByText("/old");
    fireEvent.click(screen.getByRole("button", { name: "New redirect" }));
    const dialog = await screen.findByRole("dialog", { name: "New redirect" });
    fireEvent.change(within(dialog).getByLabelText(/^Old address/), { target: { value: "/x" } });
    fireEvent.change(within(dialog).getByLabelText(/^New address/), { target: { value: "/y" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Add redirect" }));
    expect(await within(dialog).findByText("Something is off with this redirect")).toBeTruthy();
  });

  it("filters, edits and deletes with a confirm", async () => {
    const more = [...list, { id: 4, from: "/blog/x", to: "https://example.com/x", createdBy: null, createdByName: "", createdAt: "2026-11-03T08:00:00Z" }];
    const { api } = render({
      "GET /sites/1/redirects": more,
      "PUT /sites/1/redirects/3": (body: unknown) => ({ ...list[0], ...(body as object) }),
      "DELETE /sites/1/redirects/4": undefined,
    });
    await screen.findByText("/blog/x");
    fireEvent.change(screen.getByLabelText("Search"), { target: { value: "blog" } });
    expect(screen.queryByText("/old")).toBeNull();
    fireEvent.change(screen.getByLabelText("Search"), { target: { value: "" } });

    fireEvent.click(screen.getByRole("button", { name: "Actions for /old" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Edit…" }));
    const dialog = await screen.findByRole("dialog", { name: "Edit redirect" });
    fireEvent.change(within(dialog).getByLabelText(/^New address/), { target: { value: "/newer" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.bodies["PUT /sites/1/redirects/3"]).toEqual([{ from: "/old", to: "/newer" }]);

    fireEvent.click(screen.getByRole("button", { name: "Actions for /blog/x" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Delete…" }));
    const confirm = await screen.findByRole("dialog", { name: "Delete the redirect from /blog/x?" });
    fireEvent.click(within(confirm).getByRole("button", { name: "Delete redirect" }));
    await waitFor(() => expect(api.calls.filter((c) => c === "DELETE /sites/1/redirects/4")).toHaveLength(1));
  });

  it("offers a retry when the list does not load", async () => {
    render({ "GET /sites/1/redirects": new FakeProblem(500, "internal") });
    expect(await screen.findByText("Could not load the redirects. Check your connection and try again.", {}, { timeout: 5000 })).toBeTruthy();
  });
});
