import { useEffect, useState } from "react";
import { ApiError, readBasicConfig, updateApplicationConfig, type BasicConfigField } from "../api/client";

export function BasicConfigPage({token, onExpired}: {token: string; onExpired: () => void}) {
  const [fields, setFields] = useState<BasicConfigField[]>([]);
  const [group, setGroup] = useState("系统");
  const [draft, setDraft] = useState<Record<string, string | boolean>>({});
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    const abort = new AbortController();
    readBasicConfig(token, abort.signal).then(setFields).catch(e => {
      if (abort.signal.aborted) return;
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "配置读取失败");
    });
    return () => abort.abort();
  }, [token, onExpired]);

  function edit(field: BasicConfigField, value: string | boolean, clear = false) {
    setDraft(old => {
      const changes = {...old, [field.key]: value};
      if (!clear && value === (field.value ?? "")) delete changes[field.key];
      return changes;
    });
    setNotice(""); setError("");
  }

  async function submit(preview: boolean) {
    setBusy(true); setError(""); setNotice("");
    try {
      await updateApplicationConfig(token, draft, preview);
      if (preview) setNotice("配置校验通过");
      else {
        setDraft({});
        setNotice("配置已保存");
        setFields(await readBasicConfig(token));
      }
    } catch (e) {
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "配置更新失败");
    } finally { setBusy(false); }
  }

  const count = Object.keys(draft).length;
  return <section className="service-card"><h1>基础设置</h1>
    {error && <p role="alert">{error}</p>}{notice && <p role="status">{notice}</p>}
    {group === "系统" && <a href="/web-customization">自定义 CSS 和 JavaScript</a>}
    {fields.length > 0 && <form onSubmit={e => { e.preventDefault(); void submit(false); }}>
      <fieldset disabled={busy}>
        <label>设置分类<select value={group} onChange={e => setGroup(e.target.value)}>
          {[...new Set(fields.map(f => f.group))].map(g => <option key={g}>{g}</option>)}
        </select></label>
        {fields.filter(f => f.group === group).map(field => {
          const value = draft[field.key] ?? field.value ?? "";
          const secret = field.kind === "secret";
          return <div key={field.key}><label>{field.label}
            {field.kind === "checkbox" ? <input name={field.key} type="checkbox" checked={value === true} onChange={e => edit(field, e.target.checked)}/> :
              field.kind === "select" ? <select name={field.key} value={String(value)} onChange={e => edit(field, e.target.value)}>
                {field.options?.every(([key]) => key !== value) && <option>{value}</option>}
                {field.options?.map(([key, label]) => <option key={key} value={key}>{label}</option>)}
              </select> : <input name={field.key} type={secret ? "password" : "text"} autoComplete={secret ? "new-password" : "off"}
                value={String(value)} onChange={e => edit(field, e.target.value)}
                placeholder={secret && field.configured ? "已配置，输入新值可替换" : undefined}/>}
          </label>{field.key === "app.user_agent" && <button type="button" onClick={() => edit(field, navigator.userAgent)}>使用浏览器 User-Agent</button>}{secret && field.configured && !["app.login_password","security.api_key"].includes(field.key) &&
            <button type="button" onClick={() => edit(field, "", !(field.key in draft && value === ""))}>
              {draft[field.key] === "" ? "撤销清除" : "清除" + field.label}
            </button>}</div>;
        })}
        {group === "媒体" && <a href="/media-category">编辑二级分类策略</a>}
        <button type="button" disabled={!count} onClick={() => void submit(true)}>校验配置</button>
        <button type="submit" disabled={!count}>保存配置{count > 0 && `（${count} 项）`}</button>
      </fieldset>
    </form>}
  </section>;
}
