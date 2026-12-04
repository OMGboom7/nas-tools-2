import { useEffect, useState, type FormEvent } from "react";
import { ApiError, getSubscriptionOptions, type SubscriptionOptions } from "../api/client";

type Parser = { id: number; name: string; type: string; format: string; params: string };
type Task = {
  id: number;
  name: string;
  state: boolean;
  interval: string;
  uses: string;
  uses_text: string;
  address: string[];
  parser: (string | number)[];
  proxy: boolean;
  include: string;
  exclude: string;
  filter: string;
  save_path: string;
  download_setting: number | string;
  recognization: string;
  over_edition: number;
  sites: { rss_sites?: string[]; search_sites?: string[] };
  filter_args: { restype?: string; pix?: string; team?: string };
};
type History = { title: string; downloader: string; date: string };
type Reply<T, D> = { code: number; detail?: T; data?: D; msg?: string; message?: string };
type Props = { token: string; admin: boolean; canDownload: boolean; parsersPage: boolean; onNavigate: (path: string) => void; onSessionExpired: () => void };

async function command<T, D = History[]>(token: string, cmd: string, data: object = {}): Promise<Reply<T, D>> {
  const response = await fetch("/do", {
    method: "POST",
    headers: { Authorization: token, "Content-Type": "application/json" },
    body: JSON.stringify({ cmd, data }),
  });
  const reply: Reply<T, D> = await response.json();
  if (response.ok && cmd === "list_rss_history" && reply.code === 1 && reply.msg === "无下载记录") return { code: 0 };
  if (response.ok && cmd === "list_rss_articles" && reply.code === 1 && reply.msg === "未获取到报文")
    return { code: 0 };
  if (!response.ok || reply.code !== 0)
    throw new ApiError(reply.msg || reply.message || "RSS 操作失败", response.status);
  return reply;
}

type Article = {
  title: string;
  enclosure: string;
  year: string;
  date: string;
  size: string;
  description: string;
  address_index: number;
  finish_flag: boolean;
};
type RunResult = { downloaded: number; subscribed: number; skipped: number; uncertain: number };
type Recognition = { name?: string; title?: string; match_flag?: boolean; exist_flag?: boolean };

