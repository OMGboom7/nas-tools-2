import { useEffect, useState, type FormEvent } from "react";
import { ApiError, filterRuleRequest } from "../api/client";

type Rule<T> = { id: number; name: string; pri: string; include: T; exclude: T; size: string; free: string };
type Group<T> = { id: number; name: string; default: string; rules: Rule<T>[] };
type Catalog = { ruleGroups: Group<string[]>[]; initRules: Group<string>[] };
type Props = { token: string; onSessionExpired: () => void };
const blank = { id: 0, name: "", pri: "1", include: "", exclude: "", size: "", free: "" };

function formFields(event: FormEvent<HTMLFormElement>) {
  event.preventDefault();
  const fields = new URLSearchParams();
  new FormData(event.currentTarget).forEach((value, key) => fields.append(key, String(value)));
  return fields;
}

export function FilterRulesPage({ token, onSessionExpired }: Props) {
  const [catalog, setCatalog] = useState<Catalog>();
  const [selected, setSelected] = useState(0);
  const [draft, setDraft] = useState<Rule<string>>();
  const [share, setShare] = useState("");
  const [busy, setBusy] = useState(true);
  const [notice, setNotice] = useState("");
  const [reload, setReload] = useState(0);
  const group = catalog?.ruleGroups.find(item => item.id === selected) ?? catalog?.ruleGroups[0];

  useEffect(() => {
    let current = true;
    setBusy(true);
    filterRuleRequest<Catalog>(token, "list").then(result => {
      if (current) setCatalog(result);
    }).catch(error => {
      if (!current) return;
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "读取筛选规则失败");
    }).finally(() => { if (current) setBusy(false); });
    return () => { current = false; };
  }, [token, onSessionExpired, reload]);

  function select(id: number) {
    setSelected(id);
    setShare("");
    setDraft(undefined);
  }

  async function run(work: () => Promise<void>) {
    setBusy(true);
    setNotice("");
    try { await work(); }
    catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "筛选规则操作失败");
    } finally { setBusy(false); }
  }

  async function save(action: string, fields: URLSearchParams, message: string) {
    await run(async () => {
      const result = await filterRuleRequest<{ id?: number }>(token, action, fields);
      const next = (action === "group/add" || action === "rule/import") ? result.id : group?.id;
      select(next ?? 0);
      setNotice(message);
      setCatalog(undefined);
      setReload(value => value + 1);
    });
  }

  const byID = (id: number) => new URLSearchParams({ id: String(id) });
  return <section className="filter-settings" aria-label="筛选规则">
    <h1>筛选规则</h1>
    {notice && <p role="status">{notice}</p>}
    {busy && <p role="status">正在处理…</p>}
    {!catalog && !busy && <button onClick={() => setReload(value => value + 1)}>重新读取</button>}
    {catalog && <fieldset disabled={busy}>
      <section className="service-card"><h2>规则组</h2>
        <form className="service-toolbar" onSubmit={event => {
          const fields = formFields(event);
          fields.set("default", fields.has("default") ? "Y" : "N");
          void save("group/add", fields, "规则组已保存");
        }}>
          <label>组名 <input name="name" required maxLength={256} /></label>
          <label><input type="checkbox" name="default" /> 设为默认组</label><button>保存规则组</button>
        </form>
        {group ? <>
          <div className="service-toolbar">
            <label>当前规则组 <select value={group.id} onChange={event => select(Number(event.target.value))}>
              {catalog.ruleGroups.map(item => <option key={item.id} value={item.id}>{item.name}{item.default === "Y" ? "（默认）" : ""}</option>)}
            </select></label>
            <button onClick={() => void save("group/default", byID(group.default === "Y" ? 0 : group.id), "默认组已更新")}>{group.default === "Y" ? "取消默认" : "设为默认"}</button>
            <button onClick={() => void run(async () => setShare((await filterRuleRequest<{ string: string }>(token, "rule/share", byID(group.id))).string))}>分享规则组</button>
            <button onClick={() => { if (window.confirm("删除「" + group.name + "」和组内全部规则？")) void save("group/delete", byID(group.id), "规则组已删除"); }}>删除规则组</button>
          </div>
          {share && <label>分享码 <textarea readOnly value={share} onFocus={event => event.target.select()} /></label>}
          {group.rules.map(rule => <div className="service-toolbar" key={rule.id}>
            <strong>{rule.name}</strong><span>优先级 {rule.pri}</span>
            <button onClick={() => setDraft({ ...rule, include: rule.include.join("\n"), exclude: rule.exclude.join("\n") })}>编辑</button>
            <button onClick={() => { if (window.confirm("删除规则「" + rule.name + "」？")) void save("rule/delete", byID(rule.id), "规则已删除"); }}>删除</button>
          </div>)}
          {!group.rules.length && <p>组内还没有规则。</p>}
          <button className="secondary-button" onClick={() => setDraft({ ...blank })}>新增规则</button>
          {draft && <form onSubmit={event => {
            const fields = formFields(event);
            fields.set("group_id", String(group.id));
            fields.set("rule_id", String(draft.id));
            void save("rule/update", fields, "规则已保存");
          }}>
            <div className="editor-grid">
              <label>规则名称<input name="rule_name" required maxLength={256} value={draft.name} onChange={e => setDraft({ ...draft, name: e.target.value })} /></label>
              <label>优先级（数值越小越优先）<input name="rule_pri" type="number" required value={draft.pri} onChange={e => setDraft({ ...draft, pri: e.target.value })} /></label>
              <label>包含规则<textarea name="rule_include" value={draft.include} onChange={e => setDraft({ ...draft, include: e.target.value })} /></label>
              <label>排除规则<textarea name="rule_exclude" value={draft.exclude} onChange={e => setDraft({ ...draft, exclude: e.target.value })} /></label>
              <label>大小限制（GB）<input name="rule_sizelimit" pattern="[0-9]+(,[0-9]+)?" placeholder="上限，或用英文逗号分隔上下限" value={draft.size} onChange={e => setDraft({ ...draft, size: e.target.value })} /></label>
              <label>促销<select name="rule_free" value={draft.free} onChange={e => setDraft({ ...draft, free: e.target.value })}>
                <option value="">全部</option><option value="1.0 1.0">普通</option><option value="1.0 0.0">免费</option><option value="2.0 0.0">2X免费</option>
                {!["", "1.0 1.0", "1.0 0.0", "2.0 0.0"].includes(draft.free) && <option>{draft.free}</option>}
              </select></label>
            </div>
            {catalog.initRules.map(template => <details key={template.id}><summary>套用模板 · {template.name}</summary>
              {template.rules.map(rule => <button type="button" key={rule.id} onClick={() => setDraft({ ...draft, name: rule.name, include: rule.include, exclude: rule.exclude })}>{rule.name}</button>)}
            </details>)}
            <div className="service-toolbar"><button>保存规则</button><button type="button" onClick={() => setDraft(undefined)}>取消</button></div>
          </form>}
        </> : <p>还没有规则组。</p>}
      </section>
      <section className="service-card"><h2>导入与恢复</h2>
        <form className="service-toolbar" onSubmit={event => void save("rule/import", formFields(event), "分享规则已导入")}>
          <label>导入分享码 <textarea name="content" required /></label><button>导入规则组</button>
        </form>
        <form onSubmit={event => {
          const fields = formFields(event);
          if (!fields.has("groupids")) { setNotice("请选择要恢复的模板"); return; }
          if (window.confirm("用内置模板替换所选组的现有规则？")) void save("group/restore", fields, "所选模板已恢复");
        }}>
          <div className="service-toolbar">{catalog.initRules.map(template => <label key={template.id}>
            <input type="checkbox" name="groupids" value={template.id} /> {template.name}（{template.rules.length} 条规则）
          </label>)}<button>恢复所选模板</button></div>
        </form>
      </section>
    </fieldset>}
  </section>;
}
