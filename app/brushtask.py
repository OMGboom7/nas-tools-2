from concurrent.futures import ThreadPoolExecutor
import json
import os
import subprocess
from threading import Event, RLock, Thread
from time import time
from uuid import uuid4

import log
from app.downloader import Downloader
from app.helper.db_helper import download_history_media
from app.media.meta import MetaInfo
from app.utils import ExceptionUtils
from app.utils.commons import singleton
from app.utils.types import EventType
from config import Config, go_helper_path, run_go_helper


def manage_brush_tasks(action, data=None):
    payload = json.dumps(data or {}, ensure_ascii=False, allow_nan=False).encode()
    return json.loads(run_go_helper("brush-tasks", action, payload=payload, timeout=30))


@singleton
class BrushTask(object):
    downloader = None
    _rss_thread = None

    def __init__(self):
        self._lifecycle_lock = RLock()
        self.init_config()

    def init_config(self):
        with self._lifecycle_lock:
            self.stop_service()
            self.downloader = Downloader()
            self._scan_generation = uuid4().hex
            self._rss_stopping = Event()
            reader, writer = os.pipe()
            self._rss_lifetime = os.fdopen(writer, "wb")
            self._rss_thread = Thread(target=self.__listen_for_scans, args=(reader,), daemon=True)
            self._rss_thread.start()

    def __listen_for_scans(self, reader):
        stopping = self._rss_stopping

        def scan(job):
            if not stopping.is_set() and time() * 1000 <= job["deadlineMillis"]:
                self.check_task_rss(job["taskID"], job["rule"])

        # The read end stays open across helper restarts. Closing the write end
        # on shutdown (or parent exit) ends the Go timer and its maintenance worker.
        with os.fdopen(reader, "rb") as lifetime, ThreadPoolExecutor(max_workers=10) as workers:
            pending = {}
            while not stopping.is_set():
                try:
                    with subprocess.Popen([go_helper_path(), "brush-rss-scheduler"], stdin=lifetime,
                                          stdout=subprocess.PIPE, text=True, encoding="utf-8") as timer:
                        for line in timer.stdout:
                            if stopping.is_set():
                                continue
                            job = json.loads(line)
                            pending = {key: work for key, work in pending.items() if not work.done()}
                            if job["taskID"] not in pending:
                                pending[job["taskID"]] = workers.submit(scan, job)
                except (OSError, ValueError, subprocess.SubprocessError) as err:
                    log.warn(f"【Brush】刷流定时器中断：{err}")
                if not stopping.is_set():
                    log.warn("【Brush】五秒后重新启动刷流定时器")
                    stopping.wait(5)

    def check_task_rss(self, taskid, schedule=None):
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
                    media = None
                    index = 0
                    start = {"taskID": int(taskid), "generation": self._scan_generation, "prepare": True}
                    if schedule is not None:
                        start["schedule"] = schedule
                    reply(start)
                    for line in scan.stdout:
                        event = json.loads(line)
                        if event["op"] == "done":
                            log.info(f"【Brush】任务 {taskid} 本次添加了 {event['count']} 个下载")
                            return
                        if event["op"] == "expired":
                            log.warn(f"【Brush】任务 {taskid} 的 RSS 地址已过期")
                            return
                        if event["op"] == "failed" and event["index"] == index and media is not None:
                            self.downloader.eventmanager.send_event(EventType.DownloadFail, {
                                "media_info": media.to_dict(), "reason": event["message"]})
                            log.warn(f"【Brush】{media.org_string}：{event['message']}")
                            continue
                        if event["op"] != "identify":
                            raise ValueError("无效刷流扫描事件")
                        index = event["index"]
                        media = None
                        fields = None
                        try:
                            media = self.__identify_candidate(event["candidate"])
                            fields = {"type": media.type.value, "category": media.category,
                                      "history": download_history_media(media)}
                        except Exception as err:
                            ExceptionUtils.exception_traceback(err)
                        reply({"index": index, "media": fields})
                    raise subprocess.SubprocessError("刷流扫描未完成")
                finally:
                    # EOF releases the scan when a submission fails before its acknowledgement.
                    scan.stdin.close()
        except (OSError, ValueError, subprocess.SubprocessError):
            log.warn(f"【Brush】任务 {taskid} 暂停扫描，下次执行时重新核对")

    def __identify_candidate(self, candidate):
        brush = candidate["Brush"]
        media = MetaInfo(title=brush["Title"])
        media.set_torrent_info(site=candidate["SiteName"], enclosure=brush["Enclosure"], size=brush["Size"])
        self.downloader.eventmanager.send_event(EventType.DownloadAdd, {
            "media_info": media.to_dict(), "is_paused": brush["Partial"], "tag": candidate["Tags"],
            "download_dir": candidate["SavePath"], "download_setting": "-2",
            "downloader_id": brush["Downloader"], "torrent_file": None})
        return media

    def stop_service(self):
        """
        停止服务
        """
        with self._lifecycle_lock:
            if self._rss_thread is not None:
                self._rss_stopping.set()
                self._rss_lifetime.close()
                self._rss_thread.join()
                self._rss_thread = None
