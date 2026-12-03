import os
from pathlib import Path
import signal
import subprocess
import sys
import warnings

warnings.filterwarnings('ignore')

# 运行环境判断
is_executable = getattr(sys, 'frozen', False)
is_windows_exe = is_executable and (os.name == "nt")
if is_executable:
    # 可执行文件初始化环境变量
    config_path = os.path.join(os.path.dirname(sys.executable), "config").replace("\\", "/")
    os.environ["NASTOOL_CONFIG"] = os.path.join(config_path, "config.yaml").replace("\\", "/")
    os.environ["NASTOOL_LOG"] = os.path.join(config_path, "logs").replace("\\", "/")
    try:
        if not os.path.exists(config_path):
            os.makedirs(config_path, exist_ok=True)
    except Exception as err:
        print(str(err))

# Resolve the binary from the same installation before importing database clients.
if not os.environ.get("NASTOOL_CONFIG"):
    sys.exit("请设置 NASTOOL_CONFIG 为应用配置文件路径")
helper_name = "nas-tools-db.exe" if os.name == "nt" else "nas-tools-db"
if is_executable:
    db_binary = Path(sys._MEIPASS) / helper_name
elif os.environ.get("NASTOOL_DB_BINARY"):
    db_binary = Path(os.environ["NASTOOL_DB_BINARY"])
else:
    db_binary = Path(__file__).resolve().parent / "backend" / "bin" / helper_name
if not db_binary.is_absolute() or not db_binary.is_file():
    sys.exit(f"找不到数据库初始化程序 {db_binary}。源码安装请先运行 make db-build，发行包请重新安装。")
os.environ["NASTOOL_DB_BINARY"] = str(db_binary)
init_env = os.environ.copy()
installed_sql = Path(__file__).resolve().parent / "scripts" / "sqls"
if installed_sql.is_dir():
    init_env.setdefault("NASTOOL_INIT_SQL_DIR", str(installed_sql))
subprocess.run([str(db_binary), "init-db"], check=True, env=init_env)

if sys.argv[1:] == ["--init-db"]:
    sys.exit(0)

if is_windows_exe:
    # 托盘相关库
    import threading
    from package.trayicon import TrayIcon, NullWriter

from config import Config
import log
from web.action import WebAction
from web.main import App
from app.helper import init_chrome
from initializer import check_config, start_config_monitor, stop_config_monitor
from version import APP_VERSION


def sigal_handler(num, stack):
    """
    信号处理
    """
    log.warn('捕捉到退出信号：%s，开始退出...' % num)
    # 关闭配置文件监控
    log.info('关闭配置文件监控...')
    stop_config_monitor()
    # 关闭服务
    log.info('关闭服务...')
    WebAction.stop_service()
    # 退出主进程
    log.info('退出主进程...')
    # 退出
    os._exit(0)


def get_run_config(forcev4=False):
    """
    获取运行配置
    """
    _web_host = "::"
    _web_port = 3000
    _ssl_cert = None
    _ssl_key = None
    _debug = False

    app_conf = Config().get_config('app')
    if app_conf:
        if forcev4:
            _web_host = "0.0.0.0"
        elif app_conf.get("web_host"):
            _web_host = app_conf.get("web_host").replace('[', '').replace(']', '')
        _web_port = int(app_conf.get('web_port')) if str(app_conf.get('web_port', '')).isdigit() else 3000
        _ssl_cert = app_conf.get('ssl_cert')
        _ssl_key = app_conf.get('ssl_key')
        _ssl_key = app_conf.get('ssl_key')
        _debug = True if app_conf.get("debug") else False

    # React + Go 生产模式下，Flask 仅作为内部兼容服务，不直接暴露配置中的 Web 端口或 TLS。
    legacy_port = os.environ.get("NASTOOL_LEGACY_PORT") if os.environ.get("NASTOOL_UI_MODE") == "react" else None
    if legacy_port and legacy_port.isdigit():
        _web_host = "127.0.0.1"
        _web_port = int(legacy_port)
        _ssl_cert = None
        _ssl_key = None
        _debug = False

    app_arg = dict(host=_web_host, port=_web_port, debug=_debug, threaded=True, use_reloader=False)
    if _ssl_cert:
        app_arg['ssl_context'] = (_ssl_cert, _ssl_key)
    return app_arg


# 退出事件
signal.signal(signal.SIGINT, sigal_handler)
signal.signal(signal.SIGTERM, sigal_handler)


def init_system():
    # 配置
    log.console('NAStool 当前版本号：%s' % APP_VERSION)
    # 检查配置文件
    check_config()


def start_service():
    log.console("开始启动服务...")
    # 启动服务
    WebAction.start_service()
    # 监听配置文件变化
    start_config_monitor()


# 系统初始化
init_system()

# 启动服务
start_service()


# 本地运行
if __name__ == '__main__':
    # Windows启动托盘
    if is_windows_exe:
        homepage = Config().get_config('app').get('domain')
        if not homepage:
            homepage = "http://localhost:%s" % str(Config().get_config('app').get('web_port'))
        log_path = os.environ.get("NASTOOL_LOG")

        sys.stdout = NullWriter()
        sys.stderr = NullWriter()


        def traystart():
            TrayIcon(homepage, log_path)


        if len(os.popen("tasklist| findstr %s" % os.path.basename(sys.executable), 'r').read().splitlines()) <= 2:
            p1 = threading.Thread(target=traystart, daemon=True)
            p1.start()

    # 初始化浏览器驱动
    init_chrome()

    # Flask启动
    App.run(**get_run_config(is_windows_exe))