function ArticlePreview({
  canDownload,
  token,
  task,
  onSessionExpired,
}: {
  token: string;
  task: Task;
  canDownload: boolean;
  onSessionExpired: () => void;
}) {
  const [rows, setRows] = useState<Article[]>([]);
  const [busy, setBusy] = useState(true);
  const [notice, setNotice] = useState("");
  const [selected, setSelected] = useState<number[]>([]);
  const [matches, setMatches] = useState<Record<number, Recognition>>({});
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    let live = true;
    setBusy(true);
    setNotice("");
    setSelected([]);
    setMatches({});
    setRows([]);
    command<never, Article[]>(token, "list_rss_articles", { id: task.id })
      .then((reply) => {
        if (live) setRows(reply.data || []);
      })
      .catch((error) => {
        if (!live) return;
        if (error instanceof ApiError && error.code === 401) onSessionExpired();
        else setNotice(error.message);
      })
      .finally(() => {
        if (live) setBusy(false);
      });
    return () => {
      live = false;
    };
  }, [token, task.id, revision, onSessionExpired]);
  async function act(action: "test" | "mark" | "unmark" | "download", index?: number) {
    setBusy(true);
    setNotice("");
    try {
      if (action === "test" && index !== undefined) {
        const reply = await command<never, Recognition>(token, "rss_article_test", {
          taskid: task.id,
          title: rows[index].title,
        });
        if (reply.data) setMatches({ ...matches, [index]: reply.data });
      } else {
        const articles = (index === undefined ? selected : [index]).map((i) => ({
          title: rows[i].title,
          enclosure: rows[i].enclosure,
          year: rows[i].year,
        }));
        if (action === "download") {
          await command(token, "rss_articles_download", { taskid: task.id, articles });
        } else {
          await command(token, "rss_articles_check", {
            taskid: task.id,
            articles,
            flag: action === "mark" ? "set_finished" : "set_unfinish",
          });
        }
        setRevision((current) => current + 1);
      }
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "报文操作失败");
    } finally {
      setBusy(false);
    }
  }
  return (
    <fieldset disabled={busy} aria-busy={busy}>
      <legend>{task.name}的报文</legend>
      <button onClick={() => setRevision((current) => current + 1)}>刷新报文</button>{" "}
      <button disabled={!selected.length} onClick={() => void act("mark")}>
        标记为已处理
      </button>{" "}
      <button disabled={!selected.length} onClick={() => void act("unmark")}>
        标记为未处理
      </button>
      {canDownload && task.uses === "D" && (
        <button disabled={!selected.length} onClick={() => void act("download")}>
          下载所选报文
        </button>
      )}
      {busy && <p role="status">正在读取或处理报文…</p>}
      {notice && <p role="alert">{notice}</p>}
      {!busy && !notice && !rows.length && <p>未获取到报文</p>}
      {rows.map((row, i) => {
        const result = matches[i];
        return (
          <article className="service-card" key={i}>
            <label>
              <input
                type="checkbox"
                checked={selected.includes(i)}
                onChange={(e) => setSelected(e.target.checked ? [...selected, i] : selected.filter((id) => id !== i))}
              />{" "}
              {row.title}
            </label>
            <p>
              {[
                row.finish_flag ? "已处理" : "未处理",
                task.address.length > 1 && "订阅源 " + row.address_index,
                row.date,
                row.size,
              ]
                .filter(Boolean)
                .join(" · ")}
            </p>
            {row.description && (
              <details>
                <summary>报文描述</summary>
                {row.description}
              </details>
            )}
            <button onClick={() => void act("test", i)}>识别测试</button>
            {canDownload && task.uses === "D" && <button disabled={!row.enclosure || row.finish_flag} onClick={() => void act("download", i)}>下载此条</button>}
            {result && (
              <p role="status">
                {[
                  result.title || result.name,
                  typeof result.match_flag === "boolean" && (result.match_flag ? "匹配规则" : "未匹配规则"),
                  typeof result.exist_flag === "boolean" && (result.exist_flag ? "媒体库已存在" : "媒体库缺失"),
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </p>
            )}
          </article>
        );
      })}
    </fieldset>
  );
}

type EditorProps = { busy: boolean; cancel: () => void; save: (data: object) => Promise<void> };

function ParserEditor({ item, busy, save, cancel }: EditorProps & { item?: Parser }) {
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    void save({ ...Object.fromEntries(new FormData(e.currentTarget)), id: item?.id });
  }
  return (
    <form className="service-card" onSubmit={submit}>
      <h2>{item ? "编辑解析器" : "新建解析器"}</h2>
      <div className="editor-grid">
        <label>
          名称
          <input autoFocus required name="name" defaultValue={item?.name} />
        </label>
        <label>
          类型
          <select name="type" defaultValue={item?.type || "XML"}>
            <option>XML</option>
            <option>JSON</option>
          </select>
        </label>
        <label>
          解析格式
          <textarea required name="format" rows={8} defaultValue={item?.format} />
        </label>
        <label>
          附加参数
          <input name="params" defaultValue={item?.params} />
        </label>
      </div>
      <button disabled={busy}>保存解析器</button>{" "}
      <button type="button" onClick={cancel}>
        取消
      </button>
    </form>
  );
}

