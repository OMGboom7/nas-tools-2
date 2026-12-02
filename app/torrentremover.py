import json
import subprocess
from threading import Event, RLock, Thread

import log
from app.utils.commons import singleton
from config import go_helper_path, run_go_helper


def manage_removal_tasks(action, data=None):
    payload = json.dumps(data or {}, ensure_ascii=False, allow_nan=False).encode()
    return json.loads(run_go_helper("removal-tasks", action, payload=payload, timeout=600))


@singleton
class TorrentRemover:
    """Keep the native scheduler alive for classic installations."""

    def __init__(self):
        self._lock = RLock()
        self._thread = None
        self._process = None
        self.init_config()

    def init_config(self):
        with self._lock:
            if self._thread and self._thread.is_alive():
                return
            self._stop = Event()
            self._thread = Thread(target=self._listen, args=(self._stop,), daemon=True)
            self._thread.start()

    def _listen(self, stop):
        while not stop.is_set():
            try:
                with self._lock:
                    if stop.is_set():
                        return
                    process = subprocess.Popen([go_helper_path(), "removal-task-scheduler"],
                                               stdin=subprocess.PIPE)
                    self._process = process
                try:
                    process.wait()
                finally:
                    with self._lock:
                        process.stdin.close()
                        if self._process is process:
                            self._process = None
            except OSError as err:
                log.warn(f"【TorrentRemover】自动删种定时器不可用：{err}")
            if not stop.wait(5):
                log.warn("【TorrentRemover】重新启动自动删种定时器")

    def stop_service(self):
        with self._lock:
            self._stop.set()
            thread = self._thread
            if self._process:
                self._process.stdin.close()
        if thread:
            thread.join()

    def get_torrent_remove_tasks(self, taskid=None):
        return manage_removal_tasks("get_torrent_remove_task", {"tid": taskid})["detail"]

    def auto_remove_torrents(self, taskids=None):
        return manage_removal_tasks("auto_remove_torrents", {"tid": taskids})
