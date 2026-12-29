import type { MenuItem, TableColumn } from "@openholm/admin-sdk";
import {
  ApiError,
  Button,
  EmptyState,
  formatDateTime,
  frame,
  InlineAlert,
  Modal,
  PageHead,
  t,
  Table,
  TextField,
  useAdmin,
  useApi,
  useConfirm,
  useToast,
} from "@openholm/admin-sdk";
import { useQueryClient } from "@tanstack/react-query";
import { ArrowRight, Plus, Shuffle } from "lucide-react";
import { useId, useState } from "react";
import type { Redirect, RedirectBody } from "./api";
import { redirectCalls, redirectsKey, useRedirects } from "./api";

// /x/seo/redirects: the site's manual redirects. Automatic ones (a changed page address) live in the page's slug
// history and are not listed.
export function Redirects() {
  const { site } = useAdmin();
  const api = useApi();
  const client = useQueryClient();
  const toast = useToast();
  const { confirm, dialog } = useConfirm();
  const list = useRedirects(site.id);
  const [query, setQuery] = useState("");
  // null: closed; a redirect: editing it; "new": adding one.
  const [editing, setEditing] = useState<Redirect | "new" | null>(null);
  const calls = redirectCalls(api, site.id);

  const q = query.trim().toLowerCase();
  const rows = (list.data ?? []).filter((r) => q === "" || r.from.toLowerCase().includes(q) || r.to.toLowerCase().includes(q));

  async function remove(r: Redirect) {
    const ok = await confirm({
      title: t("seo.redirects.deleteTitle", { from: r.from }),
      message: <p className={frame.dialogText}>{t("seo.redirects.deleteBody", { from: r.from })}</p>,
      confirmLabel: t("seo.redirects.deleteButton"),
      destructive: true,
    });
    if (!ok) return;
    try {
      await calls.remove(r.id);
      toast.push({ message: t("seo.redirects.deleted"), tone: "success" });
    } catch (err) {
      if (!(err instanceof ApiError && err.status === 404)) toast.push({ message: t("list.failed"), tone: "error" });
    }
    void client.invalidateQueries({ queryKey: redirectsKey(site.id) });
  }

  const added = (r: Redirect) =>
    r.createdByName
      ? t("seo.redirects.added", { date: formatDateTime(r.createdAt), name: r.createdByName })
      : t("seo.redirects.addedAnon", { date: formatDateTime(r.createdAt) });
  const columns: TableColumn<Redirect>[] = [
    { key: "from", header: t("seo.redirects.from"), render: (r) => <span className={frame.mono}>{r.from}</span> },
    { key: "arrow", header: "", width: "24px", render: () => <ArrowRight size={14} className={frame.muted} aria-hidden="true" /> },
    { key: "to", header: t("seo.redirects.to"), render: (r) => <span className={frame.mono}>{r.to}</span> },
    {
      key: "added",
      header: "",
      width: "280px",
      render: (r) => <span className={`${frame.muted} ${frame.nowrap}`}>{added(r)}</span>,
    },
  ];
  const actions = (r: Redirect): MenuItem[] => [
    { id: "edit", label: t("seo.redirects.edit"), onSelect: () => setEditing(r) },
    { id: "delete", label: t("seo.redirects.delete"), danger: true, onSelect: () => void remove(r) },
  ];
  const isEmpty = list.data?.length === 0;
  const add = (
    <Button variant="primary" icon={<Plus size={16} />} onClick={() => setEditing("new")}>
      {t("seo.redirects.new")}
    </Button>
  );

  return (
    <div className={frame.page}>
      <PageHead crumb={t("area.crumb", { site: site.name })} title={t("seo.redirects.title")} sub={t("seo.redirects.sub")} actions={add} />
      <p className={frame.intro}>{t("seo.redirects.auto")}</p>
      {list.isError ? (
        <InlineAlert tone="error" action={<Button size="sm" onClick={() => void list.refetch()}>{t("common.retry")}</Button>}>
          {t("seo.redirects.loadFailed")}
        </InlineAlert>
      ) : (
        <>
          {!isEmpty && (
            <div className={frame.toolbar}>
              <div className={frame.search}>
                <TextField label={t("seo.redirects.search")} type="search" value={query} onChange={(e) => setQuery(e.target.value)} />
              </div>
            </div>
          )}
          <Table
            label={t("seo.redirects.title")}
            columns={columns}
            rows={rows}
            getKey={(r) => r.id}
            rowActions={actions}
            rowLabel={(r) => r.from}
            loading={list.isPending}
            phoneRow={(r) => ({
              title: <span className={frame.mono}>{r.from}</span>,
              lines: [<span className={frame.mono}>→&nbsp;{r.to}</span>, added(r)],
              onSelect: () => setEditing(r),
            })}
            empty={
              isEmpty ? (
                <EmptyState icon={<Shuffle size={24} />} title={t("seo.redirects.empty.title")} description={t("seo.redirects.empty.body")} />
              ) : (
                <p className={frame.muted}>{t("seo.redirects.noMatch", { query })}</p>
              )
            }
          />
        </>
      )}
      {editing && (
        <RedirectDialog
          redirect={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            toast.push({ message: t("seo.redirects.saved"), tone: "success" });
            void client.invalidateQueries({ queryKey: redirectsKey(site.id) });
          }}
        />
      )}
      {dialog}
    </div>
  );
}

