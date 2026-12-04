import { useEffect, useState, type FormEvent } from "react";
import { ApiError } from "../api/client";

type Word = { id: number; replaced: string; replace: string; front: string; back: string; offset: string; type: number; season: number; enabled: number; regex: number; help: string };
type Group = { id: string | number; name: string; link: string; type: string | number; seasons: string | number; words: Word[] };
type PreviewGroup = Omit<Group, "words"> & { words: Record<string, Word> };
type Reply = { code: number; msg?: string; message?: string; result?: Group[]; groups?: PreviewGroup[]; note_string?: string; string?: string };
type Props = { token: string; admin: boolean; onSessionExpired: () => void };
const types = ["", "屏蔽", "替换", "替换并偏移集数", "集数偏移"];
const blank: Word = { id: 0, replaced: "", replace: "", front: "", back: "", offset: "EP", type: 1, season: -1, enabled: 1, regex: 0, help: "" };

async function call(token: string, cmd: string, data: object = {}): Promise<Reply> {
  const response = await fetch("/do", { method: "POST", headers: { Authorization: token, "Content-Type": "application/json" }, body: JSON.stringify({ cmd, data }) });
  const reply: Reply = await response.json();
  if (!response.ok || reply.code !== 0) throw new ApiError(reply.msg || reply.message || "识别词操作失败", response.status);
  return reply;
}

function describe(word: Word) {
  const parts = [];
  if (word.type !== 4) parts.push(word.type === 1 ? word.replaced : word.replaced + " → " + word.replace);
  if (word.type >= 3) parts.push(word.front + " … " + word.back + " → " + word.offset);
  return parts.join("；");
}

function toggle(values: string[], key: string) {
  return values.includes(key) ? values.filter(value => value !== key) : [...values, key];
}

function WordEditor({ group, word, onSave, onClose }: { group: Group; word: Word; onSave: (fields: object) => void; onClose: () => void }) {
  const [kind, setKind] = useState(word.type);
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const fields = new FormData(event.currentTarget);
    onSave({ ...Object.fromEntries(fields), id: word.id, gid: group.id, group_type: group.type,
      enabled: fields.has("enabled") ? 1 : 0, regex: kind === 3 || fields.has("regex") ? 1 : 0 });
  }
  return <form onSubmit={submit}><h3>{word.id ? "编辑识别词" : "新增识别词"}</h3>
    <div className="editor-grid">
      <label>类型<select name="type" value={kind} onChange={e => setKind(Number(e.target.value))}>{types.slice(1).map((label, i) => <option key={label} value={i + 1}>{label}</option>)}</select></label>
      {kind !== 4 && <label>匹配词<input required name="new_replaced" defaultValue={word.replaced} /></label>}
      {(kind === 2 || kind === 3) && <label>替换为<input name="new_replace" defaultValue={word.replace} /></label>}
      {kind >= 3 && <><label>集数前缀<input name="new_front" defaultValue={word.front} /></label><label>集数后缀<input name="new_back" defaultValue={word.back} /></label>
        <label>集数表达式<input required name="new_offset" defaultValue={word.offset || "EP"} placeholder="EP+1" /></label></>}
      {Number(group.type) === 2 && <label>适用季<select name="season" defaultValue={word.season}><option value={-1}>全部季</option>
        {Array.from({ length: Math.min(Math.max(Number(group.seasons), word.season) + 1, 10001) }, (_, i) => <option key={i} value={i}>第 {i} 季</option>)}</select></label>}
      <label>备注<input name="new_help" defaultValue={word.help} /></label>
      {kind <= 2 && <label><input type="checkbox" name="regex" defaultChecked={!!word.regex} /> 正则匹配</label>}
      <label><input type="checkbox" name="enabled" defaultChecked={!!word.enabled} /> 启用</label>
    </div><button>保存识别词</button> <button type="button" onClick={onClose}>取消</button>
  </form>;
}

