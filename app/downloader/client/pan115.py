import json
import subprocess

import log
from app.utils.types import DownloaderType
from config import run_go_helper
from app.downloader.client._base import _IDownloadClient


class Pan115(_IDownloadClient):

    schema = "pan115"
    # 下载器ID
    client_id = "pan115"
    client_type = DownloaderType.PAN115
    client_name = DownloaderType.PAN115.value
    def __init__(self, config=None):
        config = config or {}
        self.cookie = config.get("cookie")
        self.download_dir = config.get("download_dir") or []

    @classmethod
    def match(cls, ctype):
        return ctype in (cls.client_id, cls.client_type, cls.client_name)

    def _request(self, operation, **fields):
        if not self.cookie:
            return None
        fields["cookie"] = self.cookie
        try:
            return json.loads(run_go_helper("pan115-client", operation, payload=json.dumps(fields).encode(),
                                            timeout=120))
        except (OSError, ValueError, subprocess.SubprocessError):
            log.warn(f"【115网盘】操作失败：{operation}")
            return None

    def connect(self):
        return self.get_status()

    def get_status(self):
        return self._request("check") is True

    def get_torrents(self, ids=None, status=None, **kwargs):
        if isinstance(ids, str):
            ids = [ids]
        if isinstance(status, int):
            status = [status]
        rows = self._request("tasks", ids=ids, statuses=status)
        return rows or [], rows is None

    def get_completed_torrents(self, ids=None, **kwargs):
        return self.get_torrents(ids=ids, status=[2])[0]

    def get_downloading_torrents(self, ids=None, **kwargs):
        return self.get_torrents(ids=ids, status=[0, 1])[0]

    def remove_torrents_tag(self, **kwargs):
        pass

    def get_transfer_task(self, **kwargs):
        pass

    def add_torrent(self, content, download_dir=None, **kwargs):
        if isinstance(content, str):
            return self._request("add", link=content, directory=download_dir)
        return None

    def delete_torrents(self, delete_file, ids):
        if isinstance(ids, (list, tuple)) and len(ids) == 1:
            ids = ids[0]
        return isinstance(ids, str) and self._request("delete", hash=ids) is True

    def start_torrents(self, ids):
        pass

    def stop_torrents(self, ids):
        pass

    def set_torrents_status(self, ids, **kwargs):
        return self.delete_torrents(ids=ids, delete_file=False)

    def get_download_dirs(self):
        return []

    def change_torrent(self, **kwargs):
        pass

    def set_speed_limit(self, **kwargs):
        """
        设置速度限制
        """
        pass

    def get_type(self):
        return self.client_type

    def get_files(self, tid):
        pass

    def recheck_torrents(self, ids):
        pass

    def set_torrents_tag(self, ids, tags):
        pass