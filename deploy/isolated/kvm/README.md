# 按需 KVM 部署与回退

这组模板供单台 Linux 宿主和同一信任范围的一台专用客机使用。默认安装不会启用 KVM。先用没有凭据的测试仓库完成[实机验收](../../../docs/kvm-isolation.md#6-验证范围与实机验收)，再接入真实项目。不要直接用示例的全零镜像 ID。

## 一次性准备

在可信构建机的仓库根目录生成两个独立程序。基础镜像须包含 Node.js、Claude 和项目所需的构建工具，参见[镜像准备](../../../README.zh-CN.md#安装和升级)。

```bash
CGO_ENABLED=0 GOOS=linux ./scripts/go.sh build -trimpath -o bin/im-launch ./cmd/im-launch
CGO_ENABLED=0 GOOS=linux ./scripts/go.sh build -trimpath -o deploy/isolated/im-runner ./cmd/im-runner
docker build -t local/im-claude:kvm-v3 deploy/isolated
docker image inspect --format '{{.Id}}' local/im-claude:kvm-v3
```

用离线镜像传输将这份镜像预装到客机。在客机复核内容 ID，将同一 `sha256:…` 和命令数组填入 `guest.json` 与 `profiles.json`。容器以 UID/GID 1000 运行，不会在线拉取镜像。启动器固定使用 `/usr/bin/docker`，需要 cgroup v2、内存与交换控制及非递归绑定支持。

| 宿主 | 客机 | 用途 |
| --- | --- | --- |
| `/srv/projects/demo` | `/srv/im/demo` | 主项目，对应标签 `demo` |
| `/srv/projects/demo-trees` | `/srv/im/demo-trees` | 专用工作树父目录，对应标签 `demo-trees` |
| `/etc/im-xiaoming/ssh_config` 的 `im-kvm` | 专用账号 `im-launch` | 固定身份和强制命令 |
| `profiles.json` 中 `kvm.memoryMiB` | 容器内存上限 | 512、1024 或 2048 MiB |
| `domain.xml` 的 `memory` | 整台客机内存 | 3072 MiB，按需分配 |

改路径或项目名时同步更新 `domain.xml`、`guest.fstab`、`guest.json` 和 `profiles.json`。`shares.demo` 的布尔值表示是否允许独立工作树。禁用工作树时设为 `false`，删去对应的 `trees` 路径、挂载和导出。移除项目时删除整个键。每个标签只对应一个明确目录，根目录不得重叠。不要共享家目录、小明数据目录或服务凭据。直写允许修改和删除忽略文件，宿主热重载和自动部署也可能被触发。

## 客机

1. 准备可正常响应 ACPI 关机的 Linux 系统，启用 Docker、SSH、VirtioFS 和 `virtio_balloon`。为管理接口静态配置 `192.168.243.2/30`，不设默认路由。关闭转发，限制 IPv4 和 IPv6，管理网只接受宿主 `192.168.243.1` 发起的 SSH 和回包。
2. 创建表中的挂载点，将 `guest.fstab` 条目合并到客机 `/etc/fstab`。确认实际挂载标签、UID/GID 映射及读写权限。启动器账号须可检查主项目的 `.git` 和工作树父目录，任务 UID 1000 须能读写授权项目。不要依赖放宽全局权限。
3. 将 `bin/im-launch` 放到 `/usr/local/bin/im-launch`，将 `guest.json` 放到 `/etc/im-xiaoming/guest.json`。由 root 持有二者及其父目录，禁止普通用户写入。在 `/etc/im-xiaoming/mask` 下准备 root 持有的空目录 `directory`（0555）和零字节普通文件 `file`（0444）。它们分别遮挡主仓库和独立工作树的 `.git`。
4. 创建专用 `im-launch` 用户和同名组。将 `guest-tmpfiles.conf` 安装到 `/etc/tmpfiles.d/im-xiaoming.conf` 并应用。确认 `/run/im-xiaoming` 属于该用户且权限 0700。启动器需要管理客机 Docker，按客机管理员级权限保护该账号。禁止给任务容器挂载 Docker 套接字。
5. 该账号只允许专用密钥登录。使用 root 管理的授权文件，禁用密码、交互登录、用户启动脚本、转发和其他密钥。授权行使用 `restrict,command="/usr/local/bin/im-launch" ssh-ed25519 …`。强制命令只接受 `im-launch` 和 `im-stop`，其余请求拒绝。保留 SSH 执行强制命令所需的登录 shell。

## 宿主

1. 准备 KVM、QEMU、libvirt、virtiofsd、OpenSSH 和 Ncat。确认 `qemu:///system` 支持模板中的命名 CPU 模型、共享 memfd 与空闲页上报。将预装好的系统盘放在 `domain.xml` 指定的位置，核对项目目录、镜像和宿主强制访问控制策略。用 `virsh -c qemu:///system net-define network.xml` 定义管理网，启动该网络并设为随宿主启动。防火墙只放行宿主主动发起的管理连接及回包，禁止客机访问宿主服务或公网。随后用 `virsh -c qemu:///system define --validate domain.xml` 校验并定义客机，关闭客机自启动。
2. 将 `ssh_config`、`power.sh` 和经独立可信渠道核验的 `known_hosts` 安装到宿主 `/etc/im-xiaoming/`。公钥条目使用 `im-kvm` 作为主机名。配置由 root 管理，专用私钥 `launch_key` 仅对小明服务账号可读，权限 0600。小明只需能访问代理套接字和受权项目，无需 libvirt 或宿主 Docker 权限。
3. 将 `im-kvm.service`、`im-kvm-proxy.service` 和 `im-kvm-proxy.socket` 安装到系统级 systemd 单元目录。确认 `SocketGroup=im-xiaoming` 与服务账号所属组一致，核对程序路径。重新加载单元后只启用 `im-kvm-proxy.socket`。首次连接才启动客机，宿主可用内存至少 4864 MiB 才会开机。空闲 5 分钟后只关闭本次由服务启动的客机。
4. 将 `profiles.json` 中的对象合并到小明数据目录的 `isolated-agents.json`，权限 0600。保留现有代理，配置正确的回环代理端口。在无活动任务时加载新配置。先用管理员的连接测试核验无密钥空容器，再通过小明登录入口单独配置模型密钥。配置中只写凭据名。打开已登记的项目并与新增代理直聊，授权卡才会提供直写和工作树。

## 验收与升级

- 先核对空目录及副本没有共享挂载，再在临时项目中验证主目录双向修改、独立工作树、合入冲突、撤销与失联恢复。篡改测试环境的镜像 ID、挂载或主机公钥应导致启动失败。
- 记录开机前、就绪、负载峰值、释放后 10 秒与 60 秒及关机后的宿主 `MemAvailable` 和虚拟机 cgroup 的 `memory.current`、`memory.swap.current`。确认空闲页上报协商成功，不能用任务调度额度推断物理内存已归还。
- 升级前停止接单，等容器结束和恢复记录清空，再停用套接字、停止客机并更新导出、启动器与两侧清单。失联时保留原客机身份、`private-patches/guest-writes` 记录和 Git 基线，恢复连接后由小明确认停止并补快照。不要手工删锁或重发任务。
- 回退时保留宿主文件、工作树与快照，只恢复已验收的客机和配套版本。不能确认隔离时停用该代理。撤销对话授权不会卸载客机上的共享，撤回整机访问权须停机并移除导出。
