import { useEffect, useState } from "react";
import { ApiError, systemPreference, type PreferenceKey } from "../api/client";

const labels: Record<PreferenceKey,string> = {
  DefaultRssSettingMOV: "电影订阅默认设置", DefaultRssSettingTV: "剧集订阅默认设置",
  SyncLibrary: "同步媒体库", UserIndexerSites: "启用的索引站点",
};
const fields = {
  restype: "质量", pix: "分辨率", team: "制作组或字幕组", include: "包含关键词", exclude: "排除关键词",
  rule: "过滤规则编号", download_setting: "下载设置编号", over_edition: "洗版", rss_sites: "订阅站点", search_sites: "搜索站点",
};
const isSiteList = (field: string) => field === "rss_sites" || field === "search_sites";
const lines = (text: string) => text.split(/\r?\n/).map(line => line.trim()).filter(Boolean);

function PreferenceEditor({token, setting, onExpired}: {token: string; setting: PreferenceKey; onExpired: () => void}) {
  const [raw, setRaw] = useState<string>();
  const [draft, setDraft] = useState<Record<string,string>>({});
  const [error,setError] = useState("");
  const [notice,setNotice] = useState("");
  const [saving,setSaving] = useState(false);
  const [revision,setRevision] = useState(0);
  const list = setting === "SyncLibrary" || setting === "UserIndexerSites";
  useEffect(() => {
    let current = true;
    setRaw(undefined); setDraft({}); setError(""); setNotice("");
    systemPreference(token, setting).then(value => {
      if (!current) return;
      if (value) JSON.parse(value);
      setRaw(value);
    }).catch(e => {
      if (!current) return;
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "设置读取失败");
    });
    return () => { current = false; };
  }, [token,setting,onExpired,revision]);
  const current = raw ? JSON.parse(raw) : list ? [] : {};
  function value(field: string): string {
    if (field in draft) return draft[field];
    const stored = list ? current : current?.[field];
    return Array.isArray(stored) ? stored.join("\n") : String(stored ?? (field === "over_edition" ? "0" : ""));
  }
  function edit(field: string, text: string) {
    setDraft(old => ({...old,[field]: text})); setNotice("");
  }
  async function save() {
    if (raw === undefined) return;
    setSaving(true); setError(""); setNotice("");
    try {
      const patch = Object.fromEntries(Object.entries(draft).map(([key, text]) => [key, isSiteList(key) ? lines(text) : text]));
      const result = await systemPreference(token, setting, list ? {expected:raw,value:JSON.stringify(lines(value("ids")))} : {expected:raw,patch});
      setRaw(result); setDraft({}); setNotice("设置已保存");
    } catch (e) {
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "保存失败");
    } finally {setSaving(false);}
  }
  return <form onSubmit={e => { e.preventDefault(); void save(); }}>
    {error && <p role="alert">{error}</p>}{notice && <p role="status">{notice}</p>}
    <fieldset disabled={raw === undefined || saving}>
      {list ? <label>{setting === "SyncLibrary" ? "媒体库编号" : "索引站点编号"}（每行一个）
        <textarea name="ids" rows={5} value={value("ids")} onChange={e => edit("ids",e.target.value)} />
      </label> : Object.entries(fields).map(([key,label]) => <label key={key}>{label}
        {isSiteList(key) ? <textarea name={key} placeholder="每行一个站点" value={value(key)} onChange={e => edit(key,e.target.value)} /> :
          key === "over_edition" ? <select name={key} value={value(key)} onChange={e => edit(key,e.target.value)}><option value="0">否</option><option value="1">是</option></select> :
          <input name={key} value={value(key)} onChange={e => edit(key,e.target.value)} />}
      </label>)}
      <button disabled={!Object.keys(draft).length}>保存设置</button>
    </fieldset>
    <button type="button" disabled={saving} onClick={() => setRevision(n => n + 1)}>重新读取</button>
  </form>;
}

export function SystemPreferences({token,onExpired}: {token: string; onExpired: () => void}) {
  const [setting,setSetting] = useState<PreferenceKey>("DefaultRssSettingMOV");
  return <section className="service-card"><h1>系统偏好设置</h1>
    <label>设置项 <select value={setting} onChange={e => setSetting(e.target.value as PreferenceKey)}>
      {Object.entries(labels).map(([key,label]) => <option key={key} value={key}>{label}</option>)}
    </select></label>
    <PreferenceEditor key={setting} token={token} setting={setting} onExpired={onExpired}/>
  </section>;
}
