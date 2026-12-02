from ast import literal_eval
import base64
import json
import os
import subprocess
from uuid import uuid4

from apscheduler.schedulers.background import BackgroundScheduler
from apscheduler.triggers.cron import CronTrigger

import log
from app.downloader import Downloader
from app.helper import DbHelper
from app.media.meta import MetaInfo
from app.sites import Sites
from app.utils import StringUtils, ExceptionUtils
from app.utils.commons import singleton
from config import Config, go_helper_path, run_go_helper


class _BrushSubmission:
    def __init__(self, candidate):
        self.request = candidate["Brush"]
        self.partial = self.request["Partial"]
        self.fraction_rule = candidate["Rule"]
        self.fraction_source = candidate["RuleSource"]
        self.pending = False

    def submit(self, content, config, directory, local_dir, tags, category, upload, download, ratio, minutes, media, save_path):
        request = dict(brush=self.request, rule=self.fraction_rule or {}, ruleSource=self.fraction_source,
                       clientType=config["type"], config=config["config"], directories=config["download_dir"],
                       directory=directory or "", localDir=local_dir or "", category=category or "", tags=tags,
                       uploadLimitKB=int(upload or 0), downloadLimitKB=int(download or 0),
                       ratioLimit=round(float(ratio or 0), 2), seedingTimeLimit=int(minutes or 0))
        request.update(media=media, savePath=save_path)
        if isinstance(content, str):
            request["magnet"] = content
        else:
            request["torrent"] = base64.b64encode(content).decode("ascii")
        reply = json.loads(run_go_helper("brush-fraction" if self.partial else "brush-whole", payload=json.dumps(request).encode(), timeout=90))
        self.pending = reply["Pending"]
        return reply["Task"]


