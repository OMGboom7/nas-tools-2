import { ApiError, type LibraryStorage, type OrganizationRoot } from "./client";
import type { RecoveryBrowse, RecoveryDisposal, RecoveryOwner, RecoveryReview } from "./recoveryObjects";

export type MediaRemovalPath = { rootId:string; driver:LibraryStorage; path:string; historyId?:string; role?:"file"|"source"|"library" };
export type MediaRemovalSelection = { historyIds:string[]; flag:""|"del_source"|"del_dest"|"del_all"; paths:MediaRemovalPath[]; includeNfo:boolean; cleanupDirectories:boolean; decision:string; confirmRead:boolean; requestId?:string };
export type MediaRemovalUnit = { ordinal:number; rootId:string; driver:LibraryStorage; path:string; role:"source"|"library"|"file"|"cleanup"; absent:boolean; files:number; directories:number; links:number; bytes:number; sample:string[]; events:{historyId:string;role:"source"|"library";path:string}[]; disposal?:RecoveryDisposal; review?:RecoveryReview };
export type MediaRemoval = { id:string; state:"preview"|"ready"|"running"|"needs_review"|"completed"|"closed"; actor:string;requestId:string; decision:string; created:string; updated:string; reason:string; fingerprint:string; creationFingerprint:string; canContinue:boolean; historyIds:string[]; records:{id:string;title:string;year:string;type:string;mode:string;tmdbId:string;sourcePath:string;sourceFilename:string;destPath:string;destFilename:string}[]; dedupeRows:number; units:MediaRemovalUnit[]; owners:RecoveryOwner[]; mediaSyncReceipt?:string };
export type MediaRemovalStatus = { roots:OrganizationRoot[]; drivers:LibraryStorage[]; removals:MediaRemoval[] };
export type MediaRemovalConsent = { confirm:boolean; confirmHistoryDeletion:boolean; confirmDedupeReset:boolean; confirmPermanentDeletion:boolean; confirmOnlyCopyRisk:boolean; confirmExpandedScope:boolean; confirmOldExecutorsStopped:boolean; confirmCloseRelated:boolean; confirmRemoteExclusive:boolean };
const base="/api/v1/organization/media-removals";
const hash=(v:unknown,n=64):v is string=>typeof v==="string"&&new RegExp(`^[a-f0-9]{${n}}$`).test(v);
const storage=(v:unknown):v is LibraryStorage=>v===""||v==="rclone"||v==="minio";
const integer=(v:unknown):v is number=>Number.isSafeInteger(v)&&Number(v)>=0;
const id=(v:unknown):v is string=>typeof v==="string"&&/^[1-9][0-9]{0,18}$/.test(v)&&BigInt(v)<=9223372036854775807n;
const relative=(v:unknown,dot=false):v is string=>typeof v==="string"&&v.length>0&&v.length<=4096&&!/[\\\0\r\n]/.test(v)&&!v.startsWith("/")&&(dot&&v==="."||v.split("/").every(p=>!!p&&p!=="."&&p!==".."));
const owner=(v:RecoveryOwner):boolean=>!!v&&["organization","library"].includes(v.kind)&&(hash(v.id)||hash(v.id,32))&&hash(v.fingerprint)&&typeof v.related==="boolean"&&typeof v.state==="string";
function unit(v:MediaRemovalUnit,i:number):boolean {
  if(!v||v.ordinal!==i||!v.rootId||!storage(v.driver)||!relative(v.path)||!["source","library","file","cleanup"].includes(v.role)||typeof v.absent!=="boolean"||![v.files,v.directories,v.links,v.bytes].every(integer)||v.files+v.directories+v.links>20000||!Array.isArray(v.sample)||v.sample.length>100||!v.sample.every(p=>relative(p,true))||!Array.isArray(v.events)||!v.events.every(e=>!!e&&id(e.historyId)&&["source","library"].includes(e.role)&&relative(e.path)))return false;
  if(v.absent&&(v.files+v.directories+v.links!==0||v.disposal||v.review))return false;
  if(!v.absent&&v.files+v.directories+v.links===0||v.bytes>1125899906842624)return false;
  if(v.disposal&&(!hash(v.disposal.id)||v.disposal.rootId!==v.rootId||v.disposal.driver!==v.driver||v.disposal.path!==v.path||!integer(v.disposal.total)||v.disposal.total!==v.files+v.directories+v.links||!integer(v.disposal.done)||v.disposal.done>v.disposal.total||!["ready","capturing","deleting","needs_review","returning","returned","completed","closed"].includes(v.disposal.state)))return false;
  if(v.review&&(!v.disposal||v.review.disposal.id!==v.disposal.id||!hash(v.review.fingerprint)||typeof v.review.canContinue!=="boolean"||typeof v.review.canReturn!=="boolean"||v.review.canReturn&&v.driver!==""))return false;
  return true;
}
export function validMediaRemoval(v:MediaRemoval):boolean {
  const linked=v?.mediaSyncReceipt;
  if(linked!==undefined&&!hash(linked))return false;
  const historyLimit=linked?20000:100,unitLimit=linked?20000:1024;
  if(v&&Array.isArray(v.units)){const bytes=v.units.reduce((n,u)=>n+(u?.bytes??NaN),0);if(!Number.isSafeInteger(bytes)||bytes>1125899906842624)return false;}
  return !!v&&hash(v.id)&&hash(v.requestId,32)&&hash(v.creationFingerprint)&&["preview","ready","running","needs_review","completed","closed"].includes(v.state)&&[v.actor,v.decision,v.created,v.updated,v.reason].every(s=>typeof s==="string")&&(v.fingerprint===""||hash(v.fingerprint))&&typeof v.canContinue==="boolean"&&(!v.canContinue||hash(v.fingerprint))&&Array.isArray(v.historyIds)&&v.historyIds.length<=historyLimit&&v.historyIds.every(id)&&new Set(v.historyIds).size===v.historyIds.length&&Array.isArray(v.records)&&v.records.length===v.historyIds.length&&v.records.every((r,i)=>!!r&&r.id===v.historyIds[i]&&[r.title,r.year,r.type,r.mode,r.tmdbId,r.sourcePath,r.sourceFilename,r.destPath,r.destFilename].every(x=>typeof x==="string"))&&integer(v.dedupeRows)&&Array.isArray(v.units)&&v.units.length<=unitLimit&&v.units.every(unit)&&v.units.reduce((n,u)=>n+u.files+u.directories+u.links,0)<=20000&&Array.isArray(v.owners)&&v.owners.every(owner);
}
function selection(s:MediaRemovalSelection):boolean {
  return !!s&&Array.isArray(s.historyIds)&&s.historyIds.length<=100&&s.historyIds.every(id)&&new Set(s.historyIds).size===s.historyIds.length&&["","del_source","del_dest","del_all"].includes(s.flag)&&Array.isArray(s.paths)&&s.paths.length<=1024&&s.paths.every(p=>!!p&&!!p.rootId&&storage(p.driver)&&relative(p.path)&&(p.historyId===undefined||id(p.historyId))&&(p.role===undefined||["source","library","file"].includes(p.role)))&&s.historyIds.length+s.paths.length>0&&typeof s.includeNfo==="boolean"&&typeof s.cleanupDirectories==="boolean"&&s.confirmRead&&!!s.decision.trim()&&s.decision.length<=512;
}
export function mediaRemovalGranted(v:MediaRemoval,c:MediaRemovalConsent):boolean {
  return !!c&&c.confirm&&c.confirmOldExecutorsStopped&&c.confirmCloseRelated&&(!v.historyIds.length||c.confirmHistoryDeletion&&c.confirmDedupeReset)&&(!v.units.length||c.confirmPermanentDeletion&&c.confirmOnlyCopyRisk&&c.confirmExpandedScope)&&(!v.units.some(u=>u.driver!=="")||c.confirmRemoteExclusive);
}
async function request<T>(token:string,path:string,body?:unknown):Promise<T>{
  const r=await fetch(base+path,body===undefined?{headers:{Authorization:token}}:{method:"POST",headers:{Authorization:token,"Content-Type":"application/json"},body:JSON.stringify(body)});
  let v:{code:number;success:boolean;data:T;message?:string};try{v=await r.json();}catch{throw new ApiError("删除回执不完整，请只读刷新，不要重发",r.status||503);}
  if(!r.ok||v.code!==0||!v.success||v.data==null)throw new ApiError(v.message||"删除操作未核实，请只读刷新",r.status===401?401:v.code||r.status||503);return v.data;
}
function receipt(v:MediaRemoval,expected:MediaRemoval):MediaRemoval {if(!validMediaRemoval(v)||v.id!==expected.id||v.creationFingerprint!==expected.creationFingerprint||JSON.stringify(v.historyIds)!==JSON.stringify(expected.historyIds)||v.units.length!==expected.units.length||v.units.some((u,i)=>u.rootId!==expected.units[i].rootId||u.driver!==expected.units[i].driver||u.path!==expected.units[i].path))throw new ApiError("删除批次回执范围未核实，请只读刷新",503);return v;}
export async function getMediaRemovals(token:string):Promise<MediaRemovalStatus>{const v=await request<MediaRemovalStatus>(token,"");if(!v||!Array.isArray(v.roots)||!v.roots.every(r=>!!r&&!!r.id&&typeof r.path==="string"&&typeof r.label==="string")||!Array.isArray(v.drivers)||!v.drivers.every(storage)||!Array.isArray(v.removals)||!v.removals.every(validMediaRemoval))throw new ApiError("删除任务列表不完整",503);return v;}
export async function browseMediaRemoval(token:string,rootId:string,driver:LibraryStorage,path:string):Promise<RecoveryBrowse>{if(!rootId||!storage(driver)||!relative(path,true))throw new ApiError("无效的配置内浏览路径",400);const v=await request<RecoveryBrowse>(token,"/browse",{rootId,driver,path});if(v.rootId!==rootId||v.driver!==driver||v.path!==path||!Array.isArray(v.entries)||v.entries.length>20000||!v.entries.every(e=>!!e&&typeof e.name==="string"&&!!e.name&&!e.name.includes("/")&&relative(e.path)&&e.path===(path==="."?e.name:path+"/"+e.name)&&typeof e.directory==="boolean"))throw new ApiError("媒体删除浏览范围未核实",503);return v;}
export async function previewMediaRemoval(token:string,s:MediaRemovalSelection):Promise<MediaRemoval>{if(!selection(s))throw new ApiError("请选择完整删除范围、填写原因并同意内容读取",400);const v=await request<MediaRemoval>(token,"/preview",s);if(!validMediaRemoval(v)||v.state!=="preview"||JSON.stringify(v.historyIds)!==JSON.stringify(s.historyIds)||(s.requestId&&s.requestId!==v.requestId))throw new ApiError("完整删除审核未核实",503);return v;}
export async function createMediaRemoval(token:string,s:MediaRemovalSelection,v:MediaRemoval,c:MediaRemovalConsent):Promise<MediaRemoval>{if(!selection(s)||!validMediaRemoval(v)||v.state!=="preview"||!mediaRemovalGranted(v,c))throw new ApiError("须分别确认历史、去重、完整文件范围与不可撤销风险",400);return receipt(await request<MediaRemoval>(token,"",{...s,requestId:v.requestId,fingerprint:v.fingerprint,...c}),v);}
export async function reviewMediaRemoval(token:string,id:string):Promise<MediaRemoval>{if(!hash(id))throw new ApiError("无效删除批次",400);const v=await request<MediaRemoval>(token,`/${id}`);if(!validMediaRemoval(v)||v.id!==id||!hash(v.fingerprint))throw new ApiError("剩余删除证据未核实",503);return v;}
export async function continueMediaRemoval(token:string,v:MediaRemoval,c:MediaRemovalConsent):Promise<MediaRemoval>{if(v?.mediaSyncReceipt)throw new ApiError("请到插件页的 Emby 同步删除管理区，按原同步删除编号重新审核并独立确认继续",409);if(!validMediaRemoval(v)||!v.canContinue||v.state==="preview"||!hash(v.fingerprint)||!mediaRemovalGranted(v,c))throw new ApiError("请新审核整个剩余批次并分别确认本次执行",400);return receipt(await request<MediaRemoval>(token,`/${v.id}/continue`,{fingerprint:v.fingerprint,confirmRead:true,...c}),v);}
export async function stopMediaRemoval(token:string,v:MediaRemoval,confirm=false):Promise<MediaRemoval>{if(!validMediaRemoval(v)||!confirm)throw new ApiError("停止整批须明确确认",400);const out=receipt(await request<MediaRemoval>(token,`/${v.id}/close`,{confirm:true,confirmClose:true}),v);if(!["closed","completed"].includes(out.state))throw new ApiError("整批停止回执未核实，请只读刷新",503);return out;}
export async function returnMediaRemovalCapture(token:string,v:MediaRemoval,ordinal:number,confirm=false,stopped=false):Promise<MediaRemoval>{if(!validMediaRemoval(v)||!Number.isInteger(ordinal)||!v.units[ordinal]?.review?.canReturn||!confirm||!stopped)throw new ApiError("仅归还尚未删成员的整个捕获对象，须独立确认",400);return receipt(await request<MediaRemoval>(token,`/${v.id}/return-capture`,{fingerprint:v.fingerprint,ordinal,confirm:true,confirmReturnCapture:true,confirmOldExecutorsStopped:true}),v);}

