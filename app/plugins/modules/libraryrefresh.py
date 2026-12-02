import json
import subprocess
from uuid import uuid4

from app.plugins import EventHandler
from app.plugins.modules._base import _IPluginModule
from app.utils.types import EventType
from config import go_helper_path


class LibraryRefresh(_IPluginModule):
    # 插件名称
    module_name = "刷新媒体库"
    # 插件描述
    module_desc = "入库完成后刷新媒体库服务器海报墙。"
    # 插件图标
    module_icon = "refresh.png"
    # 主题色
    module_color = "#32BEA6"
    # 插件版本
    module_version = "1.0"
    # 插件作者
    module_author = "jxxghp"
    # 作者主页
    author_url = "https://github.com/jxxghp"
    # 插件配置项ID前缀
    module_config_prefix = "libraryrefresh_"
    # 加载顺序
    module_order = 1
    # 可使用的用户级别
    auth_level = 2

    _settings = None
    _worker = None

    def init_config(self, config: dict = None):
        self.stop_service()
        self._settings = config or {}
        self._generation = uuid4().hex

    def get_state(self):
        return bool(self._settings and self._settings.get("enable"))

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
                            'title': '开启媒体库刷新',
                            'required': "",
                            'tooltip': 'Emby 按剧集或分类定位，已有电影跳过。Jellyfin 刷新整库。Plex 优先扫描匹配的分区目录。',
                            'type': 'switch',
                            'id': 'enable',
                        }
                    ],
                    [
                        {
                            'title': '延迟刷新时间',
                            'required': "",
                            'tooltip': '延迟刷新时间，单位秒，0或留空则不延迟',
                            'type': 'text',
                            'content': [
                                {
                                    'id': 'delay',
                                    'placeholder': '0',
                                }
                            ]
                        }
                    ]
                ]
            }
        ]

    def stop_service(self):
        worker, self._worker = self._worker, None
        if worker is None:
            return
        try:
            worker.stdin.close()
        except OSError:
            pass
        try:
            worker.wait(timeout=10)
        except subprocess.TimeoutExpired:
            worker.kill()
            worker.wait()
        finally:
            worker.stdout.close()

    @EventHandler.register([EventType.TransferFinished, EventType.RefreshMediaServer])
    def refresh(self, event):
        if not self.get_state():
            return
        data = event.event_data or {}
        media = data.get("media_info")
        item = None
        if media:
            item = {"title": media.get("title"), "year": str(media.get("year") or ""),
                    "type": media.get("type"), "category": media.get("category"),
                    "tmdbid": str(media.get("tmdb_id") or ""), "targetRoot": data.get("dest"),
                    "targetPath": data.get("target_path")}
        try:
            request = {"id": event.event_id, "type": event.event_type,
                       "settings": self._settings, "item": item}
            line = json.dumps(request, ensure_ascii=False, allow_nan=False).encode("utf-8") + b"\n"
            if len(line) > 256 * 1024:
                raise ValueError("媒体库刷新事件过大")
            if self._worker is None or self._worker.poll() is not None:
                self.stop_service()
                self._worker = subprocess.Popen([go_helper_path(), "classic-media-refresh", self._generation],
                                                stdin=subprocess.PIPE, stdout=subprocess.PIPE)
            self._worker.stdin.write(line)
            self._worker.stdin.flush()
            state = json.loads(self._worker.stdout.readline())
            if state == "queued":
                self.info("媒体库刷新已加入延迟队列")
            elif state == "accepted":
                self.info("媒体服务器已接受刷新请求")
            elif state not in ("inactive", "unchanged"):
                self.warn("媒体库刷新未确认")
        except (OSError, TypeError, ValueError, subprocess.SubprocessError):
            self.error("媒体库刷新未确认")
