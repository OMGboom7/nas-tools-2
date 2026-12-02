import json
import subprocess
from threading import RLock
from queue import Queue, Empty
from uuid import uuid4

import log
from app.utils.commons import singleton
from app.utils.types import EventType
from config import go_helper_path


ORGANIZER_EVENTS = (EventType.SubtitleDownload, EventType.TransferFinished,
                    EventType.TransferFail, EventType.RefreshMediaServer)


@singleton
class EventManager:
    """
    事件管理器
    """

    # 事件队列
    _eventQueue = None
    # 事件响应函数字典
    _handlers = {}

    def __init__(self):
        # 事件队列
        self._eventQueue = Queue()
        self._organizer_lock = RLock()
        self._organizer_worker = None
        self._organizer_settings = {}
        # 事件响应函数字典
        self._handlers = {}

    def get_event(self):
        """
        获取事件
        """
        try:
            event = self._eventQueue.get(block=True, timeout=1)
            handlerList = self._handlers.get(event.event_type)
            return event, handlerList or []
        except Empty:
            return None, []

    def add_event_listener(self, etype: EventType, handler):
        """
        注册事件处理
        """
        try:
            handlerList = self._handlers[etype.value]
        except KeyError:
            handlerList = []
            self._handlers[etype.value] = handlerList
        if handler not in handlerList:
            handlerList.append(handler)
            log.debug(f"已注册事件：{etype.value}{handler}")

    def remove_event_listener(self, etype: EventType, handler):
        """
        移除监听器的处理函数
        """
        try:
            handlerList = self._handlers[etype.value]
            if handler in handlerList[:]:
                handlerList.remove(handler)
            if not handlerList:
                del self._handlers[etype.value]
        except KeyError:
            pass

    def _organizer_call(self, message):
        line = json.dumps(message, ensure_ascii=False, allow_nan=False).encode("utf-8") + b"\n"
        if len(line) > 8 << 20:
            raise ValueError("整理事件超过大小限制")
        worker = self._organizer_worker
        worker.stdin.write(line)
        worker.stdin.flush()
        response = json.loads(worker.stdout.readline())
        if not response.get("ok"):
            raise ValueError("整理事件未受理")
        return response.get("events") or []

    def _close_organizer(self):
        worker, self._organizer_worker = self._organizer_worker, None
        if worker is not None:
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

    def configure_organizer(self, plugin, settings):
        with self._organizer_lock:
            message = {"operation": "configure", "plugin": plugin, "settings": settings,
                       "generation": uuid4().hex}
            if settings is None:
                self._organizer_settings.pop(plugin, None)
            else:
                self._organizer_settings[plugin] = message
            if self._organizer_worker is not None and self._organizer_worker.poll() is not None:
                self._close_organizer()
            if self._organizer_worker is not None:
                try:
                    self._organizer_call(message)
                except (OSError, ValueError):
                    self._close_organizer()
                    log.warn("整理事件服务已退出，后续事件将使用当前配置重新启动")
                if not self._organizer_settings:
                    self._close_organizer()

    def stop_organizer(self):
        with self._organizer_lock:
            self._close_organizer()

    def publish_organizer(self, operation, **facts):
        # File publication and its history have already been committed.
        try:
            self._publish_organizer(operation, facts)
        except (OSError, TypeError, ValueError, subprocess.SubprocessError):
            log.warn("整理事件分发未确认，请核对插件回执")

    def _publish_organizer(self, operation, facts):
        with self._organizer_lock:
            # Remaining registered listeners belong to extensions. Built-in
            # organizers consume this stream directly inside the Go worker.
            extensions = any(self._handlers.get(kind.value) for kind in ORGANIZER_EVENTS)
            if not extensions and not self._organizer_settings:
                return
            if self._organizer_worker is None or self._organizer_worker.poll() is not None:
                self._close_organizer()
                self._organizer_worker = subprocess.Popen([go_helper_path(), "organizer-events"],
                                                          stdin=subprocess.PIPE, stdout=subprocess.PIPE)
                try:
                    for message in self._organizer_settings.values():
                        self._organizer_call(message)
                except (OSError, ValueError):
                    self._close_organizer()
                    raise
            for entry in self._organizer_call({"operation": operation, "extensions": extensions, **facts}):
                if self._handlers.get(entry["type"]):
                    event = Event(entry["type"], entry["id"])
                    event.event_data = entry["data"]
                    self._eventQueue.put(event)

    def send_event(self, etype: EventType, data: dict = None, event_id=None):
        """
        发送事件
        """
        if etype not in EventType:
            return
        if etype in ORGANIZER_EVENTS:
            self.publish_organizer("signal", kind=etype.value, id=event_id or uuid4().hex, data=data or {})
            return
        event = Event(etype.value, event_id)
        event.event_data = data or {}
        log.debug(f"发送事件：{etype.value} - {event.event_data}")
        self._eventQueue.put(event)

    def register(self, etype: [EventType, list]):
        """
        事件注册
        :param etype: 事件类型
        """

        def decorator(f):
            if isinstance(etype, list):
                for et in etype:
                    self.add_event_listener(et, f)
            elif type(etype) == type(EventType):
                for et in etype.__members__.values():
                    self.add_event_listener(et, f)
            else:
                self.add_event_listener(etype, f)
            return f

        return decorator


class Event(object):
    """
    事件对象
    """

    def __init__(self, event_type=None, event_id=None):
        self.event_id = event_id or uuid4().hex
        # 事件类型
        self.event_type = event_type
        # 字典用于保存具体的事件数据
        self.event_data = {}


# 实例引用，用于注册事件
EventHandler = EventManager()