export function CustomWordsPage({ token, admin, onSessionExpired }: Props) {
  const [groups, setGroups] = useState<Group[]>([]);
  const [gid, setGid] = useState("-1");
  const [selected, setSelected] = useState<string[]>([]);
  const [draft, setDraft] = useState<Word>();
  const [busy, setBusy] = useState(true);
  const [notice, setNotice] = useState("");
  const [reload, setReload] = useState(0);
  const [share, setShare] = useState("");
  const [preview, setPreview] = useState<Reply>();
  const [importIDs, setImportIDs] = useState<string[]>([]);
  const group = groups.find(item => String(item.id) === gid) ?? groups[0];
  useEffect(() => {
    let live = true;
    setBusy(true);
    call(token, "get_customwords").then(reply => {
      if (live) setGroups(reply.result ?? []);
    }).catch(error => {
      if (live && error instanceof ApiError && error.code === 401) onSessionExpired();
      else if (live) setNotice(error instanceof Error ? error.message : "无法读取识别词");
    }).finally(() => { if (live) setBusy(false); });
    return () => { live = false; };
  }, [token, reload, onSessionExpired]);

  async function run(cmd: string, data: object, message: string, after?: (reply: Reply) => void) {
    setBusy(true); setNotice("");
    try {
      const reply = await call(token, cmd, data);
      setNotice(message);
      if (after) after(reply);
      else { setDraft(undefined); setSelected([]); setReload(n => n + 1); }
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "操作失败");
    } finally { setBusy(false); }
  }
  function editShare(value: string) { setShare(value); setPreview(undefined); setImportIDs([]); }
  return <section className="filter-settings" aria-label="自定义识别词">
    <h1>自定义识别词</h1>{notice && <p role="status">{notice}</p>}{busy && <p role="status">正在读取或保存…</p>}
    {!busy && !groups.length && <button onClick={() => setReload(n => n + 1)}>重新读取</button>}
    <fieldset disabled={busy}>
      <section className="service-card"><h2>识别词组</h2>
        {group && <label>当前词组 <select value={group.id} onChange={e => { setGid(e.target.value); setDraft(undefined); }}>
          {groups.map(g => <option key={g.id} value={g.id}>{g.name}（{g.words.length}）</option>)}</select></label>}
        {group?.link && <a href={group.link} target="_blank" rel="noreferrer"> 查看 TMDB 条目</a>}
        {admin && <form className="service-toolbar" onSubmit={e => { e.preventDefault(); void run("add_custom_word_group", Object.fromEntries(new FormData(e.currentTarget)), "词组已添加"); }}>
          <label>媒体类型<select name="tmdb_type"><option value="movie">电影</option><option value="tv">剧集</option></select></label>
          <label>TMDB 编号<input name="tmdb_id" type="number" min="1" required /></label><button>添加词组</button>
        </form>}
        {admin && group && Number(group.id) > 0 && <button onClick={() => {
          if (window.confirm("删除“" + group.name + "”及其中的所有识别词？")) void run("delete_custom_word_group", { gid: group.id }, "词组已删除");
        }}>删除当前词组</button>}
      </section>
      {group && <section className="service-card"><h2>{group.name}</h2>
        {group.words.length > 0 ? <ul>{group.words.map(w => { const key = group.id + "_" + w.id; return <li key={key}>
          <label><input type="checkbox" checked={selected.includes(key)} onChange={() => setSelected(toggle(selected, key))} /> {describe(w)}</label>
          <span> · {types[w.type]} · {w.enabled ? "已启用" : "已停用"} {w.help}</span> {admin && <button onClick={() => setDraft(w)}>编辑</button>}
        </li>; })}</ul> : <p>本组还没有识别词。</p>}
        {admin && <><div className="service-toolbar"><button onClick={() => setDraft({ ...blank })}>新增识别词</button>
          {["enable", "disable"].map(flag => {
            const verb = flag === "enable" ? "启用" : "停用";
            const scope = selected.length ? "所选 " + selected.length + " 条" : "全部词组的识别词";
            return <button key={flag} onClick={() => {
              if (selected.length || window.confirm(verb + scope + "？")) void run("check_custom_words", { ids_info: selected, flag }, "识别词状态已更新");
            }}>{verb}{scope}</button>;
          })}
          <button onClick={() => {
            const scope = selected.length ? "所选的 " + selected.length + " 条识别词" : "全部词组中的所有识别词";
            if (window.confirm("删除" + scope + "？")) void run("delete_custom_words", { ids_info: selected }, "识别词已删除");
          }}>{selected.length ? "删除所选" : "删除全部识别词"}</button>
        </div>{draft && <WordEditor key={group.id + "_" + draft.id} group={group} word={draft} onSave={fields => void run("add_or_edit_custom_word", fields, "识别词已保存")} onClose={() => setDraft(undefined)} />}</>}
      </section>}
      <section className="service-card"><h2>分享识别词</h2>
        <form onSubmit={e => { e.preventDefault(); const note = new FormData(e.currentTarget).get("note"); void run("export_custom_words", { ids_info: selected.join("@"), note }, "分享码已生成", reply => editShare(reply.string ?? "")); }}>
          <label>分享备注<input name="note" /></label><button>{selected.length ? "导出所选识别词" : "导出全部识别词"}</button>
        </form><label>分享码<textarea value={share} onChange={e => editShare(e.target.value)} /></label>
        <button disabled={!share} onClick={() => void run("analyse_import_custom_words_code", { import_code: share }, "分享码已读取", reply => { setPreview(reply); setImportIDs([]); })}>预览分享码</button>
        {preview && <div>{preview.note_string && <p>{preview.note_string}</p>}{preview.groups?.map(g => <section key={g.id}><h3>{g.name}</h3>
          {Object.values(g.words ?? {}).map(w => { const key = g.id + "_" + w.id; return <label key={key}>{admin && <input type="checkbox" checked={importIDs.includes(key)} onChange={() => setImportIDs(toggle(importIDs, key))} />} {describe(w)} </label>; })}
        </section>)}{admin && <button disabled={!importIDs.length} onClick={() => void run("import_custom_words", { import_code: share, ids_info: importIDs }, "所选识别词已导入", () => { editShare(""); setSelected([]); setDraft(undefined); setReload(n => n + 1); })}>导入所选识别词</button>}</div>}
      </section>
    </fieldset>
  </section>;
}
