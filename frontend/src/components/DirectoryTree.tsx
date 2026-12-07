import { useEffect, useState } from "react";
import { ApiError, browseDirectoryTree, type DirectoryTreeEntry } from "../api/client";

const groups = [
  ["*MEDIA-FOLDERS*", "媒体库目录"],
  ["*DOWNLOAD-FOLDERS*", "下载目录"],
  ["*SYNC-FOLDERS*", "同步目录"],
  ["/", "系统根目录"],
] as const;

export function DirectoryTree({ token, onExpired }: { token: string; onExpired: () => void }) {
  const [open, setOpen] = useState(false);
  const [history, setHistory] = useState<string[]>([groups[0][0]]);
  const [foldersOnly, setFoldersOnly] = useState(true);
  const [rows, setRows] = useState<DirectoryTreeEntry[]>();
  const [error, setError] = useState("");
  const path = history[history.length - 1];
  const label = groups.find(([value]) => value === path)?.[1] ?? path;

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setError("");
    setRows(undefined);
    browseDirectoryTree(token, path, foldersOnly, controller.signal).then(entries => {
      if (!controller.signal.aborted) setRows(entries);
    }).catch(err => {
      if (controller.signal.aborted) return;
      if (err instanceof ApiError && err.code === 401) onExpired();
      else setError("加载路径失败，请检查目录是否存在并可读。");
    });
    return () => controller.abort();
  }, [open, path, foldersOnly, token, onExpired]);

  function visit(next: string) {
    if (next !== path) setHistory(previous => [...previous, next]);
  }

  return <details onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>浏览目录与硬链接</summary>
    {open && <section aria-label="目录浏览">
      <nav aria-label="目录位置">{groups.map(([value, name]) =>
        <button key={value} type="button" disabled={value === path} onClick={() => visit(value)}>{name}</button>)}</nav>
      <p>当前位置 <strong>{label}</strong>{" "}
        {history.length > 1 && <button type="button" onClick={() => setHistory(previous => previous.slice(0, -1))}>返回上次位置</button>}
      </p>
      <label><input type="checkbox" checked={foldersOnly} onChange={event => setFoldersOnly(event.target.checked)} />仅显示文件夹</label>
      {error && <p role="alert">{error}</p>}
      {!error && !rows && <p role="status">正在读取目录…</p>}
      {rows?.length === 0 && <p>此位置没有匹配的条目。</p>}
      {!!rows?.length && <ul>{rows.map(row => <li key={row.path}>
        {row.directory ? <button type="button" onClick={() => visit(row.path)}>{row.name}</button> : row.name}
        {row.rootType && <span> · {row.rootType === "media" ? "媒体库目录" : "下载目录"}</span>}
        {row.direction && <span> · {row.direction === "→" ? "硬链接源目录" : "硬链接目标目录"}{row.locating && " · 自动定位"}</span>}
        {row.exact && row.peer && <> {row.direction} <button type="button" title={row.peer} onClick={() => visit(row.peer!)}>{row.label}</button></>}
      </li>)}</ul>}
    </section>}
  </details>;
}
