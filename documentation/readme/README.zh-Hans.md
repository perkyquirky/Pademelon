<p align="center">
  <a href="../../README.md">English</a> ·
  <b>简体中文</b> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> 本页是机器翻译草稿，尚待母语者审校。如有出入，以[英文版](../../README.md)为准。欢迎[改进翻译](../../CONTRIBUTING.md)。

[网站](https://perkyquirky.github.io/Pademelon/) · [使用示例数据的演示](https://perkyquirky.github.io/Pademelon/demo/)

## Pademelon 是什么？

我开发 Pademelon，是为了改善 TrueNAS Scale 上 libvirt/KVM 虚拟机的使用体验。TrueNAS 目前自带的功能还有很多不足。

我只想运行最多 5 台虚拟机，所以喜欢直接使用现有功能的简单方式，而不是把 TrueNAS 放进 Proxmox 之类的平台里虚拟化。但这并不意味着 TrueNAS 的虚拟化体验就该很差，尤其是在我们可以利用 QEMU 客户机代理的情况下。

![Pademelon](../../images/Screenshot.png)

## Pademelon（丛林袋鼠）是什么动物？

Pademelon 与袋鼠和沙袋鼠相似，是原产于澳大利亚的有袋动物。它们通常体型较小，和短尾矮袋鼠（Quokka）差不多。不过 Pademelon 是一类袋鼠科动物的统称，而 Quokka 是其所在属的唯一物种。

## 为什么叫 Pademelon？

有袋动物把幼崽放在育儿袋里，这让我联想到内部运行着虚拟机的虚拟机管理程序。

而且它们很可爱。

## 功能

已在 TrueNAS Scale 25.10 上使用 Windows Server 2022 和 Ubuntu Server 24.04 客户机测试。

### 监控
- 虚拟机列表，包含运行中和已停止的虚拟机，实时刷新
- 主机名、操作系统，以及内核（Linux）或系统内部版本（Windows）
- CPU 配置和使用率
- 内存使用量
- IP 地址和网卡名称
- 磁盘分区和使用量，达到 90% 时提示“磁盘已满”
- 磁盘和网络吞吐量
- 客户机代理检测和代理版本
- 时钟偏差，并提供时钟同步按钮
- 已登录的客户机用户，在关机、重启、强制关闭和恢复之前发出警告
- 原始 XML 查看器
- 手动刷新按钮

### 电源
- 启动、关机、重启、强制关闭、暂停和恢复运行
- 重启客户机操作系统（原地重启）
- 关闭所有虚拟机

### 创建和编辑虚拟机
- 创建向导，包含 TrueNAS 的所有虚拟机选项
- 从 ISO 或磁盘镜像创建虚拟机
- 克隆，并可为每个新磁盘命名
- 删除，可选择同时删除磁盘
- 编辑设置和设备：CD-ROM、磁盘、网卡、VNC 或 SPICE 控制台
- 从磁盘镜像为虚拟机添加磁盘
- 将磁盘的 zvol 连同快照和任务移动到其他数据集或存储池

### 镜像
- 从电脑上传，或从 URL 下载
- 格式：`.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- 自动解压下载的 `.xz` 和 `.gz` 文件
- 可选的 SHA-256 校验

### 快照和任务
- 每台虚拟机的 ZFS 快照列表
- 创建快照时冻结客户机文件系统
- 恢复和删除
- 计划快照任务，可选择是否冻结客户机
- 复制任务概览
- 计划编辑器，带日历和后续运行时间

### 客户机工具
- 重置客户机密码
- 添加 SSH 密钥
- 磁盘 trim，可手动执行或按计划执行

### 控制台
- 浏览器内的 VNC 控制台（noVNC），无需访问 TrueNAS 网页界面
- 适用于繁忙虚拟机的画质设置，断线后自动重连
- 以按键方式将文本粘贴到虚拟机，支持 23 种键盘布局

### 界面
- 13 种语言：English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- 无障碍：支持键盘操作、屏幕阅读器标签、高对比度和减少动态效果
- 15 种颜色主题，包括浅色和深色
- 移动端布局
- 登录令牌

## 你需要准备

- 具有 `FULL_ADMIN` 权限的 TrueNAS API 密钥
- 由你自己选择的登录令牌

缺少它们时，Pademelon 只会告诉你需要设置什么。详情：[documentation/access.md](../access.md)。

## 开始使用

Pademelon 需要在虚拟机中安装 QEMU 客户机代理。你不需要更改任何 TrueNAS 设置。

1. 在每台虚拟机中安装客户机代理。
2. 复制 [compose 文件](../../docker-compose.yaml)并部署到 NAS 上。填入你的 API 密钥和登录令牌。所有选项：[docker-compose-examples.yaml](../../docker-compose-examples.yaml)。
3. 打开 `http://<your-nas>:8088`。

分步指南：[documentation/setup.md](../setup.md)。

Pademelon 适用于家庭局域网。请勿将其暴露到互联网。

## 文档

所有页面（英文）：[documentation/README.md](../README.md)。
