import { useCallback, useEffect, useMemo, useState } from "react";
import {
  CheckCircle2,
  Ban,
  Copy,
  FileDown,
  ListPlus,
  Loader2,
  RefreshCw,
  RotateCcw,
  Star,
  Trash2,
  XCircle,
} from "lucide-react";
import { toast } from "sonner";
import { api, type TaskRecord } from "@/api";
import { useI18n } from "@/i18n";
import { useConfirm } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Textarea } from "@/components/ui/textarea";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { copyText, fmtSize, shortName } from "@/util";

// BATCH_MAX caps one paste: anything longer is a mistake, not a real batch.
const BATCH_MAX = 100;

// linkKind names what a task was submitted with: a magnet, a .torrent URL, a
// bare BT infohash, or something else entirely (TorrServer / API callers).
function linkKind(link: string): "magnet" | "url" | "hash" | "other" {
  if (/^magnet:/i.test(link)) return "magnet";
  if (/^https?:\/\//i.test(link)) return "url";
  if (/^[0-9a-f]{40}$/i.test(link)) return "hash";
  return link ? "other" : "hash";
}

// TasksView shows the durable network-task ledger: what was submitted, whether
// it is still running, and what already finished. The server keeps a task going
// even when its submitter disappears, so this list is the source of truth.
export function TasksView() {
  const { t } = useI18n();
  const confirm = useConfirm();
  const [tasks, setTasks] = useState<TaskRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchText, setBatchText] = useState("");
  const [batchBusy, setBatchBusy] = useState(false);

  // One link per line; blank lines and stray whitespace are dropped.
  const batchLines = useMemo(
    () => batchText.split(/\r?\n/).map((s) => s.trim()).filter(Boolean),
    [batchText]
  );

  const load = useCallback(() => {
    api
      .tasks()
      .then((list) => setTasks(list ?? []))
      .catch(() => {})
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    load();
    const id = setInterval(load, 3000);
    return () => clearInterval(id);
  }, [load]);

  const stateLabel = (s: TaskRecord["state"]) =>
    s === "completed"
      ? t("tasks.stateCompleted")
      : s === "failed"
        ? t("tasks.stateFailed")
        : s === "cancelled"
          ? t("tasks.stateCancelled")
          : t("tasks.stateRunning");

  const stateIcon = (s: TaskRecord["state"]) =>
    s === "completed" ? (
      <CheckCircle2 className="size-3.5 text-emerald-500" />
    ) : s === "failed" ? (
      <XCircle className="size-3.5 text-destructive" />
    ) : s === "cancelled" ? (
      <Ban className="size-3.5 text-muted-foreground" />
    ) : (
      <Loader2 className="size-3.5 animate-spin text-primary" />
    );

  const fmtTime = (ts?: number) =>
    ts ? new Date(ts * 1000).toLocaleString() : t("tasks.unknown");

  // relTime turns a unix timestamp into a compact "x minutes ago" label.
  const relTime = (ts?: number) => {
    if (!ts) return t("tasks.timeNever");
    const secs = Math.max(0, Math.floor(Date.now() / 1000) - ts);
    if (secs < 60) return t("tasks.timeJustNow");
    const mins = Math.floor(secs / 60);
    if (mins < 60) return t("tasks.timeMinutes", { n: mins });
    const hours = Math.floor(mins / 60);
    if (hours < 24) return t("tasks.timeHours", { n: hours });
    return t("tasks.timeDays", { n: Math.floor(hours / 24) });
  };

  // diagnostics explains a running task's state at a glance: how many peers it
  // is talking to, how many trackers it knows, and when data last arrived.
  const diagnostics = (task: TaskRecord) => {
    const parts: string[] = [];
    if (typeof task.peers === "number") parts.push(t("tasks.diagPeers", { n: task.peers }));
    if (typeof task.trackers === "number") parts.push(t("tasks.diagTrackers", { n: task.trackers }));
    parts.push(t("tasks.diagLast", { last: relTime(task.lastDataAt) }));
    return parts.join(" · ");
  };

  const remove = async (task: TaskRecord, withFiles: boolean) => {
    const ok = await confirm({
      title: t("tasks.deleteConfirm"),
      confirmLabel: t(withFiles ? "tasks.deleteFiles" : "tasks.delete"),
      destructive: true,
    });
    if (!ok) return;
    try {
      await api.deleteTask(task.hash, withFiles);
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const retry = async (task: TaskRecord) => {
    try {
      await api.retryTask(task.hash);
      toast.success(t("tasks.retried"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  // Cancelling stops the task but keeps the record: the history still shows what
  // was submitted and that it was cancelled.
  const cancel = async (task: TaskRecord) => {
    const ok = await confirm({
      title: t("tasks.cancelConfirm"),
      confirmLabel: t("tasks.cancel"),
      destructive: true,
    });
    if (!ok) return;
    try {
      await api.cancelTask(task.hash);
      toast.success(t("tasks.stateCancelled"));
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  // Pinning (priority 1) makes this running task the one that downloads; the
  // other running tasks wait. Clicking again unpins it.
  const togglePin = async (task: TaskRecord) => {
    try {
      await api.setTaskPriority(task.hash, task.priority ? 0 : 1);
      load();
    } catch (e) {
      toast.error((e as Error).message);
    }
  };

  const copyLink = async (task: TaskRecord) => {
    const value = task.link || task.hash;
    if (await copyText(value)) toast.success(t("tasks.copied"));
    else toast.error(t("tasks.copyFailed"));
  };

  // submitBatch feeds the pasted links to the ledger one at a time — a batch
  // must not flood the engine with parallel adds — and reports what happened to
  // each one: newly added, already in the ledger (idempotent reuse), or failed.
  const submitBatch = async () => {
    if (batchBusy) return;
    const lines = batchLines.slice(0, BATCH_MAX);
    if (lines.length === 0) {
      toast.error(t("tasks.batchEmpty"));
      return;
    }
    setBatchBusy(true);
    let added = 0;
    let reused = 0;
    let failed = 0;
    let firstError = "";
    for (const link of lines) {
      try {
        const res = await api.submitTask(link);
        if (res.reused) reused += 1;
        else added += 1;
      } catch (e) {
        failed += 1;
        if (!firstError) firstError = (e as Error).message;
      }
    }
    setBatchBusy(false);
    setBatchOpen(false);
    setBatchText("");
    load();
    const summary = t("tasks.batchResult", { added, reused, failed });
    if (failed > 0) toast.error(`${summary} · ${t("tasks.batchFirstError", { error: firstError })}`);
    else toast.success(summary);
  };

  return (
    <div className="flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-3 border-b bg-card/60 px-4 py-3">
        <div className="min-w-0">
          <h2 className="text-sm font-semibold">{t("tasks.title")}</h2>
          <p className="text-xs text-muted-foreground">{t("tasks.subtitle")}</p>
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-2">
          <span className="text-xs text-muted-foreground">{t("tasks.count", { n: tasks.length })}</span>
          <Button variant="outline" size="sm" onClick={() => setBatchOpen(true)}>
            <ListPlus data-icon="inline-start" />
            <span className="hidden sm:inline">{t("tasks.batchAdd")}</span>
          </Button>
          <Button variant="outline" size="sm" onClick={load}>
            <RefreshCw data-icon="inline-start" />
            <span className="hidden sm:inline">{t("tasks.refresh")}</span>
          </Button>
        </div>
      </div>

      <Dialog open={batchOpen} onOpenChange={(o) => !batchBusy && setBatchOpen(o)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("tasks.batchTitle")}</DialogTitle>
            <DialogDescription>{t("tasks.batchHint", { n: BATCH_MAX })}</DialogDescription>
          </DialogHeader>
          <div className="flex flex-col gap-1.5">
            <Textarea
              autoFocus
              rows={8}
              className="max-h-64 min-h-40 font-mono text-xs"
              aria-label={t("tasks.batchTitle")}
              placeholder={t("tasks.batchPlaceholder")}
              value={batchText}
              onChange={(e) => setBatchText(e.target.value)}
              disabled={batchBusy}
            />
            <p className="text-xs text-muted-foreground">
              {batchLines.length > BATCH_MAX
                ? t("tasks.batchTruncated", { n: BATCH_MAX, total: batchLines.length })
                : t("tasks.batchCount", { n: batchLines.length })}
            </p>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setBatchOpen(false)} disabled={batchBusy}>
              {t("confirm.cancel")}
            </Button>
            <Button onClick={submitBatch} disabled={batchBusy || batchLines.length === 0}>
              {batchBusy ? (
                <Loader2 data-icon="inline-start" className="animate-spin" />
              ) : (
                <ListPlus data-icon="inline-start" />
              )}
              {batchBusy ? t("tasks.batchSubmitting") : t("tasks.batchSubmit")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ScrollArea className="min-h-0 flex-1">
        <div className="p-4">
          {!loading && tasks.length === 0 ? (
            <div className="rounded-lg border border-dashed p-8 text-center text-sm text-muted-foreground">
              {t("tasks.empty")}
            </div>
          ) : (
            <div className="overflow-x-auto rounded-lg border">
              <table className="w-full text-sm">
                <thead className="bg-muted/40 text-xs text-muted-foreground">
                  <tr>
                    <th className="px-3 py-2 text-left font-medium">{t("tasks.name")}</th>
                    <th className="px-3 py-2 text-left font-medium">{t("tasks.state")}</th>
                    <th className="px-3 py-2 text-left font-medium">{t("tasks.progress")}</th>
                    <th className="px-3 py-2 text-right font-medium">{t("tasks.size")}</th>
                    <th className="px-3 py-2 text-left font-medium">{t("tasks.source")}</th>
                    <th className="px-3 py-2 text-left font-medium">{t("tasks.updated")}</th>
                    <th className="px-3 py-2" />
                  </tr>
                </thead>
                <tbody>
                  {tasks.map((task) => (
                    <tr key={task.hash} className="border-t align-top">
                      <td className="max-w-[28rem] px-3 py-2">
                        <div className="truncate font-medium" title={task.name || task.link}>
                          {shortName(task.name || task.link)}
                        </div>
                        <div className="flex items-center gap-1.5 truncate text-[11px] text-muted-foreground">
                          <span className="shrink-0 rounded border border-border px-1 text-[10px] leading-4">
                            {t(`tasks.link.${linkKind(task.link || task.hash)}`)}
                          </span>
                          <span className="truncate font-mono">{task.hash}</span>
                        </div>
                        {task.error ? (
                          <div className="truncate text-[11px] text-destructive">{task.error}</div>
                        ) : null}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2">
                        <span className="inline-flex items-center gap-1.5">
                          {stateIcon(task.state)}
                          {task.state === "running" && (task.files?.length ?? 0) === 0
                            ? t("tasks.waitingSources")
                            : stateLabel(task.state)}
                          {task.state === "running" && task.priority ? (
                            <span className="rounded bg-amber-500/15 px-1 text-[10px] leading-4 font-medium text-amber-600 dark:text-amber-500">
                              {t("tasks.pinned")}
                            </span>
                          ) : null}
                        </span>
                      </td>
                      <td className="w-40 px-3 py-2">
                        <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                          <div
                            className={`h-full rounded-full ${
                              task.state === "completed" ? "bg-emerald-500" : "bg-primary"
                            }`}
                            style={{ width: `${Math.round((task.progress || 0) * 100)}%` }}
                          />
                        </div>
                        <span className="text-[11px] tabular text-muted-foreground">
                          {Math.round((task.progress || 0) * 100)}%
                        </span>
                        {task.state === "running" ? (
                          <div className="text-[11px] text-muted-foreground">{diagnostics(task)}</div>
                        ) : null}
                        {task.state === "running" && (task.progress || 0) <= 0 && (task.peers ?? 0) === 0 ? (
                          <div className="text-[11px] text-amber-600 dark:text-amber-500">{t("tasks.noPeersHint")}</div>
                        ) : null}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2 text-right tabular">{fmtSize(task.sizeBytes)}</td>
                      <td className="whitespace-nowrap px-3 py-2 text-xs text-muted-foreground">{task.source || "api"}</td>
                      <td className="whitespace-nowrap px-3 py-2 text-xs text-muted-foreground">
                        {fmtTime(task.state === "completed" ? task.completedAt : task.updatedAt)}
                      </td>
                      <td className="whitespace-nowrap px-3 py-2 text-right">
                        <div className="inline-flex items-center gap-1">
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-7"
                            title={t(`tasks.copy.${linkKind(task.link || task.hash)}`)}
                            onClick={() => copyLink(task)}
                          >
                            <Copy className="size-3.5" />
                          </Button>
                          {task.state === "running" ? (
                            <Button
                              variant="ghost"
                              size="icon"
                              className={`size-7 ${task.priority ? "text-amber-500" : ""}`}
                              title={t(task.priority ? "tasks.unpin" : "tasks.pin")}
                              onClick={() => togglePin(task)}
                            >
                              <Star className={`size-3.5 ${task.priority ? "fill-current" : ""}`} />
                            </Button>
                          ) : null}
                          {task.state === "running" || task.state === "completed" ? (
                            <Button asChild variant="ghost" size="icon" className="size-7" title={t("tasks.downloadTorrent")}>
                              <a href={api.torrentFileUrl(task.hash)} download={`${task.hash}.torrent`}>
                                <FileDown className="size-3.5" />
                              </a>
                            </Button>
                          ) : null}
                          {task.state === "running" ? (
                            <Button
                              variant="ghost"
                              size="icon"
                              className="size-7 hover:text-destructive"
                              title={t("tasks.cancel")}
                              onClick={() => cancel(task)}
                            >
                              <Ban className="size-3.5" />
                            </Button>
                          ) : null}
                          {task.state === "failed" ? (
                            <Button variant="ghost" size="icon" className="size-7" title={t("tasks.retry")} onClick={() => retry(task)}>
                              <RotateCcw className="size-3.5" />
                            </Button>
                          ) : null}
                          <Button
                            variant="ghost"
                            size="icon"
                            className="size-7 hover:text-destructive"
                            title={t("tasks.delete")}
                            onClick={() => remove(task, false)}
                          >
                            <Trash2 className="size-3.5" />
                          </Button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </ScrollArea>
    </div>
  );
}
