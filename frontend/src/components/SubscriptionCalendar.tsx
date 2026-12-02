import { useEffect, useState } from "react";
import { mediaDetailPath } from "../utils/mediaDetail";

type Release = { id: string; type: string; title: string; start: string | null; image?: string; vote_average: string | number | null };
type Props = { token: string; onNavigate: (path: string) => void; onSessionExpired: () => void };
type View = "week" | "month" | "list";

function dayKey(date: Date) {
  return [date.getFullYear(), String(date.getMonth()+1).padStart(2,"0"), String(date.getDate()).padStart(2,"0")].join("-");
}
function addDays(date: Date, days: number) {
  return new Date(date.getFullYear(),date.getMonth(),date.getDate()+days);
}
export function SubscriptionCalendar({ token, onNavigate, onSessionExpired }: Props) {
  const [anchor, setAnchor] = useState(() => new Date());
  const [view, setView] = useState<View>("week");
  const [version, setVersion] = useState(0);
  const [data, setData] = useState<{ events: Release[]; unavailable: number }>();
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    setData(undefined); setError("");
    async function load() {
      try {
        const response = await fetch("/do", { method:"POST", headers:{ Authorization:token, "Content-Type":"application/json" },
          body:JSON.stringify({ cmd:"get_ical_events", data:{posters:true} }), signal:controller.signal });
        if (response.status === 401) { onSessionExpired(); return; }
        if (!response.ok) throw Error("无法读取订阅日历");
        const result = await response.json();
        if (result.code !== 0 || !Array.isArray(result.result)) throw Error("无法读取订阅日历");
        if (!controller.signal.aborted) setData({events:result.result, unavailable:result.unavailable ?? 0});
      } catch (e) { if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "无法读取订阅日历"); }
    }
    void load(); return () => controller.abort();
  }, [token, version, onSessionExpired]);

  const monthStart = new Date(anchor.getFullYear(),anchor.getMonth(),1);
  const monthEnd = new Date(anchor.getFullYear(),anchor.getMonth()+1,0);
  const first = view === "week" ? anchor : monthStart;
  const start = addDays(first,-((first.getDay()+6)%7));
  const count = view === "week" ? 7 : Math.ceil((((monthStart.getDay()+6)%7)+monthEnd.getDate())/7)*7;
  const days = Array.from({length:count},(_,i)=> addDays(start,i));
  const events = new Map<string,Release[]>();
  for (const item of data?.events ?? []) {
    if (item.start) { const list = events.get(item.start) ?? []; list.push(item); events.set(item.start,list); }
  }
  function move(offset:number) {
    setAnchor(view === "week" ? addDays(anchor,offset*7) : new Date(anchor.getFullYear(),anchor.getMonth()+offset,1));
  }
  const shown = view === "list" ? days.filter(d=>d.getMonth()===anchor.getMonth() && events.has(dayKey(d))) : days;
  return <section className="subscription-calendar" aria-label="订阅日历">
    <header><h1>订阅日历</h1><button type="button" onClick={()=>setVersion(v=>v+1)}>刷新</button></header>
    <div className="subscription-toolbar"><div className="segmented">
      {([["week","周"],["month","月"],["list","月列表"]] as const).map(([key,label])=><button key={key} aria-pressed={view===key} onClick={()=>setView(key)}>{label}</button>)}
    </div><div className="segmented"><button onClick={()=>move(-1)}>{view==="week"?"上周":"上月"}</button>
      <button onClick={()=>setAnchor(new Date())}>今天</button><button onClick={()=>move(1)}>{view==="week"?"下周":"下月"}</button></div></div>
    <h2>{view==="week" ? dayKey(start)+" 至 "+dayKey(days[6]) : anchor.getFullYear()+"年"+(anchor.getMonth()+1)+"月"}</h2>
    {error && <p role="alert">{error}</p>}{!error && !data && <p role="status">正在读取上映日期…</p>}
    {!!data?.unavailable && <p role="status">{data.unavailable} 项订阅暂未取得上映信息。</p>}
    {data && <div className={view==="list"?"release-list":"release-grid"}>{shown.map(d=>{
      const day=dayKey(d);
      return <section key={day} aria-label={day}><time dateTime={day}>{d.toLocaleDateString("zh-CN",{month:"numeric",day:"numeric",weekday:"short"})}</time>
        {(events.get(day)??[]).map((item,index)=>{
          const path=mediaDetailPath(item.type,String(item.id));
          return <article key={index}>{item.image && <img src={item.image} alt="" loading="lazy" width={40} height={58} />}{path ? <button className="text-button" onClick={()=>onNavigate(path)}>{item.title}</button> : item.title}
            <small>{item.type} · 评分 {item.vote_average ?? "无"}</small></article>;
        })}</section>;
    })}{!shown.length && <p>本月暂无上映安排。</p>}</div>}
  </section>;
}