@singleton
class BrushTask(object):
    sites = None
    dbhelper = None
    downloader = None
    _maintenance = None
    _scheduler = None
    _brush_tasks = {}
    _qb_client = "qbittorrent"
    _tr_client = "transmission"

    def __init__(self):
        self.init_config()

    def init_config(self):
        self.dbhelper = DbHelper()
        self.sites = Sites()
        self.downloader = Downloader()
        # 移除现有任务
        self.stop_service()
        # 读取刷流任务列表
        self.load_brushtasks()
        # 清理缓存
        self._scan_generation = uuid4().hex
        # 启动RSS任务
        if self._brush_tasks:
            self._scheduler = BackgroundScheduler(timezone=Config().get_timezone())
            for _, task in self._brush_tasks.items():
                # 任务状态：Y-正常，S-停止下载新种，N-完全停止
                if task.get("state") in ['Y', 'S'] \
                        and task.get("interval"):
                    cron = str(task.get("interval")).strip()
                    if cron.isdigit():
                        if task.get("state") == 'Y':
                            self._scheduler.add_job(func=self.check_task_rss,
                                                    args=[task.get("id")],
                                                    trigger='interval',
                                                    seconds=int(cron) * 60)
                    elif cron.count(" ") == 4:
                        if task.get("state") == 'Y':
                            try:
                                self._scheduler.add_job(func=self.check_task_rss,
                                                        args=[task.get("id")],
                                                        trigger=CronTrigger.from_crontab(cron))
                            except Exception as err:
                                log.error(f"任务 {task.get('name')} 运行周期格式不正确：{str(err)}")
                    else:
                        log.error(f"任务 {task.get('name')} 运行周期格式不正确")
            # 正常运行任务数
            running_task = len(self._scheduler.get_jobs())
            if running_task > 0:
                # 启动
                self._scheduler.print_jobs()
                self._scheduler.start()

                log.info(f"{running_task} 个刷流服务正常启动")

        # 旧部署只负责子进程的生命周期，Go 同时处理待发送通知。
        if os.environ.get("NASTOOL_BRUSH_MAINTENANCE_OWNER") != "go":
            self._maintenance = subprocess.Popen([go_helper_path(), "brush-scheduler"],
                                                 stdin=subprocess.PIPE)

    def load_brushtasks(self):
        """
        从数据库加载刷流任务
        """
        self._brush_tasks = {}
        brushtasks = self.dbhelper.get_brushtasks()
        if not brushtasks:
            return
        # 加载任务到内存
        for task in brushtasks:
            site_info = self.sites.get_sites(siteid=task.SITE)
            if site_info:
                site_url = StringUtils.get_base_url(site_info.get("signurl") or site_info.get("rssurl"))
            else:
                site_url = ""
            downloader_info = self.downloader.get_downloader_conf(task.DOWNLOADER)
            total_size = round(int(self.dbhelper.get_brushtask_totalsize(task.ID)) / (1024 ** 3), 1)
            self._brush_tasks[str(task.ID)] = {
                "id": task.ID,
                "name": task.NAME,
                "site": site_info.get("name"),
                "site_id": task.SITE,
                "interval": task.INTEVAL,
                "label": task.LABEL,
                "up_limit": task.UP_LIMIT,
                "dl_limit": task.DL_LIMIT,
                "savepath": task.SAVEPATH,
                "state": task.STATE,
                "downloader": task.DOWNLOADER,
                "downloader_name": downloader_info.get("name") if downloader_info else None,
                "transfer": True if task.TRANSFER == "Y" else False,
                "brushtask_free_limit_speed": True if task.BRUSHTASK_FREE_LIMIT_SPEED == "Y" else False,
                "brushtask_free_ddl_delete": True if task.BRUSHTASK_FREE_DDL_DELETE == "Y" else False,
                "sendmessage": True if task.SENDMESSAGE == "Y" else False,
                "free": task.FREELEECH,
                "rss_rule": literal_eval(task.RSS_RULE),
                "rss_rule_source": task.RSS_RULE or "",
                "remove_rule": literal_eval(task.REMOVE_RULE),
                "fraction_rule_source": task.FRACTION_RULE or "",
                "fraction_rule": literal_eval(task.FRACTION_RULE) if task.FRACTION_RULE else "",
                "seed_size": task.SEED_SIZE,
                "total_size": total_size,
                "rss_url": task.RSSURL if task.RSSURL else site_info.get("rssurl"),
                "rss_url_show": task.RSSURL,
                "cookie": site_info.get("cookie"),
                "ua": site_info.get("ua"),
                "download_count": task.DOWNLOAD_COUNT,
                "remove_count": task.REMOVE_COUNT,
                "download_size": StringUtils.str_filesize(task.DOWNLOAD_SIZE),
                "upload_size": StringUtils.str_filesize(task.UPLOAD_SIZE),
                "lst_mod_date": task.LST_MOD_DATE,
                "site_url": site_url
            }

    def get_brushtask_info(self, taskid=None):
        """
        读取刷流任务列表
        """
        self.load_brushtasks()
        if taskid:
            return self._brush_tasks.get(str(taskid)) or {}
        else:
            return self._brush_tasks if isinstance(self._brush_tasks, dict) else {}

    def check_task_rss(self, taskid):
        if not taskid:
            return
        catalog = os.environ.get("NASTOOL_SITE_CATALOG") or Config().get_user_sites_bin_path()
        try:
            with subprocess.Popen([go_helper_path(), "brush-scan", catalog], stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, text=True, encoding="utf-8") as scan:
                def reply(data):
                    scan.stdin.write(json.dumps(data) + "\n")
                    scan.stdin.flush()

                try:
                    reply({"taskID": int(taskid), "generation": self._scan_generation})
                    for line in scan.stdout:
                        event = json.loads(line)
                        if event["op"] == "done":
                            log.info(f"【Brush】任务 {taskid} 本次添加了 {event['count']} 个下载")
                            return
                        if event["op"] == "expired":
                            log.warn(f"【Brush】任务 {taskid} 的 RSS 地址已过期")
                            return
                        if event["op"] != "submit":
                            raise ValueError("无效刷流扫描事件")
                        try:
                            added = self.__download_torrent(event["candidate"])
                        except (OSError, subprocess.SubprocessError):
                            raise
                        except Exception as err:
                            ExceptionUtils.exception_traceback(err)
                            added = False
                        reply({"index": event["index"], "accepted": added})
                    raise subprocess.SubprocessError("刷流扫描未完成")
                finally:
                    # EOF releases the scan when a submission fails before its acknowledgement.
                    scan.stdin.close()
        except (OSError, ValueError, subprocess.SubprocessError):
            log.warn(f"【Brush】任务 {taskid} 暂停扫描，下次执行时重新核对")

    def __download_torrent(self, candidate):
        submission = _BrushSubmission(candidate)
        brush = submission.request
        media = MetaInfo(title=brush["Title"])
        media.set_torrent_info(site=candidate["SiteName"], enclosure=brush["Enclosure"], size=brush["Size"])
        _, download_id, _, message = self.downloader.download(
            media_info=media, brush_submission=submission, tag=candidate["Tags"],
            is_paused=submission.partial, downloader_id=brush["Downloader"],
            download_dir=candidate["SavePath"], download_setting="-2",
            download_limit=candidate["Down"], upload_limit=candidate["Up"], skip_size_check=submission.partial)
        if not download_id:
            log.warn(f"【Brush】添加下载失败：{brush['Title']}，{message or '下载器未接收'}")
            return False
        if submission.pending:
            raise subprocess.SubprocessError("刷流任务已启动，等待恢复记账")
        return True

    def stop_service(self):
        """
        停止服务
        """
        try:
            if self._maintenance is not None:
                self._maintenance.stdin.close()
                try:
                    self._maintenance.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    self._maintenance.kill()
                    self._maintenance.wait()
                self._maintenance = None
            if self._scheduler:
                self._scheduler.remove_all_jobs()
                if self._scheduler.running:
                    self._scheduler.shutdown()
                self._scheduler = None
        except Exception as e:
            print(str(e))

    def update_brushtask(self, brushtask_id, item):
        """
        新增刷种任务
        """
        ret = self.dbhelper.update_brushtask(brushtask_id, item)
        self.init_config()
        return ret

    def delete_brushtask(self, brushtask_id):
        """
        删除刷种任务
        """
        ret = self.dbhelper.delete_brushtask(brushtask_id)
        self.init_config()
        return ret

    def update_brushtask_state(self, state, brushtask_id=None):
        """
        更新刷种任务状态
        """
        ret = self.dbhelper.update_brushtask_state(tid=brushtask_id, state=state)
        self.init_config()
        return ret

    def get_brushtask_torrents(self, brush_id, active=True):
        """
        获取刷种任务的种子列表
        """
        return self.dbhelper.get_brushtask_torrents(brush_id, active)
