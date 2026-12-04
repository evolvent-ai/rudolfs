# Evolvent LFS 使用指南

适用于 `evolvent-ai/rudolfs` 当前部署。配置核对日期：2026 年 12 月 4 日。

这套服务让 GitHub 保存代码和大文件指针，大文件内容存到公司的阿里云 OSS。开发者继续使用 `git add`、`git commit`、`git push`，Git LFS 自动处理大文件传输。

| 入口 | 地址或用途 |
| --- | --- |
| 登录与 Token 管理 | [https://lfs.evolvent.work/tokens](https://lfs.evolvent.work/tokens) |
| 登录方式 | 公司 SSO，通过飞书登录 |
| Git LFS 用户名 | 固定填写 `lfs` |
| Git LFS 密码 | 在上述页面创建的个人 LFS Token |
| 已验证的示例仓库 | [evolvent-ai/lfs-demo](https://github.com/evolvent-ai/lfs-demo) |
| 示例仓库的 LFS 地址 | `https://lfs.evolvent.work/api/evolvent-ai/lfs-demo` |

普通使用者阅读第 1–8 节即可；第 9 节之后是部署、维护和开发说明。

**当前权限范围：有效 Token 可以读写公司 LFS 的各个存储目录，尚未接入 GitHub 仓库级权限。私有 GitHub 仓库的成员设置不会自动限制 LFS 文件访问。需要项目间权限隔离时，先与维护者确认方案。**

## 1. 代码、大文件和 Token 分别存在哪里

| 内容 | 保存位置 | 说明 |
| --- | --- | --- |
| 代码、README、提交记录 | GitHub 仓库 | 与原来的 Git 使用方式一致 |
| `.lfsconfig` | GitHub 仓库 | 告诉客户端大文件传到哪里，只放地址 |
| `.gitattributes` | GitHub 仓库 | 指定哪些文件交给 Git LFS |
| 被 LFS 跟踪的文件内容 | 公司 LFS 服务后面的 OSS | GitHub 中对应的 Git 对象是小指针 |
| 个人 Token 原文 | 创建时显示，由本人保存 | 服务端之后无法再次显示原文 |
| Token 哈希和管理记录 | 服务端的持久卷 | 不包含大文件内容 |

例如，一个 8 MiB 模型使用 LFS 后，工作目录里仍然是完整的 8 MiB 文件。Git 提交里保存它的 SHA-256 和大小等信息，LFS 客户端据此上传或下载内容。

GitHub 的 `origin` 地址保持原样，可以使用 SSH 或 HTTPS。`.lfsconfig` 单独指定 HTTPS 大文件地址。

## 2. 每台电脑第一次使用

### 安装 Git LFS

先检查是否已安装：

```bash
git --version
git lfs version
```

如果提示 `git: 'lfs' is not a git command`，需要安装 Git LFS。

macOS 已安装 Homebrew 时：

```bash
brew install git-lfs
```

Windows 和 Linux 可按 [Git LFS 官方安装说明](https://github.com/git-lfs/git-lfs#installing) 安装。Windows 下，本文的 shell 示例可在 Git Bash 执行。

安装完成后，初始化当前用户的 Git LFS：

```bash
git lfs install
```

`git lfs install` 设置 Git 的过滤器和钩子，不能代替安装 Git LFS 程序。通常每个电脑用户初始化一次即可。[官方入门说明](https://git-lfs.com/)

### 登录并创建个人 Token

1. 打开 [LFS Token 页面](https://lfs.evolvent.work/tokens)，选择公司 SSO 登录，通过飞书完成认证。
2. 在「创建 Token」中填写名称，例如「工作电脑」，选择有效期。
3. 点击「创建 Token」，立即保存完整 Token。离开该页面后无法再次查看。

有效期可选 7、30、90 天，默认 30 天。建议按设备分别创建，停用设备时单独撤销。

创建成功后，浏览器地址可能停在 `/api/v1/tokens`，页面会显示完整 Token。这是表单提交结果；保存后点击「已保存，返回列表」。

**每人使用自己的 Token。** 大家在 Git 提示中都填写用户名 `lfs`，服务端仍通过 Token 识别对应的 SSO 用户。Git 提交的 `user.name`、`user.email` 是提交署名，不是 LFS 登录凭据。

## 3. 给一个 GitHub 仓库接入 LFS

以下用 `evolvent-ai/lfs-demo` 举例。接入其他仓库时，把地址中的组织名、仓库名一起替换。

先确认自己有 GitHub 仓库访问权限，并已按团队方式配置 GitHub 的 SSH 或 HTTPS 登录。LFS Token 不会授予 GitHub 仓库权限。

如果仓库还没下载到本机，可以先克隆：

```bash
git clone https://github.com/evolvent-ai/lfs-demo.git
cd lfs-demo
```

已经有本地仓库时，进入它的目录，确认它是一个 Git 仓库：

```bash
cd /path/to/your-repo
git rev-parse --show-toplevel
```

### 指定大文件服务地址

```bash
git config -f .lfsconfig lfs.url https://lfs.evolvent.work/api/evolvent-ai/lfs-demo
```

这条命令生成或更新 `.lfsconfig`，内容类似：

```ini
[lfs]
    url = https://lfs.evolvent.work/api/evolvent-ai/lfs-demo
```

地址最后的两段是 LFS 存储目录。按 GitHub 的「组织名/仓库名」命名，方便对应项目；它们不会自动创建或校验 GitHub 仓库，也不代表访问权限。

每个项目应使用确定的地址。接入后随意修改它，会让客户端去另一个目录查找旧文件，可能出现对象不存在。

### 指定哪些文件使用 LFS

例如，管理所有 `.bin` 文件：

```bash
git lfs track "*.bin"
```

如果也需要管理模型权重文件，再添加：

```bash
git lfs track "*.safetensors"
```

命令会更新 `.gitattributes`。文件模式要加引号，避免被 shell 提前展开。按实际文件类型选择规则，不必把所有项目文件都放进 LFS。

### 提交这两份配置

```bash
git add .lfsconfig .gitattributes
git commit -m "Configure external LFS"
git push
```

`.lfsconfig` 负责「传到哪里」，`.gitattributes` 负责「哪些文件使用 LFS」。两份都要提交，其他成员克隆后才能取得相同设置。

示例仓库已经完成配置，重复执行可能没有新内容可提交。

### 提交第一个大文件

假设你已经把文件放到项目的 `models/model.bin`：

```bash
git add models/model.bin
git commit -m "Add model file"
git push
```

首次访问 `lfs.evolvent.work` 时，如果 Git 提示认证：

```text
用户名：lfs
密码：个人 LFS Token
```

输入密码时，终端通常不会显示字符。GitHub 自身要求的登录仍使用原来的 GitHub 凭据；只有 LFS 域名使用这里的 Token。

Token 不应放入 `.lfsconfig`、远程 URL、README、脚本或 Git 提交。

## 4. 克隆别人已经配置好的仓库

先确保本机已完成第 2 节，并有自己的 LFS Token：

```bash
git clone https://github.com/evolvent-ai/lfs-demo.git
cd lfs-demo
git lfs ls-files
```

正常情况下，克隆时 Git LFS 会自动下载大文件；提示 LFS 认证时填写 `lfs` 和自己的 Token。

如果 Git 代码已经克隆成功，但大文件下载失败，不必重新克隆。在现有目录修复认证后执行：

```bash
git lfs pull
```

如果只是看到下面这样的几行文字，说明当前文件还是指针：

```text
version https://git-lfs.github.com/spec/v1
oid sha256:...
size ...
```

检查 Git LFS 是否安装、Token 是否有效，再运行 `git lfs pull`。把指针另存为 `.bin` 不会得到原文件。

## 5. 日常提交、下载和版本切换

修改大文件后，照常提交：

```bash
git add models/model.bin
git commit -m "Update model"
git push
```

更新别人提交的内容：

```bash
git pull
git lfs pull
```

查看当前 LFS 文件和配置：

```bash
git lfs ls-files
git config -f .lfsconfig --get lfs.url
git check-attr filter -- models/model.bin
```

最后一条对已配置的文件应显示 `filter: lfs`。

切换分支或历史提交前，先处理好本地未提交的修改。Git 会使用对应提交中的指针恢复该版本的文件；未缓存的内容需要有效 Token 才能从服务器下载。

需要核对提交中的 Git 对象大小时，可以执行：

```bash
git cat-file -s HEAD:models/model.bin
```

LFS 指针通常只有百余字节；工作目录中对应文件仍应是完整大小。结合 `git lfs ls-files` 确认它已被 LFS 管理。

## 6. 保存、更换和撤销 Token

### 让 Git 记住 Token

Git 凭据管理器会在需要访问服务器时提供已保存的凭据。macOS 通常使用钥匙串，Windows 可使用 Git Credential Manager，Linux 可使用 libsecret 或 Git Credential Manager。

如果 macOS 上需要为这个 LFS 域名单独配置钥匙串，可执行：

```bash
git config --global --replace-all credential.https://lfs.evolvent.work.helper ""
git config --global --add credential.https://lfs.evolvent.work.helper osxkeychain
```

这两条只针对 LFS 域名重设凭据助手，不改变 GitHub 域名的配置。空值用于清除该上下文继承的助手列表，再指定钥匙串。执行前应确认本机 Git 提供 `osxkeychain` 助手。[Git 凭据说明](https://git-scm.com/docs/gitcredentials)

不要为了保存 Token 使用明文的 `credential.helper store`。CI 中应由平台 Secret 注入凭据，不把 Token 写进工作流文件；自动化账号和有效期策略需与维护者商定。

### Token 过期或丢失

在网页重新登录并创建新 Token。旧 Token 原文无法找回。

如果 Git 一直使用旧凭据，可在 macOS、Linux 或 Git Bash 中清除指定 LFS 用户的缓存，再重新执行下载或推送：

```bash
printf 'protocol=https\nhost=lfs.evolvent.work\nusername=lfs\n\n' | git credential reject
git lfs pull
```

如果现有凭据助手按 URL 路径单独保存记录，可能还需要在对应系统的凭据管理界面删除该项目的旧记录。

### 撤销 Token

在 `/tokens` 的列表中找到对应记录，点击「撤销 Token」。撤销后，后续服务器请求会被拒绝，已开始的传输可能继续完成。

网页登录退出只清除浏览器会话，不会撤销 Git 使用的 Token。服务端也不会回收已经下载到本地的文件和缓存。

当前每人最多 100 个有效 Token、1,000 条累计记录。页面只能管理本人签发的 Token，尚无管理员网页批量管理入口。

## 7. 处理已有文件和项目变更

### 已经作为普通 Git 文件提交过

只执行 `git lfs track` 不会自动改写以前的提交。[Git LFS 说明](https://git-lfs.com/)

如果只希望从当前版本开始改用 LFS，可以在确认本地修改的范围后执行：

```bash
git lfs track "*.bin"
git add .gitattributes
git add --renormalize models/model.bin
git diff --cached --stat
git commit -m "Store model through LFS"
git push
```

这会生成新提交，旧提交中的原始大文件仍保留在 Git 历史中，不会立刻缩小 GitHub 仓库。

如果需要把全部历史大文件迁入 LFS，应由仓库维护者制定迁移计划。`git lfs migrate import` 的历史改写会改变提交 ID，并影响其他成员的分支和克隆；先备份并协调协作流程。[迁移命令说明](https://github.com/git-lfs/git-lfs/blob/main/docs/man/git-lfs-migrate.adoc)

### GitHub 仓库改名

GitHub 改名不会自动移动 OSS 对象。原 LFS 地址可以继续使用；若要调整存储目录，需要先迁移对象并验证各个分支和历史版本，再更新 `.lfsconfig`。

### 从 Git 删除文件

`git rm` 删除的是新提交中的文件引用。旧版本和 OSS 对象可能仍被使用；当前没有面向普通用户的服务端垃圾清理流程。不要通过 OSS 控制台直接删除仍被 Git 历史引用的对象。

## 8. 常见问题

| 现象 | 检查与处理 |
| --- | --- |
| `git: 'lfs' is not a git command` | 先安装 Git LFS，确认 `git lfs version` 可运行 |
| 已网页登录，Git 仍要求密码 | 浏览器会话与 Git 凭据分开。Git 需要个人 Token |
| LFS 返回 `401` | 检查用户名是否为 `lfs`、Token 是否过期/撤销、凭据管理器是否还保存旧值 |
| GitHub 返回认证失败或连接超时 | 先处理 GitHub 域名的网络和凭据。LFS Token 不能代替 GitHub 登录 |
| 克隆后只看到几行指针 | 确认安装并初始化了 Git LFS，修复认证后执行 `git lfs pull` |
| `404` 或对象不存在 | 检查 `.lfsconfig` 地址是否被改动，相关对象是否曾成功上传或被误删；不要直接改指针里的哈希 |
| 锁检查报错 | 当前不支持 LFS 文件锁；确认为锁接口问题时，可在该仓库执行下方命令 |
| 网页提示「请求来源无效」 | 从正式 HTTPS 域名重新打开 `/tokens` 并登录；仍失败时，由维护者检查 Origin 与页面安全策略 |
| 创建 Token 返回数量冲突 | 检查本人有效 Token 和累计记录数量，联系维护者处理限制 |

关闭当前仓库的 LFS 锁验证：

```bash
git config lfs.locksverify false
```

这不会关闭 Token 鉴权。

浏览器直接打开 `/api/evolvent-ai/lfs-demo` 不能作为文件服务健康检查。它是 Git LFS API 前缀，浏览器会话不用于文件认证，直接访问可能返回 401；带文件凭据访问前缀本身也可能返回 404。应通过正常的上传、下载验证。

想确认网页登录身份，可以在**刚才登录的同一个浏览器**打开 [当前身份接口](https://lfs.evolvent.work/api/v1/me)。登录成功时返回用户标识和姓名。未登录的浏览器或没有会话 Cookie 的命令行请求返回 401 是正常现象。

报障时提供操作时间、报错域名、命令、HTTP 状态和 `git lfs version`。日志分享前先脱敏，不发送 Token、Cookie、AccessKey 或完整鉴权头。

## 9. 当前部署和权限边界

```mermaid
flowchart LR
  Client[Git / Git LFS] --> GitHub[GitHub：代码与指针]
  Browser[浏览器] --> Ingress[HTTPS Ingress]
  Client --> Ingress
  Ingress --> Gateway
  subgraph Pod[ACK：rudolfs-auth Pod]
    Gateway[auth：SSO / Token 网关]
    Storage[storage：Rudolfs，127.0.0.1:8081]
    Gateway --> Storage
  end
  Gateway --> SSO[公司 SSO / 飞书]
  Gateway --> PVC[PVC：Token 数据库]
  Storage --> OSS[OSS：大文件内容]
```

| 项目 | 当前配置 |
| --- | --- |
| Namespace | `rudolfs-prod` |
| 对外域名 | `lfs.evolvent.work` |
| Deployment / Service | `rudolfs-auth` |
| Pod 容器 | `auth` 与 `storage`，正常显示 `2/2 Ready` |
| 副本数与升级方式 | 1 个 Pod，`Recreate` |
| 内部文件后端 | 同 Pod 的 `127.0.0.1:8081`，不对 Pod 外监听 |
| Token 数据库 | bbolt，`/data/tokens.db`，仅保存哈希和管理记录 |
| Token PVC | `rudolfs-data`，1 GiB，RWO，`alicloud-disk-essd-pl0` |
| OSS | 杭州 `rudolfs-cn` Bucket，前缀 `rudolfs-prod` |
| 集群 OSS 接口 | `https://s3.oss-cn-hangzhou-internal.aliyuncs.com` |
| 旧独立后端 Deployment | `rudolfs`，保持 0 副本 |

`2/2` 指两个容器就绪，不代表两副本高可用。当前升级会短暂中断访问；不要直接把副本数改成 2。多副本需要先调整 Token 数据库和浏览器会话、登录事务的存储方案。

当前环境中，NetworkPolicy 在允许/拒绝对照测试中未拦住普通 Pod，因此实际隔离依靠同 Pod 回环监听与停用旧后端。集群中有 Pod 创建、exec 或 port-forward 权限的管理员仍属于受信任的运维人员。

权限与生命周期还需注意：

- Token 目前是公司范围读写权限，没有仓库 ACL、只读权限或文件锁。
- SSO 禁用/删除检查发生在网页登录时，已有 Token 不会因账号停用而自动即时失效。离职流程还需由管理员安排撤销或其他受控失效处理。
- 当前只提供个人 Token 自助管理，没有管理员网页批量撤销功能。
- 撤销只影响后续请求，不删除本地副本，也不删除 OSS 对象。

## 10. 管理员：配置和部署

### 配置文件与 Secret

| 资源 | 用途 |
| --- | --- |
| [auth/deploy/k8s-auth.yaml](../auth/deploy/k8s-auth.yaml) | 网关、私有文件后端、Service 与登录/Token 路由 |
| [auth/deploy/lfs-ingress.json](../auth/deploy/lfs-ingress.json) | 根路径和文件流量转到鉴权网关 |
| [auth/deploy/retire-standalone-backend.json](../auth/deploy/retire-standalone-backend.json) | 停用旧的独立文件后端 |
| `rudolfs-config` ConfigMap | OSS Bucket、区域、接口、前缀等非凭据配置 |
| `rudolfs-oidc` Secret | `client-id`、`client-secret` |
| `rudolfs-oss` Secret | `credentials`，OSS 凭据文件 |
| `rudolfs-registry` Secret | 镜像拉取凭据 |
| `lfs-evolvent-work-tls` Secret | 域名 TLS 证书 |
| `rudolfs-data` PVC | Token 数据库持久化，由管理员创建 |

OSS AccessKey、SSO Secret、用户 Token 和 kubeconfig 都不应进入 Git。OSS 凭据只提供给文件后端，普通 Git 使用者只需个人 LFS Token。

当前入口关系是「域名 → Ingress 对外地址 → 网关」，Git LFS 地址使用网关域名。OSS Bucket 域名用于对象存储接入，不替代 LFS 网关域名。DNS 与 TLS 由管理员维护。

### 只读检查

以下命令都从项目根目录执行，并显式指定 kubeconfig 和 Namespace：

```bash
export KUBECONFIG_FILE=/path/to/kubeconfig

kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod get deployment,pods,pvc,ingress
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod logs deployment/rudolfs-auth -c auth --tail=50
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod logs deployment/rudolfs-auth -c storage --tail=50
```

预期 `rudolfs-auth` 有 1 个可用副本、Pod 两个容器就绪、PVC 为 Bound，旧 `rudolfs` 为 0 副本。

网关日志记录回调结果、已验证的用户身份、Token 记录 ID、文件请求方法。Token 记录 ID 不是完整 Token。日志不记录 OAuth 授权码、会话 Cookie 和 Token 原文。

健康检查：

```bash
curl -fsS https://lfs.evolvent.work/healthz
curl -fsS https://lfs.evolvent.work/readyz
```

成功时 HTTP 200，响应体可以为空。`readyz` 检查网关配置和内部后端根路径可达性；完整 OSS 读写仍需实际上传、下载验证。

匿名文件请求应返回 401：

```bash
curl -sS -o /dev/null -w '%{http_code}\n' \
  -H 'Content-Type: application/vnd.git-lfs+json' \
  -d '{"operation":"download","objects":[]}' \
  https://lfs.evolvent.work/api/evolvent-ai/lfs-demo/objects/batch
```

### 发布新版本

先运行第 11 节的检查，构建对应节点架构的镜像，推送到公司 ACR，再更新清单中对应容器的镜像及 digest。当前节点目标是 Linux AMD64。

已有 PVC 和 Secret 应保留。不要在例行更新中重建 PVC、清空 Token 数据库，或将它替换为 `emptyDir`。

```bash
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod apply --dry-run=server -f auth/deploy/k8s-auth.yaml
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod apply -f auth/deploy/k8s-auth.yaml
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod rollout status deployment/rudolfs-auth --timeout=180s
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod apply -f auth/deploy/lfs-ingress.json
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod patch deployment rudolfs \
  --type=merge --patch-file auth/deploy/retire-standalone-backend.json
```

以上是变更命令，会触发单副本重建。浏览器用户需要重新登录，持久保存的 Token 应继续有效。发布后检查健康、匿名拒绝、有效 Token 的上传下载，以及私有后端无法从其他 Pod 直连。

不要把旧 `deploy/k8s` 示例整套重新应用为当前生产配置，其中含有基础配置占位值。当前生产拓扑以 `auth/deploy` 和已审核的实际 ConfigMap/Secret 为准。旧独立后端也不能重新开放到公网或集群业务网络。

详细配置见 [auth/README.md](../auth/README.md)。SSO 回调地址必须与应用登记的 `https://lfs.evolvent.work/api/v1/auth/callback` 一致。

### 轮换凭据和调整域名

SSO Client Secret 和 OSS 凭据分别保存在对应 Secret。更新后，由管理员在变更窗口重建 Pod，确认进程读取新凭据。保留同一个 Token PVC，已有个人 Token 不应因单纯的进程重启而丢失。

调整对外域名时，要同步 DNS、Ingress/TLS、`RUDOLFS_AUTH_PUBLIC_URL`、SSO 登记回调及各仓库的 `.lfsconfig`。对象存储目录保持不变时，不需要仅因域名变化就搬迁对象。

### 备份与恢复

需要分别保护 GitHub 仓库、OSS 对象和 Token 数据库。只备份 Git 不能恢复实际 LFS 文件。

Token 数据库可采用一致性的云盘快照，或由管理员使用 bbolt 一致性备份方法。不要依赖直接复制正在写入的数据库；精简容器也不一定提供 `tar`，不能默认 `kubectl cp` 可用。恢复应在停写、确认卷和版本匹配的变更窗口操作。

旧数据库备份可能让恢复点之后撤销的 Token 重新变为有效。恢复时必须核对相关撤销状态。数据库完全丢失会使原 Token 无法认证；重新发放 Token 不会恢复误删的 OSS 对象。

OSS 备份和对象保留策略由存储管理员配置。客户端文件缓存和 Pod 的临时缓存都不能替代 OSS 备份。

## 11. 开发和本地验证

网关模块使用 Go 1.26.2；文件后端为 Rust。先看 [网关开发说明](../auth/README.md) 和 [本地 Docker/OSS 示例](../deploy/oss/README.md)。

网关检查：

```bash
go -C auth test -race ./...
go -C auth vet ./...
go -C auth mod verify
```

真实浏览器表单回归需要已安装 Playwright 及对应 Chromium：

```bash
RUDOLFS_TEST_PLAYWRIGHT=/absolute/path/to/playwright/index.mjs \
  go -C auth test -race -run 'TestBrowserTokenForms|TestPortalPolicy' -v ./internal/login
```

这项测试使用本地 HTTPS 服务和模拟 SSO，覆盖创建、一次性展示、撤销、退出及浏览器 Origin 行为，不使用生产会话。

原生文件后端的 OSS 启动回归：

```bash
cargo test --locked --lib oss_startup_tests
```

原生后端的 Docker 示例默认绑定 `127.0.0.1:18087`，自身没有用户鉴权，只适合受控本地验证。使用独立测试 Bucket/前缀，不把它直接公开。集群内的 OSS 内网接口通常不适用于开发者电脑，应按网络条件选择外网接口。

未配置 SSO 的网关只提供禁用登录的预览状态。完整本地登录要为测试域名/回调单独登记 SSO 应用，不能把生产回调当作本机回调使用。

需要运行真实 Git 集成测试时，先启动受 kubeconfig 权限保护的本地测试通道：

```bash
kubectl --kubeconfig "$KUBECONFIG_FILE" -n rudolfs-prod \
  port-forward deployment/rudolfs-auth 18094:8081 --address=127.0.0.1
```

另一个终端执行：

```bash
RUDOLFS_TEST_UPSTREAM=http://127.0.0.1:18094 \
  go -C auth test -race -run '^TestGitLFSSmoke$' -v ./internal/login
```

该测试使用本地 bare Git 仓库和模拟 SSO，经测试网关访问真实存储后端，上传随机测试文件并核对下载与撤销行为。它会在 OSS 的测试目录写入对象；执行前确认环境。测试结束后关闭 port-forward。这个通道供受信任运维验证使用，不能作为普通用户接入方式。

## 12. 已完成的真实仓库验证

2026 年 12 月 4 日，使用 [evolvent-ai/lfs-demo](https://github.com/evolvent-ai/lfs-demo) 和生产服务完成测试：

| 文件 | 工作目录中的完整大小 | GitHub Git 对象大小 |
| --- | --- | --- |
| `test-data/sample-1MiB.bin` | 1 MiB | 132 字节指针 |
| `test-data/model-8MiB.bin` | 8 MiB | 132 字节指针 |

还验证了第二次提交更新文件、全新克隆、历史版本切换、SHA-256 核对，以及匿名/错误 Token 返回 401、正确个人 Token 返回 200。服务端审计能把请求关联到 Token 所属的 SSO 用户。

测试仓库不包含真实业务数据或 Token。私有示例仓库仍需要相应的 GitHub 访问权限。
