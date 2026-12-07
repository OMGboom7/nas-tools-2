import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, listMediaFiles, mediaFileRoots, renameMediaFile, type MediaFileEntry, type OrganizationRoot } from "../api/client";

import { DirectoryTree } from "../components/DirectoryTree";
import { SelectedMediaRemoval } from "./SelectedMediaRemoval";

export function MediaFilesPage({ token, onExpired, initialDirectory, onNavigate }: { onNavigate:(path:string)=>void; initialDirectory: string | null; token: string; onExpired: () => void }) {
  const [selected,setSelected] = useState<string[]>([]);
  const requested = useRef(initialDirectory);
  const [roots, setRoots] = useState<OrganizationRoot[]>();
  const [rootId, setRootId] = useState("");
  const [directory, setDirectory] = useState(".");
  const [entries, setEntries] = useState<MediaFileEntry[]>();
  const [editing, setEditing] = useState<MediaFileEntry>();
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [revision, setRevision] = useState(0);
  const root = roots?.find(item => item.id === rootId);

  const report = useCallback((e: unknown) => {
    if (e instanceof ApiError && e.code === 401) onExpired();
    else setError(e instanceof Error ? e.message : "文件请求失败");
  }, [onExpired]);

  useEffect(() => {
    const controller = new AbortController();
    mediaFileRoots(token, controller.signal).then(items => {
      if (controller.signal.aborted) return;
      setRoots(items);
      const path = requested.current?.replace(/\/+$/, "");
      requested.current = null;
      if (path) {
        const match = items.filter(item => path === item.path || path.startsWith(item.path + "/")).sort((a,b) => b.path.length - a.path.length)[0];
        if (match) {
          setRootId(match.id); setDirectory(path.slice(match.path.length + 1) || "."); return;
        }
        setError("指定路径位于配置目录之外");
      }
      setRootId(id => items.some(item => item.id === id) ? id : items[0]?.id || "");
    }).catch(e => { if (!controller.signal.aborted) report(e); });
    return () => controller.abort();
  }, [token, report, revision]);

  useEffect(() => {
    if (!rootId) return;
    const controller = new AbortController();
    listMediaFiles(token, rootId, directory, controller.signal).then(items => {
      if (!controller.signal.aborted) setEntries(items);
    }).catch(e => { if (!controller.signal.aborted) report(e); });
    return () => controller.abort();
  }, [token, rootId, directory, report, revision]);

  function navigate(next: string, id = rootId) {
    setEditing(undefined); setEntries(undefined); setError(""); setNotice("");
    setRootId(id); setDirectory(next); setSelected([]);
  }

  function identify(relative:string) {
    if (!root) return;
    const source = relative === "." ? root.path : root.path + "/" + relative;
    onNavigate("/organization?" + new URLSearchParams({action:"custom",source}));
  }

  async function save() {
    if (!root || !editing || busy) return;
    setBusy(true); setError(""); setNotice("");
    try {
      const target = await renameMediaFile(token, root.path + "/" + editing.path, name);
      setSelected([]); setNotice("已重命名为 " + target); setEditing(undefined); setEntries(undefined); setRevision(n => n + 1);
    } catch (e) { report(e); }
    finally { setBusy(false); }
  }

  return <section className="service-card">
    <h1>文件管理</h1>
    <DirectoryTree token={token} onExpired={onExpired} />
    {error && <p role="alert">{error} <button disabled={busy} onClick={() => { setError(""); setRevision(n => n + 1); }}>重新读取</button></p>}
    {notice && <p role="status">{notice}</p>}
    {roots?.length === 0 && <p>尚未配置媒体目录或下载目录。</p>}
    {!!roots?.length && <label>配置目录 <select value={rootId} disabled={busy} onChange={e => navigate(".", e.target.value)}>
      {roots.map(item => <option key={item.id} value={item.id}>{item.label} · {item.path}</option>)}
    </select></label>}
    {root && <p>当前目录 {root.path}{directory === "." ? "" : "/" + directory}{" "}
      <button disabled={busy} onClick={() => identify(directory)}>整理当前目录</button>{" "}
      {directory !== "." && <button disabled={busy} onClick={() => navigate(directory.split("/").slice(0, -1).join("/") || ".")}>上一级</button>}
    </p>}
    {editing && <form onSubmit={e => { e.preventDefault(); void save(); }}>
      <label>将 {editing.name} 重命名为 <input required value={name} disabled={busy} onChange={e => setName(e.target.value)} /></label>{" "}
      <button disabled={busy || !name || name === editing.name}>保存名称</button>{" "}
      <button type="button" disabled={busy} onClick={() => setEditing(undefined)}>取消</button>
    </form>}
    {root && !entries && !error && <p role="status">正在读取目录…</p>}
    {entries?.length === 0 && <p>此目录为空。</p>}
    {!!entries?.length && <table><thead><tr><th>选择</th><th>名称</th><th>操作</th></tr></thead><tbody>
      {entries.map(item => <tr key={item.path}>
        <td><input type="checkbox" aria-label={"选择 " + item.name} checked={selected.includes(item.path)} disabled={busy}
          onChange={e => setSelected(e.target.checked ? [...selected,item.path] : selected.filter(p => p !== item.path))} /></td><td>{item.directory
        ? <button disabled={busy} onClick={() => navigate(item.path)}>{item.name}</button> : item.name}</td>
        <td><button disabled={busy} aria-label={"整理 " + item.name} onClick={() => identify(item.path)}>整理</button>{" "}
        <button disabled={busy} aria-label={"重命名 " + item.name} onClick={() => { setEditing(item); setName(item.name); setNotice(""); setError(""); }}>重命名</button></td></tr>)}
    </tbody></table>}
    {root && <SelectedMediaRemoval token={token} selection={{files:selected.map(p => root.path + "/" + p)}} disabled={busy}
      onExpired={onExpired} onChanged={() => {setSelected([]);setRevision(n => n+1);}} />}
  </section>;
}
