import json
import subprocess

import log
from app.downloader.client._base import _IDownloadClient
from app.utils.types import DownloaderType
from config import run_go_helper


class PikPak(_IDownloadClient):
    schema = "pikpak"
    client_id = "pikpak"
    client_type = DownloaderType.PIKPAK
    client_name = DownloaderType.PIKPAK.value

    def __init__(self, config=None):
        config = config or {}
        self.account = {key: config.get(key) for key in ("username", "password", "proxy")}

    @classmethod
    def match(cls, ctype):
        return ctype in (cls.client_id, cls.client_type, cls.client_name)

    def _request(self, operation, **fields):
        try:
            request = {**self.account, **fields}
            return json.loads(run_go_helper("pikpak-client", operation, payload=json.dumps(request).encode(),
                                            timeout=120))
        except (OSError, ValueError, subprocess.SubprocessError):
            log.warn(f"【PikPak】操作失败：{operation}")
            return None

    def connect(self):
        return self.get_status()

    def get_status(self):
        return self._request("check") is True

    def get_torrents(self, ids=None, status=None, **kwargs):
        if isinstance(ids, str):
            ids = [ids]
        rows = self._request("status", ids=ids)
        return rows or [], rows is None

    def get_completed_torrents(self, **kwargs):
        return []

    def get_downloading_torrents(self, **kwargs):
        return self._request("tasks") or []

    def get_transfer_task(self, **kwargs):
        pass

    def add_torrent(self, content, download_dir=None, **kwargs):
        if isinstance(content, str):
            return self._request("add", link=content, directory=download_dir)
        return None

    # 需要完成
    def delete_torrents(self, delete_file, ids):
        pass

    def start_torrents(self, ids):
        pass

    def stop_torrents(self, ids):
        pass

    # 需要完成
    def set_torrents_status(self, ids, **kwargs):
        pass

    def get_download_dirs(self):
        return []

    def change_torrent(self, **kwargs):
        pass

    # 需要完成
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
