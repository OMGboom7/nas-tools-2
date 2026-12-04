import { useEffect, useState, type FormEvent } from "react";
import { ApiError } from "../api/client";

type Upload = { filename: string; digest: string };
type Profile = { id: number; name: string };
async function command<T>(token: string, cmd: string, data: object): Promise<T> {
  const response = await fetch("/do", {
    method: "POST", headers: { Authorization: token, "Content-Type": "application/json" },
    body: JSON.stringify({ cmd, data }),
  });
  if (!response.ok) throw new ApiError("下载请求失败", response.status);
  return response.json();
}

export function TorrentBatchForm({ token, onSessionExpired, onSubmitted }: {
  token: string; onSessionExpired: () => void; onSubmitted: () => Promise<void>;
}) {
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [setting, setSetting] = useState("");
  const [dirs, setDirs] = useState<string[]>([]);
  const [directory, setDirectory] = useState("");
  const [urls, setUrls] = useState("");
  const [files, setFiles] = useState<File[]>([]);
  const [inputKey, setInputKey] = useState(0);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (!open) return;
    let active = true;
    command<{ code: number; data: Profile[] }>(token, "get_download_setting", {}).then(r => {
      if (active && r.code === 0) setProfiles(r.data);
    }).catch(e => { if (active && e instanceof ApiError && e.code === 401) onSessionExpired(); });
    return () => { active = false; };
  }, [open, token]);
  useEffect(() => {
    if (!open) return;
    let active = true;
    command<{ code: number; paths: string[] }>(token, "get_download_dirs", { sid: setting }).then(r => {
      if (active) setDirs(r.code === 0 ? r.paths : []);
    }).catch(e => { if (active && e instanceof ApiError && e.code === 401) onSessionExpired(); });
    return () => { active = false; };
  }, [open, token, setting]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (busy) return;
    setBusy(true);
    setNotice("");
    const links = urls.split(/\r?\n/).map(s => s.trim()).filter(Boolean);
    try {
      const uploads: { upload: Upload }[] = [];
      for (const file of files) {
        const body = new FormData();
        body.append("file", file);
        const response = await fetch("/api/v1/downloads/upload", { method: "POST", headers: { Authorization: token }, body });
        if (!response.ok) throw new ApiError(file.name + " 上传失败，请检查文件格式和大小。", response.status);
        const upload: Upload = await response.json();
        if (!upload.digest) throw new Error(file.name + " 上传失败");
        uploads.push({ upload });
      }
      const result = await command<{ code: number; tasks: string[]; msg: string }>(token, "download_torrent",
        { files: uploads, urls: links, dl_setting: setting, dl_dir: directory });
      const accepted = result.tasks.length;
      setNotice([result.msg, accepted ? "已确认的任务编号：" + result.tasks.join("、") : ""].filter(Boolean).join(" "));
      if (accepted) {
        setFiles(files.slice(accepted));
        setInputKey(key => key + 1);
        setUrls(links.slice(Math.max(0, accepted - files.length)).join("\n"));
        await onSubmitted();
      }
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "提交结果未知，请核对下载回执。");
    } finally { setBusy(false); }
  }

  return <details className="download-magnet-form" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>批量添加种子文件和站点链接</summary>
    <form onSubmit={event => void submit(event)}><fieldset disabled={busy}>
      <label>种子文件（每个最多 8 MiB）<input key={inputKey} type="file" multiple accept=".torrent" onChange={e => setFiles(Array.from(e.target.files || []))} /></label>
      {files.length > 0 && <p>{files.map(f => f.name).join("、")}</p>}
      <label>站点链接（每行一个）<textarea rows={3} value={urls} onChange={e => setUrls(e.target.value)} /></label>
      <label>下载设置<select value={setting} onChange={e => { setSetting(e.target.value); setDirectory(""); }}>
        <option value="">默认下载设置</option><option value="-2">不使用下载设置</option>
        {profiles.map(p => <option key={p.id} value={String(p.id)}>{p.name}</option>)}
      </select></label>
      <label>保存目录<input list="batch-download-dirs" placeholder="使用配置的目录" value={directory} onChange={e => setDirectory(e.target.value)} /></label>
      <datalist id="batch-download-dirs">{dirs.map(d => <option key={d} value={d} />)}</datalist>
      <button type="submit" disabled={files.length === 0 && !urls.trim()}>{busy ? "提交中…" : "提交本批下载"}</button>
    </fieldset></form>
    {notice && <p role="status">{notice}</p>}
  </details>;
}
