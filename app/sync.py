import json
import os
import subprocess
import threading
import traceback

from watchdog.events import FileSystemEventHandler
from watchdog.observers import Observer
from watchdog.observers.polling import PollingObserver

import log
from app.conf import ModuleConf
from app.filetransfer import FileTransfer
from app.utils import PathUtils, ExceptionUtils
from app.utils.commons import singleton
from app.utils.types import SyncType
from config import RMT_MEDIAEXT, go_helper_path, sync_paths

lock = threading.Lock()


class FileMonitorHandler(FileSystemEventHandler):
    """
    目录监控响应类
    """

    def __init__(self, monpath, sync, **kwargs):
        super(FileMonitorHandler, self).__init__(**kwargs)
        self._watch_path = monpath
        self.sync = sync

    def on_created(self, event):
        self.sync.file_change_handler(event, "创建", event.src_path)

    def on_moved(self, event):
        self.sync.file_change_handler(event, "移动", event.dest_path)

    """
    def on_modified(self, event):
        self.sync.file_change_handler(event, "修改", event.src_path)
    """


@singleton
class Sync(object):
    filetransfer = None

    _sync_path_confs = {}
    _monitor_sync_path_ids = []
    _observer = []
    _sync_paths = []
    _need_sync_paths = {}

    def __init__(self):
        self._watcher_lock = threading.Lock()
        self._synced_files = set()
        self.filetransfer = FileTransfer()
        self.init_config()

    def init_config(self):
        self.refresh_watchers(force=True)

    def refresh_watchers(self, force=False):
        with self._watcher_lock:
            records = self.get_sync_path_conf()
            active = [row["id"] for row in records.values()
                      if row["enabled"] and os.path.exists(row["from"])
                      and row["syncmod"] in ModuleConf.RMT_MODES]
            if not force and self._sync_path_confs == records and self._monitor_sync_path_ids == active:
                return
            for sid in active:
                row = records[str(sid)]
                mode = ModuleConf.RMT_MODES[row["syncmod"]]
                for path in (row["unknown"], row["to"] if mode not in ModuleConf.REMOTE_RMT_MODES else ""):
                    if path and not os.path.exists(path):
                        os.makedirs(path, exist_ok=True)
            self._sync_path_confs = records
            self._monitor_sync_path_ids = active
            self.run_service()

    @property
    def monitor_sync_path_ids(self):
        return self._monitor_sync_path_ids

    @staticmethod
    def get_sync_path_conf(sid=None):
        return sync_paths(data={"sid": sid} if sid else {})["result"]

    def file_change_handler(self, event, text, event_path):
        """
        处理文件变化
        :param event: 事件
        :param text: 事件描述
        :param event_path: 事件文件路径
        """
        if not event.is_directory:
            # 文件发生变化
            try:
                if not os.path.exists(event_path):
                    return
                log.debug("【Sync】文件%s：%s" % (text, event_path))
                # 上级目录
                from_dir = os.path.dirname(event_path)
                # 判断是否在监控目录下
                sync_id = None
                is_root_path = False
                records = self.get_sync_path_conf()
                for sid, sync_path_conf in records.items():
                    if not sync_path_conf["enabled"] or sync_path_conf["syncmod"] not in ModuleConf.RMT_MODES:
                        continue
                    mon_path = sync_path_conf.get('from')
                    target_path = sync_path_conf.get('to')
                    unknown_path = sync_path_conf.get('unknown')
                    # 判断是否在监控目录下
                    if PathUtils.is_path_in_path(mon_path, event_path):
                        if os.path.normpath(mon_path) == os.path.normpath(from_dir):
                            is_root_path = True
                        sync_id = sid
                    # 目的目录下不处理
                    if PathUtils.is_path_in_path(target_path, event_path):
                        log.error(f"【Sync】{event_path} -> {target_path} 目的目录存在嵌套，无法同步！")
                        return
                    # 未识别目录下不处理
                    if PathUtils.is_path_in_path(unknown_path, event_path):
                        log.error(f"【Sync】{event_path} -> {unknown_path} 未识别目录存在嵌套，无法同步！")
                        return
                # 不在监控目录下，不处理
                if not sync_id:
                    log.debug(f"【Sync】{event_path} 不在监控目录下，不处理 ...")
                    return
                # 媒体库目录及子目录不处理
                if self.filetransfer.is_target_dir_path(event_path):
                    log.error(f"【Sync】{event_path} 是媒体库子目录，无法同步！")
                    return
                # 回收站及隐藏的文件不处理
                if PathUtils.is_invalid_path(event_path):
                    log.debug(f"【Sync】{event_path} 是回收站或隐藏的文件，不处理 ...")
                    return

                # 应用的同步配置
                sync_path_conf = records[sync_id]
                mon_path = sync_path_conf.get('from')
                target_path = sync_path_conf.get('to')
                unknown_path = sync_path_conf.get('unknown')
                rename = sync_path_conf.get('rename')
                sync_mode = ModuleConf.RMT_MODES.get(sync_path_conf.get('syncmod'))

                event_key = (event_path, sync_id, target_path, unknown_path, rename, sync_mode)
                with lock:
                    if event_key in self._synced_files:
                        return
                    self._synced_files.add(event_key)

                # 不做识别重命名
                if not rename:
                    if '.!qB' in event_path:
                        log.info(f"【Sync】{event_path} 还未下载完毕，不进行同步")
                    else:
                        subprocess.run([go_helper_path(), "direct-sync-event"],
                                       input=json.dumps({"id": int(sync_id), "path": event_path}).encode(),
                                       check=True)
                # 识别转移
                else:
                    # 不是媒体文件不处理
                    name = os.path.basename(event_path)
                    if not name:
                        return
                    if name.lower() != "index.bdmv":
                        ext = os.path.splitext(name)[-1]
                        if ext.lower() not in RMT_MEDIAEXT:
                            return
                    # 监控根目录下的文件发生变化时直接发走
                    if is_root_path:
                        ret, ret_msg = self.filetransfer.transfer_media(in_from=SyncType.MON,
                                                                        in_path=event_path,
                                                                        target_dir=target_path,
                                                                        unknown_dir=unknown_path,
                                                                        rmt_mode=sync_mode)
                        if not ret:
                            log.warn("【Sync】%s 转移失败：%s" % (event_path, ret_msg))
                    else:
                        try:
                            lock.acquire()
                            if self._need_sync_paths.get(from_dir, {}).get("config") == sync_path_conf:
                                files = self._need_sync_paths[from_dir].get('files')
                                if not files:
                                    files = [event_path]
                                else:
                                    if event_path not in files:
                                        files.append(event_path)
                                    else:
                                        return
                                self._need_sync_paths[from_dir].update({'files': files})
                            else:
                                self._need_sync_paths[from_dir] = {'config': sync_path_conf, 'target': target_path,
                                                                   'unknown': unknown_path,
                                                                   'syncmod': sync_mode,
                                                                   'files': [event_path]}
                        finally:
                            lock.release()
            except Exception as e:
                ExceptionUtils.exception_traceback(e)
                log.error("【Sync】发生错误：%s - %s" % (str(e), traceback.format_exc()))

    def transfer_mon_files(self):
        """
        批量转移文件，由定时服务定期调用执行
        """
        self.refresh_watchers()
        try:
            lock.acquire()
            finished_paths = []
            for path in list(self._need_sync_paths):
                if not PathUtils.is_invalid_path(path) and os.path.exists(path):
                    log.info("【Sync】开始转移监控目录文件...")
                    target_info = self._need_sync_paths.get(path)
                    selected = target_info["config"]
                    if self._sync_path_confs.get(str(selected["id"])) != selected:
                        self._need_sync_paths.pop(path)
                        continue
                    bluray_dir = PathUtils.get_bluray_dir(path)
                    if not bluray_dir:
                        src_path = path
                        files = target_info.get('files')
                    else:
                        src_path = bluray_dir
                        files = []
                    if src_path not in finished_paths:
                        finished_paths.append(src_path)
                    else:
                        continue
                    target_path = target_info.get('target')
                    unknown_path = target_info.get('unknown')
                    sync_mode = target_info.get('syncmod')
                    # 判断是否根目录
                    is_root_path = os.path.normpath(selected["from"]) == os.path.normpath(src_path)
                    ret, ret_msg = self.filetransfer.transfer_media(in_from=SyncType.MON,
                                                                    in_path=src_path,
                                                                    files=files,
                                                                    target_dir=target_path,
                                                                    unknown_dir=unknown_path,
                                                                    rmt_mode=sync_mode,
                                                                    root_path=is_root_path)
                    if not ret:
                        log.warn("【Sync】%s转移失败：%s" % (path, ret_msg))
                self._need_sync_paths.pop(path)
        finally:
            lock.release()

    def run_service(self):
        """
        启动监控服务
        """
        self.stop_service()
        for sid in self._monitor_sync_path_ids:
            sync_path_conf = self._sync_path_confs[str(sid)]
            if not sync_path_conf:
                continue
            mon_path = sync_path_conf.get("from")
            try:
                if sync_path_conf.get("compatibility"):
                    # 兼容模式，目录同步性能降低且NAS不能休眠，但可以兼容挂载的远程共享目录如SMB
                    observer = PollingObserver(timeout=10)
                else:
                    # 内部处理系统操作类型选择最优解
                    observer = Observer(timeout=10)
                self._observer.append(observer)
                observer.schedule(FileMonitorHandler(mon_path, self), path=mon_path, recursive=True)
                observer.daemon = True
                observer.start()
                log.info(f"{mon_path} 的监控服务启动")
            except Exception as e:
                ExceptionUtils.exception_traceback(e)
                err_msg = str(e)
                if "inotify" in err_msg and "reached" in err_msg:
                    log.warn(f"目录监控服务启动出现异常：{err_msg}，请在宿主机上（不是docker容器内）执行以下命令并重启："
                             + """
                             echo fs.inotify.max_user_watches=524288 | sudo tee -a /etc/sysctl.conf
                             echo fs.inotify.max_user_instances=524288 | sudo tee -a /etc/sysctl.conf
                             sudo sysctl -p
                             """)
                else:
                    log.error(f"{mon_path} 启动目录监控失败：{err_msg}")

    def stop_service(self):
        """
        关闭监控服务
        """
        if self._observer:
            for observer in self._observer:
                try:
                    observer.stop()
                    observer.join()
                except Exception as e:
                    print(str(e))
        self._observer = []

    def transfer_sync(self, sid=None):
        """
        全量转移Sync目录下的文件，WEB界面点击目录同步时获发
        """
        ids = None if not sid else [str(i) for i in (sid if isinstance(sid, list) else [sid])]
        with subprocess.Popen([go_helper_path(), "run-sync-directories"], stdin=subprocess.PIPE,
                              stdout=subprocess.PIPE, text=True, encoding="utf-8") as scan:
            try:
                scan.stdin.write(json.dumps({"ids": ids}) + "\n")
                scan.stdin.flush()
                for line in scan.stdout:
                    group = json.loads(line)
                    if "failed" in group:
                        log.error(f"【Sync】同步目录 {group['failed']} 处理失败：{group.get('path', '')} {group.get('message', '')}")
                        continue
                    mode = ModuleConf.RMT_MODES.get(group["mode"])
                    for path in group["paths"]:
                        ret, msg = self.filetransfer.transfer_media(in_from=SyncType.MON, in_path=path,
                                                                    target_dir=group["dest"],
                                                                    unknown_dir=group["unknown"], rmt_mode=mode)
                        if not ret:
                            log.error(f"【Sync】{path} 处理失败：{msg}")
                    scan.stdin.write("next\n")
                    scan.stdin.flush()
                if scan.wait() != 0:
                    raise RuntimeError("目录同步扫描未全部完成")
            finally:
                if scan.poll() is None:
                    scan.kill()
