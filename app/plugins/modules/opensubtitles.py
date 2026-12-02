import json
import subprocess

from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule
from app.utils.types import EventType
from config import run_go_helper


class OpenSubtitles(_IPluginModule):
    # 插件名称
    module_name = "OpenSubtitles"
    # 插件描述
    module_desc = "从opensubtitles.org下载中文字幕。"
    # 插件图标
    module_icon = "opensubtitles.png"
    # 主题色
    module_color = "bg-black"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "jxxghp"
    # 作者主页
    author_url = "https://github.com/jxxghp"
    # 插件配置项ID前缀
    module_config_prefix = "opensubtitles_"
    # 加载顺序
    module_order = 2
    # 可使用的用户级别
    auth_level = 1

    _enable = False

    def init_config(self, config: dict = None):
        self._enable = bool((config or {}).get("enable"))

    def get_state(self):
        return self._enable

    @staticmethod
    def get_fields():
        return [
            # 同一板块
            {
                'type': 'div',
                'content': [
                    # 同一行
                    [
                        {
                            'title': '开启opensubtitles.org字幕下载',
                            'required': "",
                            'tooltip': '需要确保网络能正常连通www.opensubtitles.org',
                            'type': 'switch',
                            'id': 'enable',
                        }
                    ]
                ]
            }
        ]

    def stop_service(self):
        pass

    @EventHandler.register(EventType.SubtitleDownload)
    def download(self, event):
        """
        调用OpenSubtitles Api下载字幕
        """
        if not self._enable or not event.event_data:
            return
        item = event.event_data
        media = item.get("media_info") or {}
        try:
            request = {"id": event.event_id, "file": item.get("file"), "extension": item.get("file_ext"),
                       "bluray": bool(item.get("bluray")), "media_type": media.get("type"),
                       "name": media.get("en_name") or media.get("cn_name") or media.get("title"),
                       "imdb": media.get("imdb_id"), "year": str(media.get("year") or ""),
                       "seasons": media.get("season") or [], "episodes": media.get("episode") or []}
            state = json.loads(run_go_helper("classic-open-subtitles",
                                             payload=json.dumps(request, ensure_ascii=False).encode("utf-8"),
                                             timeout=190))
            if state == "completed":
                self.info("OpenSubtitles 字幕已就绪")
            elif state == "not_found":
                self.info("未找到匹配的中文字幕")
            elif state != "inactive":
                self.warn("OpenSubtitles 字幕处理未确认")
        except (TypeError, ValueError, OSError, subprocess.SubprocessError):
            self.error("OpenSubtitles 字幕处理未确认")