function TaskEditor({
  item,
  parsers,
  options,
  busy,
  save,
  cancel,
}: EditorProps & { item?: Task; parsers: Parser[]; options?: SubscriptionOptions }) {
  const [uses, setUses] = useState(item?.uses || "D");
  const [sources, setSources] = useState(
    () =>
      item?.address.map((address, i) => ({ address, parser: String(item.parser[i] ?? "") })) ?? [
        { address: "", parser: "" },
      ],
  );
  const [rssSites, setRssSites] = useState(item?.sites?.rss_sites || []);
  const [searchSites, setSearchSites] = useState(item?.sites?.search_sites || []);
  function submit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const fields = new FormData(e.currentTarget);
    const address_parser: Record<string, string> = {};
    sources.forEach((source, i) => {
      address_parser["address_" + i] = source.address;
      address_parser["parser_" + i] = source.parser;
    });
    void save({
      ...Object.fromEntries(fields),
      id: item?.id,
      address_parser,
      uses,
      proxy: fields.has("proxy"),
      state: fields.has("state"),
      over_edition: fields.has("over_edition") ? "1" : "0",
      sites: { rss_sites: rssSites, search_sites: searchSites },
    });
  }
  function sitePicker(label: string, saved: string[], change: (values: string[]) => void, available: string[]) {
    return (
      <label>
        {label}（留空使用全部）
        <select multiple value={saved} onChange={(e) => change(Array.from(e.target.selectedOptions, (o) => o.value))}>
          {Array.from(new Set([...available, ...saved])).map((name) => (
            <option key={name}>{name}</option>
          ))}
        </select>
      </label>
    );
  }
  function choice(name: string, label: string, value: string, list: { value: string; label: string }[] = []) {
    return (
      <label>
        {label}
        <select name={name} defaultValue={value}>
          <option value="">默认</option>
          {value && !list.some((row) => row.value === value) && <option value={value}>{value}</option>}
          {list
            .filter((row) => row.value !== "")
            .map((row) => (
              <option key={row.value} value={row.value}>
                {row.label}
              </option>
            ))}
        </select>
      </label>
    );
  }
  return (
    <form className="service-card" onSubmit={submit}>
      <h2>{item ? "编辑任务" : "新建任务"}</h2>
      <div className="editor-grid">
        <label>
          任务名称
          <input name="name" required autoFocus defaultValue={item?.name} />
        </label>
        <label>
          执行周期（分钟或五段 cron）
          <input required name="interval" defaultValue={item?.interval || "60"} />
        </label>
        <label>
          用途
          <select value={uses} onChange={(e) => setUses(e.target.value)}>
            <option value="D">下载</option>
            <option value="R">订阅</option>
          </select>
        </label>
        <label>
          <input type="checkbox" name="state" defaultChecked={item?.state} />
          启用任务
        </label>
        <label>
          <input type="checkbox" name="proxy" defaultChecked={item?.proxy} />
          使用代理
        </label>
      </div>
      <fieldset>
        <legend>订阅源</legend>
        {sources.map((source, i) => (
          <div key={i} className="editor-grid">
            <label>
              RSS 地址
              <input
                required
                value={source.address}
                onChange={(e) => setSources(sources.map((x, j) => (i === j ? { ...x, address: e.target.value } : x)))}
              />
            </label>
            <label>
              解析器
              <select
                required
                value={source.parser}
                onChange={(e) => setSources(sources.map((x, j) => (i === j ? { ...x, parser: e.target.value } : x)))}
              >
                <option value="">选择解析器</option>
                {source.parser && !parsers.some((p) => String(p.id) === source.parser) && (
                  <option value={source.parser}>原解析器 {source.parser}</option>
                )}
                {parsers.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                  </option>
                ))}
              </select>
            </label>
            <button
              type="button"
              disabled={sources.length === 1}
              onClick={() => setSources(sources.filter((_, j) => i !== j))}
            >
              移除订阅源
            </button>
          </div>
        ))}
        <button
          type="button"
          disabled={sources.length >= 100}
          onClick={() => setSources([...sources, { address: "", parser: "" }])}
        >
          添加订阅源
        </button>
      </fieldset>
      <div className="editor-grid">
        <label>
          包含词
          <input name="include" defaultValue={item?.include} />
        </label>
        <label>
          排除词
          <input name="exclude" defaultValue={item?.exclude} />
        </label>
        {choice("rule", "筛选规则", String(item?.filter || ""), options?.filterRules)}
        {choice("download_setting", "下载设置", String(item?.download_setting || ""), options?.downloadSettings)}
        <label>
          保存路径
          <input name="save_path" list="rss-save-paths" defaultValue={item?.save_path} />
          <datalist id="rss-save-paths">
            {options?.savePaths.map((p) => (
              <option key={p} value={p} />
            ))}
          </datalist>
        </label>
        {uses === "D" ? (
          <label>
            媒体识别
            <select name="recognization" defaultValue={item?.recognization || "Y"}>
              <option value="Y">启用</option>
              <option value="N">停用</option>
            </select>
          </label>
        ) : (
          <>
            <label>
              <input name="over_edition" type="checkbox" defaultChecked={!!item?.over_edition} />
              洗版
            </label>
            {sitePicker("订阅站点", rssSites, setRssSites, options?.rssSites.map((x) => x.label) || [])}
            {sitePicker("搜索站点", searchSites, setSearchSites, options?.searchSites.map((x) => x.label) || [])}
            <label>
              质量
              <input name="restype" defaultValue={item?.filter_args?.restype} />
            </label>
            <label>
              分辨率
              <input name="pix" defaultValue={item?.filter_args?.pix} />
            </label>
            <label>
              制作组
              <input name="team" defaultValue={item?.filter_args?.team} />
            </label>
          </>
        )}
      </div>
      <button disabled={busy}>保存任务</button>{" "}
      <button type="button" onClick={cancel}>
        取消
      </button>
    </form>
  );
}

