import { useEffect, useState } from "react";
import { ApiError, getRuntimeLogs, type RuntimeLogEntry } from "../api/client";

export function RuntimeLogs({ token, onSessionExpired }: { token: string; onSessionExpired: () => void }) {
  const [open, setOpen] = useState(false);
  const [rows, setRows] = useState<RuntimeLogEntry[]>();
  const [source, setSource] = useState("");
  const [error, setError] = useState(false);

  useEffect(() => {
    if (!open) return;
    setRows(undefined);
    setError(false);
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout>;
    async function refresh() {
      try {
        const entries = await getRuntimeLogs(token, controller.signal);
        if (controller.signal.aborted) return;
        setRows(entries);
        setError(false);
      } catch (err) {
        if (controller.signal.aborted) return;
        if (err instanceof ApiError && err.code === 401) {
          onSessionExpired();
          return;
        }
        setError(true);
      }
      timer = setTimeout(refresh, 2000);
    }
    void refresh();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [open, token, onSessionExpired]);

  const sources = new Set(rows?.map(row => row.source));
  if (source) sources.add(source);
  const filtered = rows?.filter(row => !source || row.source === source).reverse();
  return <details onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>实时运行日志</summary>
    {open && <>
      <label>日志来源 <select value={source} onChange={event => setSource(event.target.value)}>
        <option value="">全部来源</option>
        {Array.from(sources).sort().map(name => <option key={name}>{name}</option>)}
      </select></label>
      {error && <p role="alert">运行日志暂时不可用，正在重试。</p>}
      {!rows && !error && <p>正在读取日志…</p>}
      {filtered?.length === 0 && <p>暂无匹配日志</p>}
      {!!filtered?.length && <table>
        <caption>最近的运行日志（最新在前）</caption>
        <thead><tr><th>时间</th><th>级别</th><th>来源</th><th>内容</th></tr></thead>
        <tbody>{filtered.map((row, index) => <tr key={index}>
          <td><time>{row.time}</time></td><td>{row.level}</td><td>{row.source}</td>
          <td style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{row.text}</td>
        </tr>)}</tbody>
      </table>}
    </>}
  </details>;
}