export type RemovalScope = Pick<MediaRemovalSelection, "historyIds" | "paths" | "flag">;
export type ClassicRemoval = {files:string[]} | {logids:string[];flag:MediaRemovalSelection["flag"]};

export async function selectClassicRemoval(token:string, data:ClassicRemoval):Promise<RemovalScope> {
  const files = "files" in data;
  const response = await fetch("/api/v1/organization/" + (files ? "files" : "history") + "/delete/selection", {
    method:"POST", headers:{Authorization:token,"Content-Type":"application/json"},
    body:JSON.stringify(data),
  });
  const result = await response.json();
  if (!response.ok || result.code !== 0) throw new ApiError(result.message || "无法选择删除范围", response.status);
  const scope:RemovalScope = result.data;
  if (!scope || !Array.isArray(scope.paths) || !Array.isArray(scope.historyIds)
      || scope.flag !== (files ? "" : data.flag)
      || (files ? scope.historyIds.length !== 0 || scope.paths.length !== data.files.length ||
        !scope.paths.every((p,i) => !!p && !!p.rootId && p.driver === "" && p.role === "file" && relative(p.path) && data.files[i].endsWith("/" + p.path))
        : scope.paths.length !== 0 || JSON.stringify(scope.historyIds) !== JSON.stringify(data.logids))) {
    throw new ApiError("返回的删除范围与所选项目不一致", 409);
  }
  return scope;
}
