from datetime import datetime
from functools import lru_cache

import json
import subprocess

from config import run_go_helper


class Bangumi(object):
    """
    https://bangumi.github.io/api/
    """

    @staticmethod
    @lru_cache(maxsize=128)
    def _subject_bytes(bid, day):
        query = {"provider": "bangumi", "kind": "tv", "id": str(bid)}
        return run_go_helper("search-titles", "subject", payload=json.dumps(query).encode(), timeout=20)

    def detail(self, bid):
        """
        获取番剧详情
        """
        try:
            return json.loads(self._subject_bytes(bid, datetime.now().date()))
        except (OSError, ValueError, subprocess.SubprocessError):
            return None
