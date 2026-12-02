import { useEffect, useState } from "react";
import { ApiError, getBrushSchedules, saveBrushSchedule, type BrushSchedule } from "../api/client";

type Props = { token: string; onSessionExpired: () => void };

export function BrushSchedules({ token, onSessionExpired }: Props) {
  const [tasks, setTasks] = useState<BrushSchedule[]>();
  const [revision, setRevision] = useState(0);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");

  useEffect(() => {
    let current = true;
    setTasks(undefined);
    setError("");
    getBrushSchedules(token).then((rows) => {
      if (current) setTasks(rows);
    }).catch((reason: unknown) => {
      if (!current) return;
      if (reason instanceof ApiError && reason.code === 401) onSessionExpired();
      else setError(reason instanceof Error ? reason.message : "无法读取刷流任务");
    });
    return () => { current = false; };
  }, [token, revision, onSessionExpired]);

  async function save(task: BrushSchedule, interval: string, state: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await saveBrushSchedule(token, task, interval, state);
      setTasks((rows) => rows?.map((row) => row.id === task.id ? { ...row, interval: interval.trim(), state } : row));
      setNotice(`已保存“${task.name}”`);
    } catch (reason) {
      if (reason instanceof ApiError && reason.code === 401) onSessionExpired();
      else setError(reason instanceof Error ? reason.message : "无法保存刷流任务");
    } finally {
      setBusy(false);
    }
  }

  return <section className="brush-schedules" aria-label="刷流任务">
    <header><h2>刷流任务</h2><button type="button" className="secondary-button" disabled={busy} onClick={() => { setNotice(""); setRevision((n) => n + 1); }}>刷新任务</button></header>
    {error && <p role="alert">{error}</p>}
    {notice && <p role="status">{notice}</p>}
    {!tasks && !error && <p>正在读取刷流任务…</p>}
    {tasks?.length === 0 && <p>尚无刷流任务。</p>}
    {tasks?.map((task) => <ScheduleRow key={JSON.stringify([task.id, task.interval, task.state])}
      task={task} busy={busy} onSave={save} />)}
  </section>;
}

function ScheduleRow({ task, busy, onSave }: {
  task: BrushSchedule; busy: boolean; onSave: (task: BrushSchedule, interval: string, state: string) => Promise<void>;
}) {
  const [interval, setIntervalValue] = useState(task.interval);
  const [state, setState] = useState(task.state);
  return <form className="brush-schedules__row" onSubmit={(event) => { event.preventDefault(); void onSave(task, interval, state); }}>
    <div><h3>{task.name}</h3><p>{[task.site, task.downloader].filter(Boolean).join(" · ")}</p></div>
    <label>扫描周期<input aria-label={`${task.name}扫描周期`} value={interval} onChange={(e) => setIntervalValue(e.target.value)} placeholder="分钟数或五字段 Cron，留空仅手动运行" /></label>
    <label>运行状态<select value={state} onChange={(e) => setState(e.target.value)}>
      <option value="Y">正常运行</option><option value="S">停止新增，继续维护</option><option value="N">完全停止</option>
    </select></label>
    <button type="submit" className="secondary-button" disabled={busy || (interval === task.interval && state === task.state)}>保存</button>
  </form>;
}
