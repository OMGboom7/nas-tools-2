import { useEffect, useState } from "react";
import { ApiError } from "../api/client";

type ProcessRow = { id: number; name: string; time: string; memory: number };
type NetworkResult = { res: boolean; time: string };
type Release = { version: string; url: string };
type Props = { token: string; onSessionExpired: () => void };

async function read<T>(path: string, token: string, signal: AbortSignal, body?: object): Promise<T> {
  const response = await fetch(path, {
    method: body ? "POST" : "GET",
    headers: { Authorization: token, ...(body && { "Content-Type": "application/json" }) },
    signal,
    body: body ? JSON.stringify(body) : undefined,
  });
  const result = await response.json();
  if (!response.ok || (result.code !== undefined && result.code !== 0)) {
    throw new ApiError(result.message || "诊断服务暂不可用", response.status);
  }
  return result;
}

function ProcessList({ token, onSessionExpired }: Props) {
  const [rows, setRows] = useState<ProcessRow[]>();
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    let timer: number | undefined;
    async function refresh() {
      try {
        const result = await read<{data: ProcessRow[]}>("/do", token, controller.signal, { cmd: "get_system_processes" });
        if (controller.signal.aborted) return;
        setRows(result.data); setError("");
        timer = window.setTimeout(refresh, 2000);
      } catch (e) {
        if (controller.signal.aborted) return;
        if (e instanceof ApiError && e.code === 401) onSessionExpired();
        else setError("无法刷新系统进程");
      }
    }
    void refresh();
    return () => { controller.abort(); window.clearTimeout(timer); };
  }, [token, onSessionExpired, retry]);
  return <div>{error && <p role="alert">{error} <button onClick={() => setRetry(n => n + 1)}>重试</button></p>}
    {rows?.length ? <div className="diagnostic-process-table"><table><thead>
      <tr><th>进程号</th><th>名称</th><th>运行时间</th><th>内存（MiB）</th></tr>
    </thead><tbody>{rows.map(row => <tr key={row.id}><td>{row.id}</td><td>{row.name}</td><td>{row.time}</td><td>{row.memory}</td></tr>)}</tbody></table></div>
      : !error && <p role="status">{rows ? "当前没有可读取的进程。" : "正在读取进程…"}</p>}</div>;
}

export function SystemDiagnostics({ token, onSessionExpired }: Props) {
  const [processes, setProcesses] = useState(false);
  const [release, setRelease] = useState<Release>();
  const [targets, setTargets] = useState<string[]>([]);
  const [results, setResults] = useState<Record<string, NetworkResult>>({});
  const [work, setWork] = useState<"version" | "network">();
  const [error, setError] = useState("");
  useEffect(() => {
    if (!work) return;
    const controller = new AbortController();
    const signal = controller.signal;
    async function run() {
      try {
        if (work === "version") {
          const result = await read<Release>("/do", token, signal, { cmd: "version" });
          if (!signal.aborted) setRelease(result);
        } else {
          const { targets } = await read<{targets: string[]}>("/api/v1/service/network/targets", token, signal);
          if (signal.aborted) return;
          setTargets(targets);
          for (const target of targets) {
            const result = await read<NetworkResult>("/do", token, signal, { cmd: "net_test", data: target });
            if (signal.aborted) return;
            setResults(previous => ({ ...previous, [target]: result }));
          }
        }
      } catch (e) {
        if (signal.aborted) return;
        if (e instanceof ApiError && e.code === 401) onSessionExpired();
        else setError(work === "version" ? "无法取得最新版本" : "网络测试未完成");
      } finally {
        if (!signal.aborted) setWork(undefined);
      }
    }
    void run();
    return () => controller.abort();
  }, [work, token, onSessionExpired]);

  return <section className="service-card service-diagnostics" aria-label="系统诊断"><h2>系统诊断</h2>
    <div className="services-heading__actions">
      <button className="secondary-button" disabled={!!work} onClick={() => { setRelease(undefined); setError(""); setWork("version"); }}>检查新版本</button>
      <button className="secondary-button" disabled={!!work} onClick={() => { setResults({}); setError(""); setWork("network"); }}>测试网络连通性</button>
      <button className="secondary-button" aria-expanded={processes} onClick={() => setProcesses(open => !open)}>{processes ? "收起进程列表" : "查看系统进程"}</button>
    </div>
    {work && <p role="status">{work === "version" ? "正在检查版本…" : "正在测试网络…"}</p>}
    {error && <p role="alert">{error}</p>}
    {release && <p>最新版本 <a href={release.url} target="_blank" rel="noreferrer">{release.version}</a></p>}
    {targets.length > 0 && <table aria-label="网络连通性"><thead><tr><th>测试地址</th><th>连通性</th><th>耗时</th></tr></thead>
      <tbody>{targets.map(target => <tr key={target}><td>{target}</td><td>{results[target] ? results[target].res ? "可连接" : "未连接" : "待测试"}</td>
        <td>{results[target]?.time || "—"}</td></tr>)}</tbody></table>}
    {processes && <ProcessList token={token} onSessionExpired={onSessionExpired} />}
  </section>;
}