export function CustomRssPage({ token, admin, canDownload, parsersPage, onNavigate, onSessionExpired }: Props) {
  const [tasks, setTasks] = useState<Task[]>([]),
    [parsers, setParsers] = useState<Parser[]>([]),
    [options, setOptions] = useState<SubscriptionOptions>();
  const [preview, setPreview] = useState<number>();
  const [selected, setSelected] = useState<number[]>([]),
    [editing, setEditing] = useState<number>(),
    [history, setHistory] = useState<{ name: string; rows: History[] }>();
  const [busy, setBusy] = useState(true),
    [notice, setNotice] = useState(""),
    [revision, setRevision] = useState(0);
  useEffect(() => {
    let live = true;
    setBusy(true);
    const tasksReply = parsersPage
      ? Promise.resolve({ detail: [] as Task[] })
      : command<Task[]>(token, "get_userrss_task");
    Promise.all([tasksReply, command<Parser[]>(token, "get_rssparser")])
      .then(([t, p]) => {
        if (live) {
          setTasks(t.detail || []);
          setParsers(p.detail || []);
        }
      })
      .catch((e) => {
        if (live) {
          if (e instanceof ApiError && e.code === 401) onSessionExpired();
          else setNotice(e.message);
        }
      })
      .finally(() => {
        if (live) setBusy(false);
      });
    return () => {
      live = false;
    };
  }, [token, parsersPage, revision, onSessionExpired]);
  useEffect(() => {
    if (editing === undefined || parsersPage) return;
    let live = true;
    getSubscriptionOptions(token)
      .then((data) => {
        if (live) setOptions(data);
      })
      .catch((e) => {
        if (live) {
          if (e instanceof ApiError && e.code === 401) onSessionExpired();
          else setNotice("当前无法加载站点和下载设置");
        }
      });
    return () => {
      live = false;
    };
  }, [editing, parsersPage, token, onSessionExpired]);
  async function run(cmd: string, data: object, message: string, historyName?: string) {
    setBusy(true);
    setNotice("");
    try {
      const reply = await command(token, cmd, data);
      if (historyName !== undefined) setHistory({ name: historyName, rows: reply.data || [] });
      else {
        setNotice(message);
        setEditing(undefined);
        setHistory(undefined);
        setSelected([]);
        setRevision((x) => x + 1);
      }
    } catch (e) {
      if (e instanceof ApiError && e.code === 401) onSessionExpired();
      else setNotice(e instanceof Error ? e.message : "操作失败");
    } finally {
      setBusy(false);
    }
  }
  async function executeTask(id: number) {
    setBusy(true);
    setNotice("");
    try {
      const reply = await command<never, RunResult>(token, "run_userrss", { id });
      const result = reply.data;
      setNotice(result ? `任务已执行，提交下载 ${result.downloaded} 条，新增订阅 ${result.subscribed} 条，跳过 ${result.skipped} 条` : "任务已执行");
      setPreview(undefined);
      setRevision(current => current + 1);
    } catch (error) {
      if (error instanceof ApiError && error.code === 401) onSessionExpired();
      else setNotice(error instanceof Error ? error.message : "任务执行失败");
    } finally {
      setBusy(false);
    }
  }
  function batch(enable: boolean) {
    if (!selected.length && !window.confirm("确定" + (enable ? "启用" : "停用") + "全部自定义订阅任务？")) return;
    void run("check_userrss_task", { ids: selected, flag: enable ? "enable" : "disable" }, "任务状态已更新");
  }
  const items = parsersPage ? parsers : tasks;
  return (
    <section className="filter-settings">
      <h1>{parsersPage ? "RSS 解析器" : "自定义订阅"}</h1>
      <button onClick={() => onNavigate(parsersPage ? "/user_rss" : "/rss_parser")}>
        {parsersPage ? "返回自定义订阅" : "管理解析器"}
      </button>
      <button
        disabled={busy}
        onClick={() => {
          setEditing(0);
          setHistory(undefined);
        }}
      >
        {parsersPage ? "新建解析器" : "新建任务"}
      </button>
      {notice && <p role="status">{notice}</p>}
      {busy && <p role="status">正在读取或保存…</p>}
      {editing !== undefined &&
        (parsersPage ? (
          <ParserEditor
            key={editing}
            item={parsers.find((p) => p.id === editing)}
            busy={busy}
            cancel={() => setEditing(undefined)}
            save={(data) => run("update_rssparser", data, "解析器已保存")}
          />
        ) : (
          <TaskEditor
            key={editing}
            item={tasks.find((t) => t.id === editing)}
            parsers={parsers}
            options={options}
            busy={busy}
            cancel={() => setEditing(undefined)}
            save={(data) => run("update_userrss_task", data, "任务已保存")}
          />
        ))}
      <fieldset disabled={busy}>
        {!parsersPage && tasks.length > 0 && (
          <>
            <button onClick={() => batch(true)}>{selected.length ? "启用所选" : "启用全部"}</button>{" "}
            <button onClick={() => batch(false)}>{selected.length ? "停用所选" : "停用全部"}</button>
          </>
        )}
        {items.map((item) => (
          <article className="service-card" key={item.id}>
            <h2>{item.name}</h2>
            {"state" in item ? (
              <>
                <p>
                  {item.uses_text} · {item.state ? "已启用" : "已停用"} · {item.interval}
                </p>
                <label>
                  <input
                    type="checkbox"
                    checked={selected.includes(item.id)}
                    onChange={(e) =>
                      setSelected(e.target.checked ? [...selected, item.id] : selected.filter((id) => id !== item.id))
                    }
                  />
                  选择 {item.name}
                </label>
                <button
                  aria-expanded={preview === item.id}
                  onClick={() => setPreview(preview === item.id ? undefined : item.id)}
                >
                  {preview === item.id ? "收起报文" : "预览报文"}
                </button>
                {preview === item.id && (
                  <ArticlePreview token={token} task={item} canDownload={canDownload} onSessionExpired={onSessionExpired} />
                )}
                {admin && <button onClick={() => void executeTask(item.id)}>立即运行</button>}
                <button onClick={() => void run("list_rss_history", { id: item.id }, "", item.name)}>下载记录</button>
              </>
            ) : (
              <p>{item.type}</p>
            )}
            <button onClick={() => setEditing(item.id)}>编辑</button>{" "}
            <button
              onClick={() => {
                if (window.confirm("确定删除“" + item.name + "”？"))
                  void run(parsersPage ? "delete_rssparser" : "delete_userrss_task", { id: item.id }, "已删除");
              }}
            >
              删除
            </button>
          </article>
        ))}
      </fieldset>
      {!busy && !items.length && <p>{parsersPage ? "还没有解析器" : "还没有自定义订阅任务"}</p>}
      {history && (
        <section className="service-card">
          <h2>{history.name}的下载记录</h2>
          {history.rows.length ? (
            <ul>
              {history.rows.map((r, i) => (
                <li key={i}>
                  {r.title} · {r.downloader} · {r.date}
                </li>
              ))}
            </ul>
          ) : (
            <p>无下载记录</p>
          )}
        </section>
      )}
    </section>
  );
}
