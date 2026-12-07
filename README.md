# NAS媒体库管理工具

> React + Go 渐进重构正在 `codex/react-go-refactor` 分支进行，开发方式与迁移约定见 [迁移文档](docs/migration/react-go.md)。

本地开发时，在两个终端分别运行 `make backend-dev` 和 `make frontend-dev`。Go 默认独立运行，新安装使用管理员账户 `admin`，首次登录密码保存在 `.nastool-dev/config.yaml.initial-password`。

本分支的生产镜像由 Go 提供 API、后台任务和 React 界面。运行 `make production-build` 构建，或用 `make production-up` 在本地启动。存量 NAS 的挂载、权限和回退步骤见[生产部署与回退](docs/migration/react-go.md#生产部署与回退)。

[![GitHub stars](https://img.shields.io/github/stars/0xforee/nas-tools?style=plastic)](https://github.com/0xforee/nas-tools/stargazers)
[![GitHub forks](https://img.shields.io/github/forks/0xforee/nas-tools?style=plastic)](https://github.com/0xforee/nas-tools/network/members)
[![GitHub issues](https://img.shields.io/github/issues/0xforee/nas-tools?style=plastic)](https://github.com/0xforee/nas-tools/issues)
[![GitHub license](https://img.shields.io/github/license/0xforee/nas-tools?style=plastic)](https://github.com/0xforee/nas-tools/blob/master/LICENSE.md)
[![Docker pulls](https://img.shields.io/docker/pulls/0xforee/nas-tools?style=plastic)](https://hub.docker.com/r/0xforee/nas-tools)
[![Platform](https://img.shields.io/badge/platform-amd64/arm64-pink?style=plastic)](https://hub.docker.com/r/0xforee/nas-tools)

Docker：https://hub.docker.com/repository/docker/0xforee/nas-tools  

TG 交流群：https://t.me/nastoolsolder  
TG 通知频道：https://t.me/ntolder_notify


## 功能： 

1. 优化用户认证
2. 优化新手刷流体验
1. 刷流任务优化：
   * 增加部分下载能力（拆包）
   * 增加限免到期检测能力
   * 刷流界面增加详细信息展示
3. 支持 BT 能力和内置 BT 站点，可以索引和下载 BT 磁链和种子文件
4. 支持 jackett 和 prowlarr 索引器
5. 增加一些入口的快捷跳转能力
6. 完美支持 Mteam 新架构

详细参考 [这里](diff.md)。  

## 安装
### 1、Docker
```
NASTOOL_CONFIG_DIR=/path/to/config PUID=1000 PGID=1000 make production-up
```
教程见 [这里](docker/readme.md) 。

将目录和用户、组编号换成 NAS 上的实际值。更新分支后，使用原配置卷重新构建并启动容器。

### Windows 单文件发行包

在本分支的发行版本中，将 `nastool_win_v…exe` 放到原 `config/` 目录旁，双击即可启动 Go 服务并打开主页。双击通知区域图标可重新打开主页，右键菜单可查看 `config/logs/` 或退出服务。已有配置中的 `app.domain` 优先，未设置时使用实际监听端口和 HTTP 或 HTTPS。命令行参数 `--init-db` 可单独初始化数据库。

### Linux 单文件发行包

下载与 NAS 处理器匹配的 `nastool_linux_amd64_v…` 或 `nastool_linux_arm64_v…`。Alpine 的 musl 标签提供相同的静态程序。将文件改名为 `nas-tools`，放在原 `config/` 目录旁，再执行：

```sh
chmod +x ./nas-tools
./nas-tools --init-db
./nas-tools
```

这套发行方式适用于本迁移分支构建的版本。构建命令为 `make frontend-install frontend-build` 和 `package/build-standalone.sh ./build/nas-tools`。程序内置 React 页面、站点目录、默认分类和初始化脚本。首次使用的管理员密码保存在 `config/config.yaml.initial-password`。使用已有配置可设置 `NASTOOL_CONFIG` 指向原文件。按需使用的 FFmpeg、Rclone、Chromium 等外部工具需安装在运行主机。

### 2、本地运行
从源码运行需要 Go 1.24.4 或更新版本、Node.js 22 和 Make。在仓库根目录执行：

```sh
make frontend-install frontend-build backend-build
export NASTOOL_CONFIG="$PWD/.nastool-dev/config.yaml"
export NASTOOL_FRONTEND_DIST="$PWD/frontend/dist"
export NASTOOL_SITE_CATALOG="$PWD/web/backend/user.sites.bin"
export NASTOOL_DEFAULT_CATEGORY="$PWD/config/default-category.yaml"
export NASTOOL_INIT_SQL_DIR="$PWD/scripts/sqls"
./backend/bin/nas-tools-go
```

## 常见问题
请参考 [常见问题](Q&A.md)

## 免责声明
1) 本软件不提供任何内容，仅作为辅助工具简化用户手工操作，对用户的行为及内容毫不知情，使用本软件产生的任何责任需由使用者本人承担。
2) 本软件代码开源，基于开源代码进行修改，人为去除相关限制导致软件被分发、传播并造成责任事件的，需由代码修改发布者承担全部责任。同时按AGPL-3.0开源协议要求，基于此软件代码的所有修改必须开源。
3) 所有搜索结果均来自源站，本软件不承担任何责任
3) 本软件仅供学习交流，请保持低调，勿公开传播
