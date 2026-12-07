import { useEffect, useState } from "react";
import { ApiError, browseLibraryFolders, readLibraryDirectories, updateLibraryDirectory, type LibraryDirectoryKey, type LibraryDirectories } from "../api/client";

const groups: [LibraryDirectoryKey, string][] = [
  ["movie_path", "电影"], ["tv_path", "电视剧"], ["anime_path", "动漫"], ["unknown_path", "未识别"],
];

export function LibraryDirectoriesPage({token, onSessionExpired}: {token: string; onSessionExpired: () => void}) {
  const [directories, setDirectories] = useState<LibraryDirectories>();
  const [kind, setKind] = useState<LibraryDirectoryKey>("movie_path");
  const [path, setPath] = useState("");
  const [original, setOriginal] = useState("");
  const [folders, setFolders] = useState<string[]>();
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    readLibraryDirectories(token, controller.signal).then(result => {
      if (!controller.signal.aborted) setDirectories(result);
    }).catch(e => {
      if (controller.signal.aborted) return;
      if (e instanceof ApiError && e.code === 401) onSessionExpired();
      else setError(e instanceof Error ? e.message : "读取目录失败");
    });
    return () => controller.abort();
  }, [token, onSessionExpired, reload]);

  function resetForm() {
    setPath(""); setOriginal(""); setFolders(undefined);
  }
  async function run(work: () => Promise<void>) {
    setBusy(true); setError(""); setNotice("");
    try { await work(); }
    catch (e) {
      if (e instanceof ApiError && e.code === 401) onSessionExpired();
      else setError(e instanceof Error ? e.message : "目录请求失败");
    } finally { setBusy(false); }
  }
  function save(operation: "add" | "sub" | "set", value: string) {
    void run(async () => {
      await updateLibraryDirectory(token, kind, operation, value, operation === "set" ? path : "");
      resetForm();
      setDirectories(undefined);
      setReload(n => n + 1);
      setNotice("目录配置已保存");
    });
  }
  function browse(dir: string) {
    void run(async () => {
      const items = await browseLibraryFolders(token, dir);
      setPath(dir); setFolders(items);
    });
  }
  return <section className="service-card">
    <h1>媒体库目录</h1>
    {error && <p role="alert">{error} <button onClick={() => { setError(""); setReload(n => n + 1); }}>重新读取</button></p>}
    {notice && <p role="status">{notice}</p>}
    <fieldset disabled={busy || !directories}>
      <label>媒体类型 <select value={kind} onChange={e => { setKind(e.target.value as LibraryDirectoryKey); resetForm(); setNotice(""); }}>
        {groups.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
      </select></label>
      {directories && (directories[kind].length ? <ul>{directories[kind].map((entry, i) => <li key={i}>
        <span>{entry}</span>{" "}
        <button onClick={() => { setOriginal(entry); setPath(entry); setFolders(undefined); }}>编辑</button>{" "}
        <button onClick={() => save("sub", entry)}>移除配置</button>
      </li>)}</ul> : <p>尚未配置此类目录</p>)}
      <form onSubmit={e => { e.preventDefault(); save(original ? "set" : "add", original || path); }}>
        <label>目录路径 <input name="libraryPath" value={path} onChange={e => { setPath(e.target.value); setFolders(undefined); }} /></label>
        <button type="button" onClick={() => browse(path || "/")}>浏览子目录</button>{" "}
        <button disabled={!path.trim() || path === original}>{original ? "保存修改" : "添加目录"}</button>{" "}
        {original && <button type="button" onClick={resetForm}>取消编辑</button>}
      </form>
      {folders && <div aria-label="子目录">
        <button onClick={() => browse(path.replace(/[/\\]+$/, "").replace(/[^/\\]+$/, "") || "/")}>上一级</button>
        {folders.length ? <ul>{folders.map(dir => <li key={dir}><button onClick={() => browse(dir)}>{dir}</button></li>)}</ul> : <p>没有子目录</p>}
      </div>}
    </fieldset>
  </section>;
}