function RedirectDialog({ redirect, onClose, onSaved }: { redirect?: Redirect; onClose: () => void; onSaved: () => void }) {
  const { site } = useAdmin();
  const api = useApi();
  const [body, setBody] = useState<RedirectBody>({ from: redirect?.from ?? "", to: redirect?.to ?? "" });
  const [errors, setErrors] = useState<Record<string, string>>({});
  // A problem that is not at a field: a refusal elsewhere in the body, or no answer.
  const [problem, setProblem] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const calls = redirectCalls(api, site.id);
  const formId = useId();

  async function save() {
    setBusy(true);
    setProblem(null);
    try {
      if (redirect) await calls.update(redirect.id, body);
      else await calls.create(body);
      onSaved();
    } catch (err) {
      // Refusals (a loop, a chain, a live page at the old address, an unreachable one) are said at their field.
      const found: Record<string, string> = {};
      const other: string[] = [];
      if (err instanceof ApiError && err.status === 422) {
        for (const e of err.problem?.errors ?? []) {
          if (e.location === "/from" || e.location === "/to") found[e.location] ??= e.message ?? "";
          else if (e.message) other.push(e.message);
        }
      }
      setErrors(found);
      setProblem(other.length > 0 ? other.join(" ") : Object.keys(found).length === 0 ? t("list.failed") : null);
    } finally {
      setBusy(false);
    }
  }

  const set = (field: keyof RedirectBody, value: string) => {
    setBody((b) => ({ ...b, [field]: value }));
    setErrors((e) => {
      const { [`/${field}`]: _gone, ...rest } = e;
      return rest;
    });
  };
  return (
    <Modal
      open
      title={redirect ? t("seo.redirects.editTitle") : t("seo.redirects.new")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("ui.cancel")}</Button>
          <Button type="submit" form={formId} variant="primary" loading={busy} disabled={body.from.trim() === "" || body.to.trim() === ""}>
            {redirect ? t("seo.redirects.save") : t("seo.redirects.add")}
          </Button>
        </>
      }
    >
      {/* The footer's button submits it, so Enter in either field saves. */}
      <form
        id={formId}
        className={frame.dialogBody}
        onSubmit={(e) => {
          e.preventDefault();
          if (body.from.trim() !== "" && body.to.trim() !== "") void save();
        }}
      >
        {problem && <InlineAlert tone="error">{problem}</InlineAlert>}
        <TextField
          label={t("seo.redirects.from")}
          hint={t("seo.redirects.fromHint")}
          error={errors["/from"]}
          value={body.from}
          spellCheck={false}
          onChange={(e) => set("from", e.target.value)}
        />
        <TextField
          label={t("seo.redirects.to")}
          hint={t("seo.redirects.toHint")}
          error={errors["/to"]}
          value={body.to}
          spellCheck={false}
          onChange={(e) => set("to", e.target.value)}
        />
      </form>
    </Modal>
  );
}
