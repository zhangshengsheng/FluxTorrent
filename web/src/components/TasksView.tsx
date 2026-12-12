import { useCallback, useEffect, useState } from "react";
import { CheckCircle2, Ban, Copy, Loader2, Play, RefreshCw, RotateCcw, Trash2, XCircle } from "lucide-react";
import { toast } from "sonner";
import { api, type TaskRecord } from "@/api";
import { useI18n } from "@/i18n";
import { useConfirm } from "@/components/ConfirmDialog";
import { Button } from "@/components/ui/button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { copyText, fmtSize, shortName } from "@/util";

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

  const play = (task: TaskRecord) => {
    // Any non-archive file is playable now, so prefer the largest one instead of
    // the first entry (which can be a .nfo or .srt).
    const file = [...(task.files ?? [])]
      .filter((f) => f.playable)
      .sort((a, b) => b.sizeBytes - a.sizeBytes)[0] ?? task.files?.[0];
    if (file) window.open(api.streamUrl(task.hash, file.index), "_blank");
  };

  // Copy whatever the task was submitted with. copyText falls back to the legacy
  // textarea path, because navigator.clipboard does not exist on plain-HTTP LAN
  // deployments — the reason "copy" used to fail there.
  const copyLink = async (task: TaskRecord) => {
    const value = task.link || task.hash;
    if (await copyText(value)) toast.success(t("tasks.copied"));
    else toast.error(t("tasks.copyFailed"));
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
          <Button variant="outline" size="sm" onClick={load}>
            <RefreshCw data-icon="inline-start" />
            <span className="hidden sm:inline">{t("tasks.refresh")}</span>
          </Button>
        </div>
      </div>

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
                          {(task.state === "completed" || task.state === "running") &&
                          (task.files?.length ?? 0) > 0 ? (
                            <Button variant="ghost" size="icon" className="size-7" title={t("tasks.play")} onClick={() => play(task)}>
                              <Play className="size-3.5" />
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
