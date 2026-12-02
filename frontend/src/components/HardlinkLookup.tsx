import { useEffect, useRef, useState, type FormEvent } from "react";

type Mode = "file" | "directory" | "search";
type Link = {file: string; filename: string; filepath: string};
type Result = {label: string; paths: string[]; note?: string};

export function HardlinkLookup({ token, onSessionExpired }: {token: string; onSessionExpired: () => void}) {
  const [mode,setMode] = useState<Mode>("file");
  const [path,setPath] = useState("");
  const [directory,setDirectory] = useState("");
  const [results,setResults] = useState<Result[]>();
  const [error,setError] = useState("");
  const [busy,setBusy] = useState(false);
  const active = useRef<AbortController | null>(null);
  useEffect(()=>()=>active.current?.abort(),[]);

  function reset() {
    active.current?.abort(); active.current=null;
    setResults(undefined); setError(""); setBusy(false);
  }
  async function lookup(event:FormEvent) {
    event.preventDefault(); reset();
    const controller=new AbortController(); active.current=controller; setBusy(true);
    const files=path.split(/\r?\n/).filter(Boolean);
    const cmd={file:"get_filehardlinks",directory:"get_dirhardlink",search:"find_hardlinks"}[mode];
    const data=mode==="file"?{filepath:path}:mode==="directory"?{dirpath:path}:{files,dir:directory,byPath:true};
    try {
      const response=await fetch("/do",{method:"POST",headers:{Authorization:token,"Content-Type":"application/json"},body:JSON.stringify({cmd,data}),signal:controller.signal});
      if (controller.signal.aborted) return;
      if(response.status===401){onSessionExpired();return;}
      if(!response.ok) throw Error("硬链接查询失败");
      const reply=await response.json();
      if(controller.signal.aborted)return;
      if(reply.code!==0)throw Error(reply.message || reply.msg || "无法读取文件或目录");
      if(mode==="directory"){
        const row=reply.data;
        setResults([{label:path,paths:typeof row.hardlink==="string"&&row.hardlink?[row.hardlink]:[],note:row.direction?
          (row.direction==="→"?"对应目标根目录":"对应源根目录")+(row.locating?" · 已启用自动定位":""):"未匹配硬链接同步配置"}]);
      }else if(mode==="file"){
        setResults([{label:path,paths:reply.data.hardlinks.map((l:string[])=>l[1]),note:!reply.data.direction?"未匹配硬链接同步配置":undefined}]);
      }else{
        setResults(Object.entries(reply.data as Record<string,Link[]>).map(([label,links])=>({label,paths:links.map(l=>l.file)})));
      }
    }catch(e){if(!controller.signal.aborted)setError(e instanceof Error?e.message:"查询失败");}
    finally{if(active.current===controller){active.current=null;setBusy(false);}}
  }
  return <section className="service-card" aria-label="硬链接查询"><h2>硬链接查询</h2>
    <form onSubmit={lookup} className="brush-editor"><label>查询方式<select value={mode} onChange={e=>{reset();setPath("");setMode(e.target.value as Mode);}}>
      <option value="file">在对应同步目录中查找文件</option><option value="directory">查看目录对应关系</option><option value="search">在指定目录中查找多个文件</option></select></label>
      {mode==="search"?<><label>文件绝对路径（每行一个）<textarea required value={path} onChange={e=>{reset();setPath(e.target.value);}}/></label>
      <label>搜索目录<input required value={directory} onChange={e=>{reset();setDirectory(e.target.value);}}/></label></>:
      <label>{mode==="file"?"文件绝对路径":"目录绝对路径"}<input required value={path} onChange={e=>{reset();setPath(e.target.value);}}/></label>}
      <button className="primary-button" disabled={busy} type="submit">{busy?"正在查询…":"查询"}</button>
      {busy&&<button type="button" onClick={reset}>取消查询</button>}</form>
    {error&&<p role="alert">{error}</p>}
    {results?.map(row=><div key={row.label}><strong>{row.label}</strong>{row.note&&<p>{row.note}</p>}
      {row.paths.length>0?<ul>{row.paths.map(value=><li key={value}>{value}</li>)}</ul>:!row.note&&<p>未找到其他硬链接。</p>}</div>)}
  </section>;
}
