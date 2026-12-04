import { useEffect, useState, type FormEvent } from "react";
import { ApiError } from "../api/client";

type Mode = "name" | "rule";
type Props = { token: string; onSessionExpired: () => void };
type Group = { id: number; name: string };
type Reply = {
  code: number;
  message?: string;
  data?: Record<string, unknown>;
  flag?: boolean;
  order?: number;
};

const recognitionFields = {
  title: "媒体标题", name: "解析名称", year: "年份", type: "类型", season_episode: "季集",
  part: "分段", tmdbid: "TMDB ID", category: "分类", restype: "来源", pix: "分辨率",
  effect: "特效", video_codec: "视频编码", audio_codec: "音频编码", team: "发布组",
  customization: "制作信息", org_string: "原始标题", rev_string: "处理后标题",
  ignored_words: "忽略词", replaced_words: "替换词", offset_words: "偏移词",
};

function diagnosticValue(value: unknown) {
  if (typeof value === "string" || typeof value === "number") return String(value);
  return Array.isArray(value) ? value.filter(item => typeof item === "string").join("、") : "";
}

async function readDiagnostic(path: string, token: string, body?: URLSearchParams): Promise<Reply> {
  const response = await fetch("/api/v1/service/" + path, {
    method: body ? "POST" : "GET", headers: { Authorization: token }, body,
  });
  if (response.status === 401) throw new ApiError("登录已过期", 401);
  const result: Reply = await response.json();
  if (!response.ok || result.code !== 0) throw new Error(result.message || "诊断请求失败");
  return result;
}

function DiagnosticForm({ mode, token, onSessionExpired }: Props & { mode: Mode }) {
  const [groups, setGroups] = useState<Group[]>([]);
  const [groupError, setGroupError] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<Reply>();
  useEffect(() => {
    if (mode !== "rule") return;
    let active = true;
    void readDiagnostic("rule/groups", token).then(reply => {
      if (!active) return;
      const rows = reply.data?.ruleGroups;
      if (!Array.isArray(rows)) throw new Error("规则组响应无效");
      setGroups(rows);
    }).catch(error => {
      if (!active) return;
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setGroupError("读取已配置的规则组失败");
    });
    return () => { active = false; };
  }, [mode, token, onSessionExpired]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const params = new URLSearchParams();
    new FormData(event.currentTarget).forEach((value, key) => params.set(key, String(value)));
    setBusy(true);
    setError("");
    setResult(undefined);
    try {
      const reply = await readDiagnostic(mode + "/test", token, params);
      if (mode === "rule" ? typeof reply.flag !== "boolean" || typeof reply.order !== "number"
                          : typeof reply.data?.name !== "string") throw new Error("诊断结果不完整");
      setResult(reply);
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setError(error instanceof Error ? error.message : "诊断请求失败");
    } finally {
      setBusy(false);
    }
  }

  return <form onSubmit={submit} onChange={() => { setResult(undefined); setError(""); }}>
    <fieldset disabled={busy} className="diagnostic-fields">
      <label>{mode === "name" ? "媒体名称" : "资源标题"}<input name={mode === "name" ? "name" : "title"} required maxLength={65536} /></label>
      <label>副标题<input name="subtitle" maxLength={65536} /></label>
      {mode === "rule" && <>
        <label>资源大小（GiB）<input type="number" name="size" min="0" max="1000000000" step="any" /></label>
        <label>过滤规则组<select name="rulegroup" defaultValue="0">
          <option value="0">默认规则组</option><option value="-1">不过滤</option>
          {groups.map(group => <option key={group.id} value={group.id}>{group.name}</option>)}
        </select></label>
        {groupError && <p role="alert">{groupError}</p>}
      </>}
      <button type="submit" className="secondary-button">{busy ? "测试中…" : mode === "name" ? "识别名称" : "测试规则"}</button>
    </fieldset>
    {error && <p role="alert">{error}</p>}
    {result && <div role="status">{mode === "rule"
      ? <p>{result.flag ? `匹配（优先级 ${result.order}）` : "未匹配"}</p>
      : result.data?.name === "无法识别" && !result.data?.title ? <p>无法识别</p>
      : <dl>{Object.entries(recognitionFields).map(([key, label]) => {
          const value = diagnosticValue(result.data?.[key]);
          return value && <div key={key}><dt>{label}</dt><dd>{value}</dd></div>;
        })}</dl>}</div>}
  </form>;
}

export function ServiceDiagnostics(props: Props) {
  const [mode, setMode] = useState<Mode>("name");
  return <section className="service-card service-diagnostics" aria-label="名称与规则测试">
    <h2>名称与规则测试</h2>
    <label>测试项目<select value={mode} onChange={event => setMode(event.target.value as Mode)}>
      <option value="name">名称识别</option><option value="rule">过滤规则测试</option>
    </select></label>
    <DiagnosticForm key={mode} mode={mode} {...props} />
  </section>;
}
