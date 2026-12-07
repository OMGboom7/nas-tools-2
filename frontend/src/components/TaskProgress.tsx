import { useEffect, useState } from "react";
import { ApiError } from "../api/client";

type Kind = "search" | "filetransfer" | "mediasync" | "sitecookie";
type Props = { token: string; onSessionExpired: () => void };
type Detail = { code: number; text: string; value: number; enable: boolean; indeterminate?: boolean };

function ProgressReadout({ kind, token, onSessionExpired }: Props & { kind: Kind }) {
  const [detail, setDetail] = useState<Detail>();
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    let timer: number;
    async function refresh() {
      try {
        const response = await fetch("/api/v1/system/progress", {
          method: "POST", headers: { Authorization: token }, body: new URLSearchParams({ type: kind }), signal: controller.signal,
        });
        if (response.status === 401) throw new ApiError("登录已过期", 401);
        const data = await response.json();
        if (!response.ok || data.code !== 0 || typeof data.text !== "string" || typeof data.value !== "number") {
          throw new Error(data.message || "无法读取进度");
        }
        if (controller.signal.aborted) return;
        setDetail(data); setError("");
        timer = window.setTimeout(refresh, 1500);
      } catch (e) {
        if (controller.signal.aborted) return;
        if (e instanceof ApiError && e.code === 401) onSessionExpired();
        else setError(e instanceof Error ? e.message : "无法读取进度");
      }
    }
    void refresh();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [kind, token, retry, onSessionExpired]);
  if (error) return <p role="alert">{error} <button onClick={() => setRetry(n => n + 1)}>重试</button></p>;
  if (!detail) return <p role="status">正在读取进度…</p>;
  const message = kind === "sitecookie" && detail.text.startsWith("data:") ? "等待站点登录验证" : detail.text;
  return <div role="status"><p>{message}</p>
    {detail.enable && <progress aria-label="任务完成进度" max={100} value={detail.indeterminate ? undefined : detail.value} />}
  </div>;
}

export function TaskProgress({ token, onSessionExpired, admin, canSearch }: Props & { admin: boolean; canSearch: boolean }) {
  const [open, setOpen] = useState(false);
  const [kind, setKind] = useState<Kind>(canSearch ? "search" : "filetransfer");
  if (!admin && !canSearch) return null;
  return <section className="service-card"><h2>任务进度</h2>
    <button type="button" className="secondary-button" aria-expanded={open} onClick={() => setOpen(!open)}>{open ? "收起任务进度" : "查看任务进度"}</button>
    {open && <><label>任务类型<select value={kind} onChange={e => setKind(e.target.value as Kind)}>
      {canSearch && <option value="search">资源搜索</option>}
      {admin && <><option value="filetransfer">文件转移</option><option value="mediasync">媒体库同步</option><option value="sitecookie">站点登录</option></>}
    </select></label><ProgressReadout key={kind} kind={kind} token={token} onSessionExpired={onSessionExpired} /></>}
  </section>;
}
