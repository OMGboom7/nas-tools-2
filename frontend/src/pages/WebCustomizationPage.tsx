import { useEffect, useState } from "react";
import { ApiError, editWebCustomization, type WebCustomizationState } from "../api/client";

export function WebCustomizationPage({token, onExpired}: {token: string; onExpired: () => void}) {
  const [stored, setStored] = useState<WebCustomizationState>();
  const [css, setCSS] = useState("");
  const [javascript, setJavaScript] = useState("");
  const [saving, setSaving] = useState(false);
  const [reload, setReload] = useState(0);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    const abort = new AbortController();
    editWebCustomization(token, undefined, abort.signal).then(value => {
      if (abort.signal.aborted) return;
      setStored(value); setCSS(value.css); setJavaScript(value.javascript);
      setError(""); setNotice("");
    }).catch(e => {
      if (abort.signal.aborted) return;
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "网页定制读取失败");
    });
    return () => abort.abort();
  }, [token, onExpired, reload]);

  async function save() {
    if (!stored) return;
    setSaving(true); setError(""); setNotice("");
    try {
      const updated = await editWebCustomization(token, {css, javascript, revision: stored.revision});
      setStored(updated); setNotice("已保存。重新打开工作区后生效。");
    } catch (e) {
      if (e instanceof ApiError && e.code === 401) onExpired();
      else setError(e instanceof Error ? e.message : "网页定制保存失败");
    } finally { setSaving(false); }
  }

  const pending = stored && !stored.active && Boolean(stored.css || stored.javascript);
  const changed = stored && (css !== stored.css || javascript !== stored.javascript);
  return <section className="service-card"><h1>自定义 CSS 和 JavaScript</h1>
    <p>保存后，自定义样式和脚本会在所有已登录用户的工作区加载。</p>
    {pending && <p role="status">已读入旧版配置。请核对内容后保存，以便在新版工作区启用。</p>}
    {error && <p role="alert">{error}</p>}{notice && <p role="status">{notice}</p>}
    <form onSubmit={e => {e.preventDefault(); void save();}}>
      <fieldset disabled={!stored || saving}>
        <label>CSS<textarea name="css" rows={9} spellCheck={false} value={css}
          onChange={e => {setCSS(e.target.value); setNotice("");}}/></label>
        <label>JavaScript<textarea name="javascript" rows={12} spellCheck={false} value={javascript}
          onChange={e => {setJavaScript(e.target.value); setNotice("");}}/></label>
        <button disabled={!changed && !pending}>保存网页定制</button>
      </fieldset>
    </form>
    <button disabled={saving} onClick={() => {setStored(undefined); setReload(n => n + 1);}}>重新读取</button>
    <a href="/basic">返回基础设置</a>
  </section>;
}
