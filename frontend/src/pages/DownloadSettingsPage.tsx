import { useEffect, useState, type FormEvent } from "react";
import { ApiError, getServices } from "../api/client";

type Profile = {
  id: number; name: string; category: string; tags: string; is_paused: number;
  upload_limit: number; download_limit: number; ratio_limit: number; seeding_time_limit: number;
  downloader: string; downloader_name: string;
};
type Profiles = { data: Profile[]; defaultId: string };

async function settingsRequest<T>(token: string, action: string, body = new URLSearchParams()): Promise<T> {
  const response = await fetch("/api/v1/download/config/" + action, { method: "POST", headers: { Authorization: token }, body });
  if (response.status === 401) throw new ApiError("登录已过期", 401);
  const result = await response.json();
  if (!response.ok || !result.success || result.code !== 0) throw new Error(result.message || "下载设置请求失败");
  return result.data as T;
}

const limits = [
  ["upload_limit", "上传限速（KB/s）"], ["download_limit", "下载限速（KB/s）"],
  ["ratio_limit", "分享率上限"], ["seeding_time_limit", "做种时间上限（分钟）"],
] as const;

export function DownloadSettingsPage({ token, onSessionExpired }: { token: string; onSessionExpired: () => void }) {
  const [profiles, setProfiles] = useState<Profiles>();
  const [clients, setClients] = useState<{id: string; name: string}[]>([]);
  const [editing, setEditing] = useState<Profile | "new">();
  const [removing, setRemoving] = useState<number>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  function report(error: unknown) {
    if (error instanceof ApiError && error.code === 401) onSessionExpired();
    else setError(error instanceof Error ? error.message : "下载设置暂不可用");
  }
  async function load() {
    const [list, services] = await Promise.all([settingsRequest<Profiles>(token, "list"), getServices(token)]);
    setProfiles(list);
    setClients(services.downloaders);
  }
  useEffect(() => { void load().catch(report); }, [token]);

  async function change(action: string, fields: URLSearchParams, message: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await settingsRequest(token, action, fields);
      setEditing(undefined);
      setRemoving(undefined);
      setNotice(message);
      await load();
    } catch (error) { report(error); }
    finally { setBusy(false); }
  }

  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const fields = new URLSearchParams();
    new FormData(event.currentTarget).forEach((value, key) => fields.set(key, String(value)));
    if (editing && editing !== "new") fields.set("sid", String(editing.id));
    void change("update", fields, "下载设置已保存");
  }

  const selected = editing === "new" ? undefined : editing;
  return <section className="services-page">
    <header className="services-heading"><h1>下载设置</h1><button type="button" className="primary-button"
      disabled={busy || !profiles} onClick={() => { setEditing("new"); setRemoving(undefined); setNotice(""); }}>新增下载设置</button></header>
    {error && <p role="alert">{error} <button onClick={() => { setError(""); void load().catch(report); }}>重新加载</button></p>}
    {notice && <p role="status">{notice}</p>}
    {!profiles && !error && <p role="status">正在读取下载设置…</p>}
    {editing && <form className="service-card" key={selected?.id ?? "new"} onSubmit={save}>
      <h2>{selected ? "编辑下载设置" : "新增下载设置"}</h2>
      <fieldset className="diagnostic-fields" disabled={busy}>
        <label>名称<input name="name" defaultValue={selected?.name} maxLength={128} required /></label>
        <label>下载器<select name="downloader" required defaultValue={selected?.downloader || ""}>
          <option value="">请选择</option>{clients.map(client => <option key={client.id} value={client.id}>{client.name}</option>)}
        </select></label>
        <label>添加后<select name="is_paused" defaultValue={selected?.is_paused || 0}><option value="0">开始下载</option><option value="1">暂停下载</option></select></label>
        <label>分类（qBittorrent）<input name="category" defaultValue={selected?.category} /></label>
        <label>标签（用分号分隔）<input name="tags" defaultValue={selected?.tags} /></label>
        {limits.map(([key, label]) => <label key={key}>{label}<input name={key} type="number" min="0" step={key === "ratio_limit" ? ".01" : "1"} defaultValue={selected?.[key] || ""} placeholder="0 表示不限" /></label>)}
        <button type="submit">保存下载设置</button><button type="button" onClick={() => setEditing(undefined)}>取消</button>
      </fieldset>
    </form>}
    <div className="service-grid">{profiles?.data.map(item => {
      const current = String(item.id) === profiles.defaultId;
      return <article className="service-card" key={item.id}>
        <header><h2>{item.name}</h2>{current && <span>默认设置</span>}</header>
        <p>{item.downloader_name || "未配置下载器"} · {item.is_paused ? "添加后暂停" : "添加后开始"}</p>
        {item.category && <p>分类　{item.category}</p>}{item.tags && <p>标签　{item.tags}</p>}
        <dl>{limits.map(([key, label]) => <div key={key}><dt>{label}</dt><dd>{item[key] || "不限"}</dd></div>)}</dl>
        <div className="service-card__actions">
          {!current && <button disabled={busy} onClick={() => void change("default", new URLSearchParams({sid: String(item.id)}), "默认下载设置已更新")}>设为默认</button>}
          {item.id > 0 && <><button disabled={busy} onClick={() => { setEditing(item); setRemoving(undefined); setNotice(""); }}>编辑</button>
            {removing !== item.id && <button disabled={busy} onClick={() => setRemoving(item.id)}>删除</button>}</>}
        </div>
        {removing === item.id && <div><p>删除“{item.name}”{current ? "并恢复系统预设" : ""}？</p>
          <button disabled={busy} onClick={() => void change("delete", new URLSearchParams({sid: String(item.id)}), "下载设置已删除")}>确认删除</button>
          <button disabled={busy} onClick={() => setRemoving(undefined)}>取消删除</button></div>}
      </article>;
    })}</div>
  </section>;
}
