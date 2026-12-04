import { useEffect, useState } from "react";
import { ApiError, readCategoryPolicy, saveCategoryPolicy, selectCategoryPolicy, type CategoryPolicy } from "../api/client";

export function MediaCategoryPage({ token, onSessionExpired }: { token: string; onSessionExpired: () => void }) {
  const [policy, setPolicy] = useState<CategoryPolicy>();
  const [strategy, setStrategy] = useState("");
  const [draft, setDraft] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(true);
  const [reload, setReload] = useState(0);

  useEffect(() => {
    let current = true;
    setBusy(true);
    readCategoryPolicy(token).then(saved => {
      if (current) { setPolicy(saved); setStrategy(saved.category_name); setDraft(saved.text); }
    }).catch(error => {
      if (!current) return;
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "读取分类配置失败");
    }).finally(() => { if (current) setBusy(false); });
    return () => { current = false; };
  }, [token, reload, onSessionExpired]);

  async function run(work: () => Promise<void>) {
    setBusy(true);
    setNotice("");
    try { await work(); }
    catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "分类配置请求失败");
    } finally { setBusy(false); }
  }
  const dirty = policy !== undefined && draft !== policy.text;
  const discard = () => !dirty || window.confirm("放弃尚未保存的分类修改？");
  return <section className="filter-settings" aria-label="媒体分类">
    <h1>媒体分类</h1>
    {notice && <p role="status">{notice}</p>}
    <fieldset disabled={busy}>
      <section className="service-card">
        <h2>二级分类策略</h2>
        <form className="service-toolbar" onSubmit={event => {
          event.preventDefault();
          if (discard()) void run(async () => {
            await selectCategoryPolicy(token, strategy.trim());
            setPolicy(undefined); setReload(value => value + 1); setNotice("分类策略已更新");
          });
        }}>
          <label>策略名称 <input value={strategy} placeholder="留空停用分类" onChange={e => setStrategy(e.target.value)} /></label>
          <button disabled={policy?.category_name === strategy.trim()}>应用策略</button>
          <button type="button" onClick={() => { if (discard()) { setNotice(""); setReload(value => value + 1); } }}>重新读取</button>
        </form>
        {policy?.category_name ? <form onSubmit={event => {
          event.preventDefault();
          void run(async () => {
            const revision = await saveCategoryPolicy(token, policy, draft);
            setPolicy({ ...policy, text: draft, revision }); setNotice("分类配置已保存");
          });
        }}>
          <label className="category-editor">{policy.category_name}.yaml
            <textarea name="category_yaml" spellCheck={false} rows={24} value={draft} onChange={e => setDraft(e.target.value)} />
          </label>
          <button className="secondary-button" disabled={!dirty || policy.category_name !== strategy.trim()}>保存分类配置</button>
        </form> : policy && <p>二级分类已停用。填写策略名称可启用已有策略或从默认模板创建。</p>}
      </section>
    </fieldset>
  </section>;
}
